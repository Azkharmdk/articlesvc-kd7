#!/usr/bin/env bash
set -euo pipefail

CONTAINER_NAME="${MYSQL_CONTAINER:-articlesvc-kd7-mysql}"
DB_USER="${DB_USER:-articlesvc}"
DB_PASSWORD="${DB_PASSWORD:-articlesvc}"
DB_NAME="${DB_NAME:-articlesvc_kd7}"
OUT_DIR="benchmarks/results"

mkdir -p "$OUT_DIR"

echo "Collecting machine specifications..."
{
  echo "=== Timestamp ==="
  date -u +"%Y-%m-%dT%H:%M:%SZ"
  echo "=== Host Machine ==="
  uname -a
  if command -v sysctl >/dev/null 2>&1; then
    echo "CPU: $(sysctl -n machdep.cpu.brand_string 2>/dev/null || true)"
    echo "Cores: $(sysctl -n hw.ncpu 2>/dev/null || true)"
    echo "MemoryBytes: $(sysctl -n hw.memsize 2>/dev/null || true)"
  fi
  echo "=== MySQL Server Version & Buffer Pool ==="
  docker exec -i "$CONTAINER_NAME" mysql -u"$DB_USER" -p"$DB_PASSWORD" "$DB_NAME" -e \
    "SELECT VERSION() AS mysql_version, @@innodb_buffer_pool_size AS buffer_pool_bytes, @@innodb_ft_min_token_size AS ft_min_token_size;"
} > "$OUT_DIR/machine-specs.txt"

echo "Collecting row counts and index metadata..."
docker exec -i "$CONTAINER_NAME" mysql -u"$DB_USER" -p"$DB_PASSWORD" "$DB_NAME" --table -e "
SELECT COUNT(*) AS total_authors FROM authors;
SELECT COUNT(*) AS total_articles FROM articles_kd7;
SELECT author_id, COUNT(*) AS article_count
FROM articles_kd7
WHERE author_id IN ('auth-syndication-0001', 'auth-longtail-0001')
GROUP BY author_id;
SELECT COUNT(*) AS duplicate_budi_author_ids FROM authors WHERE name = 'Budi Santoso';
SHOW INDEX FROM articles_kd7;
" > "$OUT_DIR/row-counts-and-indexes.txt"

run_plan() {
  local name="$1"
  local sql_text="$2"
  echo "Running $name..."
  docker exec -i "$CONTAINER_NAME" mysql -u"$DB_USER" -p"$DB_PASSWORD" "$DB_NAME" --table <<< "$sql_text" > "$OUT_DIR/$name.txt"
}

run_plan "01-unfiltered-listing" "
EXPLAIN
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
WHERE a.created_at <= '2026-11-01 00:00:00.000000'
  AND (a.created_at < '2026-11-01 00:00:00.000000' OR a.id < 'art-seed-000900000')
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;
"

run_plan "02-large-author-filter" "
EXPLAIN ANALYZE
SELECT id, name FROM authors WHERE name = 'Nusantara Wire' LIMIT 1;

EXPLAIN
SELECT a.id, a.author_id, 'Nusantara Wire' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-syndication-0001'
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, 'Nusantara Wire' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-syndication-0001'
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, 'Nusantara Wire' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-syndication-0001'
  AND a.created_at <= '2026-03-01 00:00:00.000000'
  AND (a.created_at < '2026-03-01 00:00:00.000000' OR a.id < 'art-seed-000150000')
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;
"

run_plan "03-long-tail-author-filter" "
EXPLAIN ANALYZE
SELECT id, name FROM authors WHERE name = 'Dewi Lestari' LIMIT 1;

EXPLAIN
SELECT a.id, a.author_id, 'Dewi Lestari' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-longtail-0001'
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, 'Dewi Lestari' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-longtail-0001'
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;
"

run_plan "04-keyword-search" "
EXPLAIN
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
WHERE MATCH(a.title, a.body) AGAINST ('logistik' IN NATURAL LANGUAGE MODE)
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
WHERE MATCH(a.title, a.body) AGAINST ('logistik' IN NATURAL LANGUAGE MODE)
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
INNER JOIN authors au ON au.id = a.author_id
WHERE MATCH(a.title, a.body) AGAINST ('microservices' IN NATURAL LANGUAGE MODE)
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;

EXPLAIN ANALYZE
SELECT a.id, a.author_id, 'Nusantara Wire' AS author_name, a.title, a.body, a.created_at
FROM articles_kd7 a
WHERE a.author_id = 'auth-syndication-0001'
  AND MATCH(a.title, a.body) AGAINST ('microservices' IN NATURAL LANGUAGE MODE)
ORDER BY a.created_at DESC, a.id DESC
LIMIT 21;
"

echo "Benchmark query plans saved under $OUT_DIR"
