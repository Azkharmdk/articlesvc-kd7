# Benchmark Report — `articlesvc-kd7` (1,000,000 Seeded Articles)

## 1. Environment & Machine Specifications

All benchmarks were executed against a running Dockerized **MySQL 8.4.13** instance populated by `cmd/seed`.

- **Host CPU**: Apple M4 (`arm64`, 10 cores)
- **Host RAM**: 16 GiB (`17,179,869,184` bytes)
- **OS**: macOS (`Darwin 24.6.0`, `RELEASE_ARM64_T8132`)
- **Database**: MySQL `8.4.13`
- **InnoDB Buffer Pool**: `1,073,741,824` bytes (1 GiB)
- **InnoDB FT Min Token Size**: `3`

Raw environment output: [`benchmarks/results/machine-specs.txt`](../benchmarks/results/machine-specs.txt)

## 2. Dataset Row Counts & Index Inventory

- **Total `authors`**: `20,000`
- **Total `articles_kd7`**: `1,000,000`
- **Syndication author (`Nusantara Wire`, `auth-syndication-0001`)**: `300,000` articles (`30.0%`)
- **Long-tail sample author (`Dewi Lestari`, `auth-longtail-0001`)**: `52` articles (`< 100`)
- **Duplicate author names (`Budi Santoso`)**: `5` distinct `authors.id` values
- **Text mix**: 1/3 Indonesian, 1/3 English, 1/3 mixed Indonesian + English

Indexes on `articles_kd7` (from `SHOW INDEX FROM articles_kd7`):
1. `PRIMARY (id)`
2. `idx_articles_kd7_author_created (author_id ASC, created_at DESC, id DESC)`
3. `idx_articles_kd7_created_id (created_at DESC, id DESC)`
4. `ftx_articles_kd7_title_body (title, body)` (`FULLTEXT`)

Index on `authors`:
1. `PRIMARY (id)`
2. `idx_authors_name (name)`

Raw counts and index output: [`benchmarks/results/row-counts-and-indexes.txt`](../benchmarks/results/row-counts-and-indexes.txt)

---

## 3. Summary of Benchmark Scenarios

| Scenario | Query Scope | Primary Index Used | Full Table Scan? | Rows Examined / Matched | Actual Execution Time |
| --- | --- | --- | --- | --- | --- |
| 1a | Unfiltered listing (page 1, limit 21) | `idx_articles_kd7_created_id` + `authors.PRIMARY` | No | 21 | **0.109 ms** |
| 1b | Unfiltered listing (cursor page 2, limit 21) | `idx_articles_kd7_created_id` (range scan) + `authors.PRIMARY` | No | 21 | **0.095 ms** |
| 2a | Author lookup (`Nusantara Wire`) | `authors.idx_authors_name` (covering) | No | 1 | **0.006 ms** |
| 2b | Large author (`auth-syndication-0001`, 300k rows, page 1) | `idx_articles_kd7_author_created` | No | 21 | **0.038 ms** |
| 2c | Large author (`auth-syndication-0001`, cursor page 2) | `idx_articles_kd7_created_id` (range scan + author filter) | No | 21 | **0.042 ms** |
| 3a | Author lookup (`Dewi Lestari`) | `authors.idx_authors_name` (covering) | No | 1 | **0.006 ms** |
| 3b | Long-tail author (`auth-longtail-0001`, 52 rows) | `idx_articles_kd7_author_created` | No | 21 | **0.157 ms** |
| 4a | Keyword search (`logistik`, Indonesian, 114,331 matches) | `ftx_articles_kd7_title_body` + filesort | No (FT scan + sort) | 114,331 sorted -> 21 | **318 ms** |
| 4b | Keyword search (`microservices`, EN/mixed, 125,248 matches) | `ftx_articles_kd7_title_body` + filesort | No (FT scan + sort) | 125,248 sorted -> 21 | **340 ms** |
| 4c | Combined large author + keyword (`microservices`) | `ftx_articles_kd7_title_body` + filter + filesort | No (FT scan + sort) | 125,248 -> 37,638 -> 21 | **311 ms** |

---

## 4. Detailed Analysis by Scenario

### Scenario 1: Unfiltered Article Listing
- **Query**: Joins `articles_kd7` with `authors` ordered by `created_at DESC, id DESC LIMIT 21`.
- **Execution Plan** ([`01-unfiltered-listing.txt`](../benchmarks/results/01-unfiltered-listing.txt)):
  - Page 1 executes an `Index scan on a using idx_articles_kd7_created_id` reading only 21 rows, followed by 21 `Single-row index lookup on au using PRIMARY`.
  - Cursor Page 2 executes an `Index range scan on a using idx_articles_kd7_created_id` using the pushed index condition `((a.created_at <= ...) and ((a.created_at < ...) or (a.id < ...)))`.
- **Full Table Scan?**: **No**.
- **Index Evaluation**: Evaluating `(created_at DESC, id DESC)` proved essential. Without `idx_articles_kd7_created_id`, MySQL would have to scan and sort 1,000,000 rows (`Using filesort`). With it, unfiltered pagination completes in **~0.10 ms**.

