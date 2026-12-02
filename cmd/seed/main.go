package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"articlesvc-kd7/internal/config"
	"articlesvc-kd7/internal/database"
	"articlesvc-kd7/migrations"
)

const (
	syndicationAuthorID   = "auth-syndication-0001"
	syndicationAuthorName = "Nusantara Wire"
	longTailAuthorID      = "auth-longtail-0001"
	longTailAuthorName    = "Dewi Lestari"
	duplicateAuthorName   = "Budi Santoso"
)

var (
	indonesianTitles = []string{
		"Transformasi Digital Sektor Perbankan Nasional",
		"Strategi Ketahanan Pangan dan Distribusi Logistik",
		"Perkembangan Infrastruktur Cloud di Indonesia",
		"Kebijakan Energi Terbarukan untuk Industri Manufaktur",
		"Pertumbuhan Ekosistem Startup Teknologi Finansial",
		"Analisis Dampak Suku Bunga terhadap Pasar Obligasi",
		"Inovasi Kecerdasan Buatan di Layanan Publik Daerah",
		"Optimalisasi Basis Data Skala Besar pada Sistem Berita",
	}
	englishTitles = []string{
		"Scaling High Throughput Read Workloads in MySQL",
		"Modern Distributed Caching Patterns for Bursty Traffic",
		"Evaluating Composite Indexes on Skewed Datasets",
		"Building Resilient REST Services in Go",
		"Observability and Latency Budgets in Production Systems",
		"Practical Database Query Tuning Without ORMs",
		"Understanding Keyset Pagination vs Offset Scans",
		"Cloud Infrastructure Cost Optimization Strategies",
	}
	mixedTitles = []string{
		"Implementasi Microservices dan Connection Pooling di Produksi",
		"Panduan Benchmark Query MySQL untuk High Concurrency",
		"Strategi Caching untuk Mengatasi Bursty Read Traffic",
		"Arsitektur Fulltext Search untuk Konten Bahasa Campuran",
		"Mengukur Latency API Golang dengan Prometheus Metrics",
		"Desain Skema Database untuk Skewed Author Distribution",
	}

	indonesianBodies = []string{
		"Laporan ekonomi terbaru menunjukkan adopsi pembayaran digital dan sistem perbankan terbuka terus meningkat di kota besar maupun daerah penyangga.",
		"Penguatan jaringan logistik maritim serta gudang pendingin menjadi kunci stabilitas harga komoditas pangan nasional sepanjang tahun berjalan.",
		"Pemerintah daerah mulai menerapkan layanan administrasi berbasis cloud untuk mempercepat perizinan usaha mikro dan meningkatkan transparansi data.",
		"Investasi pada pembangkit listrik tenaga surya dan efisiensi energi pabrik membantu menekan biaya operasional industri dalam jangka panjang.",
	}
	englishBodies = []string{
		"Engineering teams operating high-volume news platforms frequently encounter extreme author skew where one syndication feed dominates total storage.",
		"Using composite B-Tree indexes aligned with descending creation timestamps prevents expensive filesorts during newest-first article retrieval.",
		"Combining bounded in-memory LRU caching with request deduplication protects relational databases against sudden viral traffic spikes.",
		"Benchmarking real query execution plans with EXPLAIN ANALYZE reveals index bottlenecks that synthetic small-table tests routinely hide.",
	}
	mixedBodies = []string{
		"Dalam skenario read-heavy 100:1, penggunaan connection pooling dan keyset pagination menjaga latency tetap rendah tanpa full table scan.",
		"Tim backend perlu memantau slow query log serta buffer pool hit ratio ketika jumlah artikel menembus puluhan juta baris di MySQL.",
		"Artikel berita sering menggabungkan istilah teknis English seperti microservices, deployment, dan observability dengan narasi bahasa Indonesia.",
		"Pengujian integration test menggunakan container MySQL asli memastikan sintaks SQL, foreign key, dan FULLTEXT index berjalan akurat.",
	}
)

type authorSpec struct {
	id   string
	name string
}

type batchJob struct {
	startIdx int
	count    int
}

