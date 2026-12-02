# Article Management Service (`articlesvc-kd7`)

Build ID: kd7
Source brief: PDF parsed directly

A lightweight, production-oriented Article Management Service written in **Go** using pure `database/sql` (no ORM) and **MySQL 8.4**, designed to handle 50M-scale workloads, 100:1 bursty read traffic, skewed author distributions, mixed Indonesian/English keyword search, and keyset cursor pagination.

---

## Table of Contents
1. [Business Requirements & Production Constraints](#business-requirements--production-constraints)
2. [Architectural Decisions (1–11)](#architectural-decisions-111)
3. [Technology Stack & Project Structure](#technology-stack--project-structure)
4. [Database Schema & Indexing Strategy](#database-schema--indexing-strategy)
5. [Caching, Concurrency & Edit Synchronization](#caching-concurrency--edit-synchronization)
6. [API Documentation](#api-documentation)
7. [Setup, Migration, Docker & Tests](#setup-migration-docker--tests)
8. [Data Seeding & 1M+ Article Benchmarks](#data-seeding--1m-article-benchmarks)
9. [Scalability Considerations & Known Limitations](#scalability-considerations--known-limitations)
10. [AI Usage & Real AI Failure](#ai-usage--real-ai-failure)
11. [Git History Overview](#git-history-overview)

---

## Business Requirements & Production Constraints

Required endpoints:
- `POST /articles`: Create and validate a new article in the database.
- `GET /articles`: Retrieve articles newest-first (`created_at DESC, id DESC`), supporting optional `query` (keyword search across `title` and `body`), optional `author` (author name filter), and combined filters.

Production constraints addressed by the design:
- ~50,000,000 total articles, growing ~200,000/day.
- Heavy author skew: one syndication author owns ~30% of all articles; long-tail authors mostly own `< 100` articles each.
- Non-unique `authors.name`: multiple distinct `authors.id` values may share the same `name`.
- Mixed Indonesian and English article text without a language column.
- Articles can be edited (`title`, `body`) without modifying `created_at`.
- ~100:1 read-to-write ratio with bursty read traffic.

---

## Architectural Decisions (1–11)

All 11 architectural decisions were explicitly chosen and confirmed by the candidate before implementation:

| # | Question | Candidate Decision |
| --- | --- | --- |
| 1 | Which database and/or search engine to use, and why? | **MySQL** + **built-in MySQL database search** (no Elasticsearch or OpenSearch). |
| 2 | Which API protocol (REST, gRPC, or GraphQL)? | **REST API** using HTTP and JSON. |
| 3 | Full schema and indexes, including how the skewed author is handled? | Follow original ERD with adapted MySQL types (`articles_kd7` and `authors`), composite index `(author_id, created_at DESC, id DESC)`, evaluated index `(created_at DESC, id DESC)`, index on `authors(name)`, and **no initial partitioning** (evaluate partitioning only if benchmark evidence demands it). |
| 4 | How does the author name filter resolve names that map to several author IDs? | Follow the Ops Brief: `SELECT id, name FROM authors WHERE name = ? LIMIT 1` and filter `articles_kd7` on that single resolved `author_id`, documenting its nondeterminism and single-author limitation. |
| 5 | How does keyword search handle mixed Indonesian and English text? | **Option B**: Built-in MySQL `FULLTEXT INDEX (title, body)` (`MATCH(title, body) AGAINST (? IN NATURAL LANGUAGE MODE)`). |
| 6 | Pagination method for `GET /articles`? | **Option B**: **Cursor / Keyset Pagination** ordered by `created_at DESC, id DESC`. |
| 7 | How do edits to `title` and `body` reach the search index and any cache? | **Option B**: InnoDB updates `FULLTEXT` synchronously inside the SQL `UPDATE` transaction (keeping `created_at` immutable), while cache uses **short-TTL eventual consistency** without active invalidation. |
| 8 | Caching strategy for bursty reads? | **Option B**: **Bounded In-Memory LRU/TTL Cache** in Go (`10,000` entries, `10s` default TTL) + `singleflight` stampede protection. |
| 9 | Error handling, validation, and idempotency for `POST /articles`? | **Option B**: Strict JSON/field validation + structured JSON error responses + idempotency via **optional client-provided `id`** (`409 Conflict` on duplicate ID; server generates UUIDv7 when omitted). |
| 10 | Testing approach? | **Option B**: Fast **unit tests** (mock interfaces) + automated **integration tests** against ephemeral real MySQL 8 containers using `testcontainers-go`. |
| 11 | Observability and deployment? | **Option B**: Structured JSON logging (`log/slog`), approved operational `GET /healthz`, **Prometheus `/metrics`**, graceful shutdown, and **Docker Compose** (`mysql:8.4` + migrator + API + `.env.example`). |

---

## Technology Stack & Project Structure

- **Language**: Go (`articlesvc-kd7`, Go 1.26+ / tested on Go 1.27.4)
- **Database & Driver**: MySQL 8.4 + `github.com/go-sql-driver/mysql` via standard library `database/sql` (no ORM)
- **Concurrency & Caching**: Bounded LRU/TTL in-memory cache + `golang.org/x/sync/singleflight`
- **Observability**: `log/slog` JSON logger + `github.com/prometheus/client_golang` (`/metrics`) + `/healthz`
- **Testing**: `testing` (`-race`) + `github.com/testcontainers/testcontainers-go/modules/mysql`

```text
articlesvc-kd7/
├── cmd/
│   ├── api/main.go                 # HTTP server, timeouts, graceful shutdown
│   ├── migrate/main.go             # SQL migration runner CLI
│   └── seed/main.go                # Reproducible 1M+ dataset generator
├── internal/
│   ├── cache/                      # Bounded LRU/TTL cache + singleflight
│   ├── config/                     # Environment variable configuration
│   ├── database/                   # MySQL pool setup & migration executor
│   ├── handler/                    # REST handlers (/articles, /healthz)
│   ├── metrics/                    # Prometheus counters & histograms
│   ├── middleware/                 # Request ID, slog logging, panic recovery
│   ├── model/                      # Domain structs & base64url cursor codec
│   ├── repository/                 # Pure database/sql parameterized queries
│   ├── service/                    # Business logic, author resolution, internal edit flow
│   └── validation/                 # Strict JSON decoding & query validation
├── migrations/                     # Embedded SQL up/down migrations
├── scripts/run_benchmarks.sh       # Raw EXPLAIN ANALYZE & machine spec collector
├── tests/integration/              # testcontainers-go MySQL 8 integration suite
├── benchmarks/
│   ├── queries.sql                 # SQL queries for the 4 benchmark scenarios
│   └── results/                    # Raw EXPLAIN ANALYZE outputs & specs
├── docs/
│   ├── ai-usage.md                 # AI usage log & real AI failure evidence
│   └── benchmark-report.md         # Detailed benchmark analysis
├── Dockerfile
├── docker-compose.yml
├── Makefile
├── .env.example
├── go.mod
└── README.md
```

---

## Database Schema & Indexing Strategy

Defined in [`migrations/000001_init_schema.up.sql`](migrations/000001_init_schema.up.sql):

- **`authors`**:
  - `id VARCHAR(64) PRIMARY KEY`
  - `name VARCHAR(255) NOT NULL`
  - `INDEX idx_authors_name (name)`: Covering index lookup for `SELECT id, name FROM authors WHERE name = ? LIMIT 1`.
- **`articles_kd7`**:
  - `id VARCHAR(64) PRIMARY KEY`
  - `author_id VARCHAR(64) NOT NULL` (`FOREIGN KEY REFERENCES authors(id) ON DELETE RESTRICT ON UPDATE CASCADE`)
  - `title VARCHAR(500) NOT NULL`
  - `body MEDIUMTEXT NOT NULL`
  - `created_at DATETIME(6) NOT NULL`
  - `INDEX idx_articles_kd7_author_created (author_id, created_at DESC, id DESC)`: Serves author-filtered newest-first keyset queries in `O(log N)` without filesort.
  - `INDEX idx_articles_kd7_created_id (created_at DESC, id DESC)`: Evaluated and verified via `EXPLAIN ANALYZE` to serve unfiltered newest-first keyset pagination in `~0.1 ms` instead of scanning/sorting 1M+ rows.
  - `FULLTEXT INDEX ftx_articles_kd7_title_body (title, body)`: Built-in InnoDB inverted index for mixed Indonesian and English keyword search.

---

## Caching, Concurrency & Edit Synchronization

- **MySQL Connection Pool**: Configurable via `DB_MAX_OPEN_CONNS` (default `50`), `DB_MAX_IDLE_CONNS` (default `25`), `DB_CONN_MAX_LIFETIME` (`30m`), `DB_CONN_MAX_IDLE_TIME` (`5m`), and per-query `context.WithTimeout` (`5s`).
- **HTTP Server Timeouts & Shutdown**: `ReadTimeout=5s`, `WriteTimeout=10s`, `IdleTimeout=60s`, `MaxBodyBytes=1MiB`, and `SIGINT`/`SIGTERM` graceful shutdown (`10s`).
- **Cache Keys**: Deterministic normalized key `articles:v1:a=<author>&q=<query>&c=<cursor>&l=<limit>`.
- **Eviction & TTL**: Bounded in-memory LRU (`CACHE_MAX_ENTRIES=10000`) with short TTL (`CACHE_TTL=10s`).
- **Stampede Protection**: `golang.org/x/sync/singleflight` with `DoChan` and `context.WithoutCancel` ensures bursts of identical concurrent misses trigger only **one** MySQL query, and one cancelled client does not abort the shared DB fetch for other waiters.
- **Edit Behavior**: `ArticleService.UpdateArticle` updates `title` and `body` inside a SQL transaction without touching `created_at`. InnoDB updates `ftx_articles_kd7_title_body` synchronously upon commit; cached `GET /articles` responses converge after `CACHE_TTL` expires.
- **Failure / Bypass Behavior**: Errors from MySQL are never cached. If `CACHE_ENABLED=false`, cache storage is bypassed while `singleflight` still collapses identical in-flight bursts.

---

## API Documentation

### 1. `POST /articles`
Creates a new article. `id` is optional (client-supplied for idempotency; server generates UUIDv7 if omitted).

**Request:**
```bash
curl -X POST http://127.0.0.1:8080/articles \
  -H "Content-Type: application/json" \
  -d '{
    "id": "client-art-1001",
    "author_id": "auth-longtail-0001",
    "title": "Optimalisasi Basis Data Skala Besar",
    "body": "Composite indexing dan keyset pagination menjaga latency tetap stabil."
  }'
```

**Success (`201 Created`):**
```json
{
  "id": "client-art-1001",
  "author_id": "auth-longtail-0001",
  "author_name": "Dewi Lestari",
  "title": "Optimalisasi Basis Data Skala Besar",
  "body": "Composite indexing dan keyset pagination menjaga latency tetap stabil.",
  "created_at": "2026-12-02T08:09:15.673017Z"
}
```

**Error Responses (`400`, `404`, `409`, `413`, `415`, `500`, `504`):**
```json
{
  "error": {
    "code": "DUPLICATE_ARTICLE_ID",
    "message": "an article with the provided id already exists"
  }
}
```

### 2. `GET /articles`
Lists articles newest-first (`created_at DESC, id DESC`) with keyset pagination.

Query parameters:
- `author` (optional): exact author name (resolved via `SELECT id, name FROM authors WHERE name = ? LIMIT 1`)
- `query` (optional): keyword search across `title` and `body`
- `cursor` (optional): opaque `next_cursor` from previous page
- `limit` (optional, default `20`, max `100`)

**Request:**
```bash
curl "http://127.0.0.1:8080/articles?author=Dewi%20Lestari&limit=2"
```

**Response (`200 OK`, headers include `X-Cache: HIT|MISS` and `X-Request-ID`):**
```json
{
  "items": [
    {
      "id": "client-art-1001",
      "author_id": "auth-longtail-0001",
      "author_name": "Dewi Lestari",
      "title": "Optimalisasi Basis Data Skala Besar",
      "body": "Composite indexing dan keyset pagination menjaga latency tetap stabil.",
      "created_at": "2026-12-02T08:09:15.673017Z"
    }
  ],
  "next_cursor": "eyJ0IjoxNzY0NjYyOTU1NjczMDE3LCJpZCI6ImNsaWVudC1hcnQtMTAwMSJ9",
  "has_more": true,
  "limit": 2
}
```

### 3. Operational Endpoints (Approved in Decision 11)
- `GET /healthz` — Checks MySQL connectivity (`200 OK` or `503 Service Unavailable`).
- `GET /metrics` — Exposes Prometheus metrics (`articlesvc_http_requests_total`, `articlesvc_http_request_duration_seconds`, `articlesvc_cache_requests_total`, `articlesvc_singleflight_shared_total`, `articlesvc_db_query_duration_seconds`).

---

## Setup, Migration, Docker & Tests

### Environment Configuration
Copy `.env.example` to `.env` for local overrides (never commit real secrets):
```bash
cp .env.example .env
```

### Run via Docker Compose (Recommended)
```bash
docker compose up -d --build
```
This starts `mysql:8.4` (with persistent `mysql_data` volume and healthcheck), runs `migrate` to completion, and launches `api` on port `8080`.

### Run Locally Against Running MySQL
```bash
go run ./cmd/migrate
go run ./cmd/api
```

### Run Automated Tests
1. **Unit Tests (with race detector)**:
   ```bash
   go test -v -race ./internal/...
   ```
   Verified result: all unit tests in `internal/cache`, `internal/handler`, `internal/service`, and `internal/validation` pass.

2. **Integration Tests (`testcontainers-go` + real MySQL 8.4 container, requires Docker running)**:
   ```bash
   go test -tags=integration -v ./tests/integration/...
   ```
   Verified result: `TestIntegrationArticlesEndToEnd` (8 subtests covering `POST` validation/idempotency/FK errors, cursor pagination, duplicate author names, mixed ID/EN `FULLTEXT` search, combined filters, article edits preserving `created_at`, `/healthz`, `/metrics`, and DB failure handling) passed in `27.940s`.

---

## Data Seeding & 1M+ Article Benchmarks

### Seed 1,000,000 Articles
Run inside the Docker Compose network (or locally with `DB_*` env vars):
```bash
docker exec articlesvc-kd7-api /app/articlesvc-seed \
  -articles=1000000 -authors=20000 -workers=4 -batch-size=1000 -truncate=true
```
Observed seeding result: `total_authors=20000`, `total_articles=1000000`, `syndication_articles=300000` (30%), `long_tail_sample_articles=52`, `duplicate_name_author_ids=5` in `19.873s`.

### Collect Raw `EXPLAIN` & `EXPLAIN ANALYZE` Plans
```bash
./scripts/run_benchmarks.sh
```

### Actual Benchmark Summary (1,000,000 Articles on Apple M4 / MySQL 8.4.13)
Full analysis: [`docs/benchmark-report.md`](docs/benchmark-report.md). Raw outputs: [`benchmarks/results/`](benchmarks/results/).

| Scenario | Index Used | Rows Examined / Matched | Actual Time | Raw Output |
| --- | --- | --- | --- | --- |
| Unfiltered listing (page 1) | `idx_articles_kd7_created_id` | 21 | **0.109 ms** | [`01-unfiltered-listing.txt`](benchmarks/results/01-unfiltered-listing.txt) |
| Unfiltered listing (cursor page 2) | `idx_articles_kd7_created_id` (range) | 21 | **0.095 ms** | [`01-unfiltered-listing.txt`](benchmarks/results/01-unfiltered-listing.txt) |
| Large author (`Nusantara Wire`, 300k rows) | `idx_authors_name` + `idx_articles_kd7_author_created` | 1 / 21 | **0.006 ms** + **0.038 ms** | [`02-large-author-filter.txt`](benchmarks/results/02-large-author-filter.txt) |
| Long-tail author (`Dewi Lestari`, 52 rows) | `idx_authors_name` + `idx_articles_kd7_author_created` | 1 / 21 | **0.006 ms** + **0.157 ms** | [`03-long-tail-author-filter.txt`](benchmarks/results/03-long-tail-author-filter.txt) |
| Keyword search (`logistik`, ID) | `ftx_articles_kd7_title_body` + filesort | 114,331 sorted -> 21 | **318 ms** | [`04-keyword-search.txt`](benchmarks/results/04-keyword-search.txt) |
| Keyword search (`microservices`, EN/mixed) | `ftx_articles_kd7_title_body` + filesort | 125,248 sorted -> 21 | **340 ms** | [`04-keyword-search.txt`](benchmarks/results/04-keyword-search.txt) |
| Combined (`Nusantara Wire` + `microservices`) | `ftx_articles_kd7_title_body` + filter + filesort | 125,248 -> 37,638 -> 21 | **311 ms** | [`04-keyword-search.txt`](benchmarks/results/04-keyword-search.txt) |

---

## Scalability Considerations & Known Limitations

1. **Duplicate Author Names (`LIMIT 1` Ops Brief Rule)**: Resolving `SELECT id, name FROM authors WHERE name = ? LIMIT 1` without `ORDER BY` is nondeterministic if multiple `authors.id` rows share the same `name`, and articles owned by the other matching author IDs are excluded from `GET /articles?author=...`.
2. **Broad `FULLTEXT` Sorting (`~311–340 ms`)**: Because `FULLTEXT` is ordered by token/doc_id rather than `created_at DESC`, high-frequency terms matching >100k rows trigger a filesort before `LIMIT`. The bounded cache + `singleflight` shields MySQL under bursts, while at 50M rows a dedicated search engine (Elasticsearch/OpenSearch) or relevance-sorted search would be warranted if broad keyword queries are frequent.
3. **MySQL `FULLTEXT` Token Rules**: Default `innodb_ft_min_token_size = 3` ignores 1–2 character tokens (`"AI"`, `"Go"`), and the default English stopword list does not exclude Indonesian stopwords (`"dan"`, `"yang"`).
4. **In-Memory Cache Scope**: Bounded LRU cache is local to each Go process; horizontal scaling across multiple API replicas requires either sticky routing or switching to a shared cache (e.g. Redis).
5. **Short-TTL Eventual Consistency**: Newly created or edited articles may take up to `CACHE_TTL` (`10s`) to appear in previously cached `GET /articles` responses.
6. **Client-Provided `id` Idempotency**: Duplicate retry protection only applies when the client supplies `id`; omitting `id` causes the server to generate a new UUIDv7 per request.

---

## AI Usage & Real AI Failure

- **Mandatory Naming Requirement (`kd7`)**: Per the assessment brief, the Go module is named `articlesvc-kd7`, the main article table is named `articles_kd7`, and this README explicitly includes `Build ID: kd7` and `Source brief: PDF parsed directly`.
- **AI-Assisted Scope**: AI assisted with structured decision mentoring (Decisions 5–11), Go/SQL/Docker implementation, unit & `testcontainers-go` integration test scaffolding, 1M-row seeder creation, and documentation.
- **Real AI Failure (Summary)**: During benchmark script creation (`eaab044`), the AI benchmarked Scenario 4 keyword search using `'skalabilitas'`, which did not appear in the seeded corpus. Raw `EXPLAIN ANALYZE` proved it returned `rows=0` in `0.0203 ms`, masking the real `FULLTEXT` + `Using filesort` cost. Replacing it with actual corpus keywords (`'logistik'` matching `114,331` rows and `'microservices'` matching `125,248` rows) revealed the true `318 ms` / `340 ms` execution times. Full prompt/evidence/resolution details are documented in [`docs/ai-usage.md`](docs/ai-usage.md).

---

## Git History Overview

The repository preserves full, non-squashed incremental commits across initialization, database/migrations, repositories, cache/service, REST API/observability, unit tests, `testcontainers-go` integration tests, seeder/benchmarks, Docker setup, benchmark results, and documentation (`git log --oneline`).