### Scenario 2: Large-Author Filtering (`Nusantara Wire`, 300,000 articles)
- **Query**:
  1. `SELECT id, name FROM authors WHERE name = 'Nusantara Wire' LIMIT 1`
  2. `SELECT ... FROM articles_kd7 a WHERE a.author_id = 'auth-syndication-0001' ORDER BY a.created_at DESC, a.id DESC LIMIT 21` (skipping the `authors` join because `author_name` is already resolved).
- **Execution Plan** ([`02-large-author-filter.txt`](../benchmarks/results/02-large-author-filter.txt)):
  - Step 1 uses a `Covering index lookup on authors using idx_authors_name` (**0.00575 ms**).
  - Page 1 uses `Index lookup on a using idx_articles_kd7_author_created` stopping immediately after 21 rows (**0.0379 ms**), even though the author owns 300,000 rows (`rows=504042` estimated by optimizer).
  - Cursor Page 2 completed in **0.0419 ms**. Notably, for the cursor timestamp `2026-03-01`, the optimizer chose `idx_articles_kd7_created_id` with an `author_id` filter because in the seeded data all 300k syndication rows occurred in early 2026.

### Scenario 3: Long-Tail Author Filtering (`Dewi Lestari`, 52 articles)
- **Execution Plan** ([`03-long-tail-author-filter.txt`](../benchmarks/results/03-long-tail-author-filter.txt)):
  - Author lookup uses `idx_authors_name` (**0.00621 ms**).
  - Article query uses `idx_articles_kd7_author_created` (`rows=52`) returning 21 rows in **0.157 ms**.

### Large Author vs. Long-Tail Author Behavior
- Because both queries use `idx_articles_kd7_author_created (author_id, created_at DESC, id DESC)` with `LIMIT 21` and keyset pagination (not `OFFSET`), **both complete in sub-millisecond time** (~0.04–0.16 ms) regardless of whether the author has 52 or 300,000 rows.
- The difference only appears in **estimated cost / cardinality**: MySQL estimates `504,042` candidate rows for the large author vs `52` for the long-tail author. Under `OFFSET` deep pagination (which we avoided via Decision 6), the large author would degrade linearly while the long-tail author remains capped at 52 rows. Under combined filters (`author` + `query`), however, MySQL may pick `FULLTEXT` over `idx_articles_kd7_author_created`.
- **Partitioning Evaluation**: Based on these benchmarks, partitioning by `author_id` or `created_at` is **not necessary** at 1M rows because composite indexing + keyset pagination already yields `< 0.2 ms` for the 30% skewed author. At 50M rows, time-based range partitioning would mainly help data retention/archival and buffer pool working-set locality rather than single-page keyset lookups.

### Scenario 4: Keyword Search (`FULLTEXT`) & Combined Filter
- **Execution Plan** ([`04-keyword-search.txt`](../benchmarks/results/04-keyword-search.txt)):
  - `'logistik'` (Indonesian): `Full-text index search on a using ftx_articles_kd7_title_body` matches **114,331 rows**, then runs `Sort row IDs: a.created_at DESC, a.id DESC` (`Using filesort`) before `LIMIT 21`, taking **318 ms**.
  - `'microservices'` (English/mixed): matches **125,248 rows**, sorts by `created_at DESC, id DESC`, taking **340 ms**.
  - Combined `'Nusantara Wire'` + `'microservices'`: MySQL uses `ftx_articles_kd7_title_body` first (scanning 125,248 rows), filters `author_id` down to **37,638 rows**, and sorts by `created_at DESC, id DESC`, taking **311 ms**.

---

## 5. Identified Bottlenecks & Possible Optimizations

1. **Primary Bottleneck — Broad `FULLTEXT` Matches Requiring `Using filesort` (~311–340 ms)**:
   - **Why**: InnoDB's `FULLTEXT` index is ordered by `(token, doc_id)`, not by `created_at DESC`. When a common keyword matches >10% of the table (~114k–125k rows at 1M, or ~5M+ rows at 50M), MySQL must collect all matching doc IDs and sort them by `(created_at DESC, id DESC)`.
   - **Mitigations**:
     - The bounded in-memory cache + `singleflight` (Decision 8) absorbs bursty repeated searches so MySQL executes the `~320 ms` query only once per TTL window.
     - At 50M scale, sorting by `FULLTEXT` relevance (`ORDER BY MATCH(...) AGAINST (...) DESC`) with a relevance threshold or offloading search to a dedicated inverted-index engine that stores `created_at` doc values (e.g., Elasticsearch/OpenSearch/Meilisearch) would eliminate the SQL filesort bottleneck.
2. **Combined `author` + `query` Filter on Long-Tail Authors**:
   - Currently, MySQL cannot intersect `idx_articles_kd7_author_created` and `ftx_articles_kd7_title_body` efficiently in a single scan. For a **long-tail author** (<100 rows), scanning `idx_articles_kd7_author_created` (52 rows) and checking `title`/`body` would be orders of magnitude faster than scanning 125,248 `FULLTEXT` matches first if the optimizer picks `FULLTEXT`. For a **large author** (300k rows), `FULLTEXT` first is better only if the keyword is rarer than 30%.
3. **3-Character Token Minimum & English Stopwords**:
   - Default `innodb_ft_min_token_size = 3` ignores 1–2 character tokens (e.g. `"AI"`, `"Go"`), and the default English stopword list does not filter Indonesian stopwords (`"dan"`, `"yang"`), increasing index size for common Indonesian conjunctions.