func main() {
	articlesCount := flag.Int("articles", 1000000, "Total number of articles to seed")
	authorsCount := flag.Int("authors", 20000, "Total number of authors to seed")
	syndicationRatio := flag.Float64("syndication-ratio", 0.30, "Fraction of articles owned by the single syndication author")
	batchSize := flag.Int("batch-size", 1000, "Number of rows per multi-row INSERT")
	workers := flag.Int("workers", 4, "Number of concurrent DB insert workers")
	seedVal := flag.Int64("seed", 42, "Deterministic PRNG seed")
	truncate := flag.Bool("truncate", false, "Truncate articles_kd7 and authors before seeding")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if *articlesCount <= 0 || *authorsCount < 10 || *batchSize <= 0 || *workers <= 0 {
		logger.Error("invalid flags", "articles", *articlesCount, "authors", *authorsCount, "batch_size", *batchSize, "workers", *workers)
		os.Exit(1)
	}

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config", "error", err)
		os.Exit(1)
	}
	// Ensure pool has enough connections for all seed workers and longer write timeout for large batches.
	if cfg.Database.MaxOpenConns < *workers+2 {
		cfg.Database.MaxOpenConns = *workers + 2
	}

	ctx := context.Background()
	db, err := database.OpenMySQL(ctx, cfg.Database)
	if err != nil {
		logger.Error("open mysql", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := database.RunMigrations(ctx, db, migrations.FS); err != nil {
		logger.Error("run migrations", "error", err)
		os.Exit(1)
	}

	if *truncate {
		logger.Info("truncating existing tables")
		if _, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
			logger.Error("disable fk checks", "error", err)
			os.Exit(1)
		}
		for _, stmt := range []string{"TRUNCATE TABLE articles_kd7", "TRUNCATE TABLE authors"} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				logger.Error("truncate table", "stmt", stmt, "error", err)
				os.Exit(1)
			}
		}
		if _, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1"); err != nil {
			logger.Error("enable fk checks", "error", err)
			os.Exit(1)
		}
	}

	start := time.Now()
	authors := buildAuthors(*authorsCount)
	if err := insertAuthors(ctx, db, authors, *batchSize); err != nil {
		logger.Error("seed authors failed", "error", err)
		os.Exit(1)
	}
	logger.Info("seeded authors", "count", len(authors), "elapsed", time.Since(start).String())

	syndicationLimit := int(float64(*articlesCount) * *syndicationRatio)
	longTailPool := authors[1:] // Exclude syndication author at index 0.

	jobs := make(chan batchJob, (*articlesCount / *batchSize)+1)
	for offset := 0; offset < *articlesCount; offset += *batchSize {
		cnt := *batchSize
		if offset+cnt > *articlesCount {
			cnt = *articlesCount - offset
		}
		jobs <- batchJob{startIdx: offset, count: cnt}
	}
	close(jobs)

	var inserted atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, *workers)
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for job := range jobs {
				if err := insertArticleBatch(ctx, db, job, syndicationLimit, longTailPool, baseTime, *seedVal); err != nil {
					errCh <- fmt.Errorf("worker %d batch %d: %w", workerID, job.startIdx, err)
					return
				}
				n := inserted.Add(int64(job.count))
				if n%100000 == 0 || n == int64(*articlesCount) {
					logger.Info("seeding progress", "inserted", n, "target", *articlesCount, "elapsed", time.Since(start).Round(time.Millisecond).String())
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			logger.Error("seed articles failed", "error", err)
			os.Exit(1)
		}
	}

	if _, err := db.ExecContext(ctx, "ANALYZE TABLE authors, articles_kd7"); err != nil {
		logger.Warn("ANALYZE TABLE warning", "error", err)
	}

	printSummary(ctx, db, logger, time.Since(start))
}

func buildAuthors(total int) []authorSpec {
	authors := make([]authorSpec, 0, total)
	// Index 0: the skewed syndication author (~30% of all articles).
	authors = append(authors, authorSpec{id: syndicationAuthorID, name: syndicationAuthorName})
	// Index 1: deterministic long-tail author for reproducible benchmark queries.
	authors = append(authors, authorSpec{id: longTailAuthorID, name: longTailAuthorName})
	// Indices 2..6: 5 distinct author IDs sharing the exact same name ("Budi Santoso").
	for i := 1; i <= 5; i++ {
		authors = append(authors, authorSpec{
			id:   fmt.Sprintf("auth-dup-%04d", i),
			name: duplicateAuthorName,
		})
	}
	// Additional shared-name cluster ("Siti Aminah").
	for i := 1; i <= 3; i++ {
		authors = append(authors, authorSpec{
			id:   fmt.Sprintf("auth-dup-siti-%04d", i),
			name: "Siti Aminah",
		})
	}
	for len(authors) < total {
		idx := len(authors) + 1
		authors = append(authors, authorSpec{
			id:   fmt.Sprintf("auth-%06d", idx),
			name: fmt.Sprintf("Author %06d", idx),
		})
	}
	return authors
}

