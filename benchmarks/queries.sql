-- Row counts and distribution verification
SELECT COUNT(*) AS total_authors FROM authors;
SELECT COUNT(*) AS total_articles FROM articles_kd7;
SELECT author_id, COUNT(*) AS article_count
FROM articles_kd7
WHERE author_id IN ('auth-syndication-0001', 'auth-longtail-0001')
GROUP BY author_id;
SELECT COUNT(*) AS duplicate_budi_author_ids FROM authors WHERE name = 'Budi Santoso';
SHOW INDEX FROM articles_kd7;

-- Scenario 1: Unfiltered article listing (newest first, page 1 + cursor page 2)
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

-- Scenario 2: Large-author filtering (syndication author ~30% of rows)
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

-- Scenario 3: Long-tail-author filtering (< 100 rows)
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

-- Scenario 4: Keyword search (Indonesian + English via FULLTEXT + combined filter)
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