func insertAuthors(ctx context.Context, db *sql.DB, authors []authorSpec, batchSize int) error {
	for start := 0; start < len(authors); start += batchSize {
		end := start + batchSize
		if end > len(authors) {
			end = len(authors)
		}
		chunk := authors[start:end]

		var sb strings.Builder
		sb.WriteString("INSERT IGNORE INTO authors (id, name) VALUES ")
		args := make([]any, 0, len(chunk)*2)
		for i, a := range chunk {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString("(?,?)")
			args = append(args, a.id, a.name)
		}
		if _, err := db.ExecContext(ctx, sb.String(), args...); err != nil {
			return fmt.Errorf("insert authors batch %d: %w", start, err)
		}
	}
	return nil
}

func insertArticleBatch(
	ctx context.Context,
	db *sql.DB,
	job batchJob,
	syndicationLimit int,
	longTailPool []authorSpec,
	baseTime time.Time,
	seedVal int64,
) error {
	rng := rand.New(rand.NewSource(seedVal + int64(job.startIdx)))

	var sb strings.Builder
	sb.WriteString("INSERT IGNORE INTO articles_kd7 (id, author_id, title, body, created_at) VALUES ")
	args := make([]any, 0, job.count*5)

	for i := 0; i < job.count; i++ {
		seq := job.startIdx + i
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString("(?,?,?,?,?)")

		var authorID string
		switch {
		case seq < syndicationLimit:
			authorID = syndicationAuthorID
		case seq < syndicationLimit+25:
			// Give the named long-tail benchmark author 25 articles (< 100).
			authorID = longTailAuthorID
		case seq < syndicationLimit+125:
			// Distribute 100 articles across the 5 distinct "Budi Santoso" author IDs.
			authorID = fmt.Sprintf("auth-dup-%04d", (seq%5)+1)
		default:
			// Long-tail distribution across remaining authors (~35 articles each on 1M/20k).
			authorID = longTailPool[rng.Intn(len(longTailPool))].id
		}

		title, body := generateContent(seq, rng)
		// Unique monotonically increasing timestamp with microsecond spacing across ~335 days.
		createdAt := baseTime.Add(time.Duration(seq) * 28 * time.Second).UTC()

		args = append(args,
			fmt.Sprintf("art-seed-%09d", seq+1),
			authorID,
			title,
			body,
			createdAt,
		)
	}

	_, err := db.ExecContext(ctx, sb.String(), args...)
	return err
}

func generateContent(seq int, rng *rand.Rand) (string, string) {
	switch seq % 3 {
	case 0: // Indonesian
		title := fmt.Sprintf("%s #%d", indonesianTitles[rng.Intn(len(indonesianTitles))], seq%5000)
		body := fmt.Sprintf("%s Artikel ini membahas topik ekonomi digital, infrastruktur, dan ketahanan teknologi nasional (batch %d).",
			indonesianBodies[rng.Intn(len(indonesianBodies))], seq%1000)
		return title, body
	case 1: // English
		title := fmt.Sprintf("%s #%d", englishTitles[rng.Intn(len(englishTitles))], seq%5000)
		body := fmt.Sprintf("%s This report covers distributed caching, database indexing, and production scalability (ref %d).",
			englishBodies[rng.Intn(len(englishBodies))], seq%1000)
		return title, body
	default: // Mixed Indonesian + English
		title := fmt.Sprintf("%s #%d", mixedTitles[rng.Intn(len(mixedTitles))], seq%5000)
		body := fmt.Sprintf("%s Pembahasan ini mencakup microservice architecture, optimasi query MySQL, dan cloud deployment (id %d).",
			mixedBodies[rng.Intn(len(mixedBodies))], seq%1000)
		return title, body
	}
}

func printSummary(ctx context.Context, db *sql.DB, logger *slog.Logger, elapsed time.Duration) {
	var totalAuthors, totalArticles, syndicationCount, longTailCount, dupNamesCount int64
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM authors").Scan(&totalAuthors)
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM articles_kd7").Scan(&totalArticles)
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM articles_kd7 WHERE author_id = ?", syndicationAuthorID).Scan(&syndicationCount)
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM articles_kd7 WHERE author_id = ?", longTailAuthorID).Scan(&longTailCount)
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM authors WHERE name = ?", duplicateAuthorName).Scan(&dupNamesCount)

	logger.Info("seeding completed",
		"elapsed", elapsed.Round(time.Millisecond).String(),
		"total_authors", totalAuthors,
		"total_articles", totalArticles,
		"syndication_articles", syndicationCount,
		"long_tail_sample_articles", longTailCount,
		"duplicate_name_author_ids", dupNamesCount,
	)
}
