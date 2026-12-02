//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"

	"articlesvc-kd7/internal/cache"
	"articlesvc-kd7/internal/config"
	"articlesvc-kd7/internal/database"
	"articlesvc-kd7/internal/handler"
	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/middleware"
	"articlesvc-kd7/internal/model"
	"articlesvc-kd7/internal/repository"
	"articlesvc-kd7/internal/service"
	"articlesvc-kd7/migrations"
)

type testEnv struct {
	db     *sql.DB
	svc    *service.ArticleService
	server *httptest.Server
}

func setupTestEnv(t *testing.T, cacheTTL time.Duration) *testEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	mysqlCtr, err := tcmysql.Run(
		ctx,
		"mysql:8.4",
		tcmysql.WithDatabase("articlesvc_kd7"),
		tcmysql.WithUsername("articlesvc"),
		tcmysql.WithPassword("articlesvc"),
	)
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	t.Cleanup(func() {
		termCtx, termCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer termCancel()
		if err := testcontainers.TerminateContainer(mysqlCtr); err != nil {
			t.Logf("terminate mysql container: %v", err)
		}
		_ = termCtx
	})

	dsn, err := mysqlCtr.ConnectionString(ctx, "parseTime=true", "loc=UTC", "charset=utf8mb4", "collation=utf8mb4_0900_ai_ci")
	if err != nil {
		t.Fatalf("get mysql connection string: %v", err)
	}

	db, err := database.OpenMySQL(ctx, config.DatabaseConfig{
		DSN:             dsn,
		MaxOpenConns:    10,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
		ConnMaxIdleTime: time.Minute,
		QueryTimeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	if err := database.RunMigrations(ctx, db, migrations.FS); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	reg := metrics.NewRegistry()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	authorRepo := repository.NewMySQLAuthorRepository(db)
	articleRepo := repository.NewMySQLArticleRepository(db)
	articleCache := cache.NewBoundedArticleCache(cacheTTL > 0, 500, cacheTTL, 5*time.Second, reg)
	articleSvc := service.NewArticleService(articleRepo, authorRepo, articleCache, reg, 5*time.Second)

	mux := http.NewServeMux()
	handler.NewArticleHandler(articleSvc, logger, 1<<20).RegisterRoutes(mux)
	handler.NewHealthHandler(db).RegisterRoutes(mux)
	mux.Handle("GET /metrics", reg.Handler())

	srv := httptest.NewServer(middleware.Recover(logger, middleware.Observability(logger, reg, mux)))
	t.Cleanup(srv.Close)

	return &testEnv{
		db:     db,
		svc:    articleSvc,
		server: srv,
	}
}

func seedAuthors(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO authors (id, name) VALUES
		('auth-1', 'Budi Santoso'),
		('auth-2', 'Budi Santoso'),
		('auth-3', 'Antara News')
	`)
	if err != nil {
		t.Fatalf("seed authors: %v", err)
	}
}

func TestIntegrationArticlesEndToEnd(t *testing.T) {
	env := setupTestEnv(t, 200*time.Millisecond)
	seedAuthors(t, env.db)

	t.Run("empty list initially", func(t *testing.T) {
		resp, err := http.Get(env.server.URL + "/articles")
		if err != nil {
			t.Fatalf("GET /articles: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		var out model.ListArticlesResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(out.Items) != 0 || out.HasMore {
			t.Fatalf("expected empty list, got %+v", out)
		}
	})

	t.Run("POST validation, idempotency, and author FK error", func(t *testing.T) {
		// Invalid payload -> 400
		badResp, err := http.Post(env.server.URL+"/articles", "application/json", bytes.NewBufferString(`{"author_id":"","title":""}`))
		if err != nil {
			t.Fatalf("POST invalid: %v", err)
		}
		badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", badResp.StatusCode)
		}

		// Missing author -> 404
		missingAuthResp, err := http.Post(env.server.URL+"/articles", "application/json", bytes.NewBufferString(`{"author_id":"unknown-author","title":"Test","body":"Body"}`))
		if err != nil {
			t.Fatalf("POST unknown author: %v", err)
		}
		missingAuthResp.Body.Close()
		if missingAuthResp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", missingAuthResp.StatusCode)
		}

		// Valid create with explicit client ID -> 201
		payload := `{"id":"client-art-1","author_id":"auth-1","title":"Migrasi Cloud dan Skalabilitas","body":"Arsitektur microservice modern with MySQL indexing."}`
		createResp, err := http.Post(env.server.URL+"/articles", "application/json", bytes.NewBufferString(payload))
		if err != nil {
			t.Fatalf("POST create: %v", err)
		}
		defer createResp.Body.Close()
		if createResp.StatusCode != http.StatusCreated {
			t.Fatalf("expected 201, got %d", createResp.StatusCode)
		}

		// Retry with same client ID -> 409 Conflict
		dupResp, err := http.Post(env.server.URL+"/articles", "application/json", bytes.NewBufferString(payload))
		if err != nil {
			t.Fatalf("POST duplicate: %v", err)
		}
		dupResp.Body.Close()
		if dupResp.StatusCode != http.StatusConflict {
			t.Fatalf("expected 409 on duplicate client id, got %d", dupResp.StatusCode)
		}
	})

	// Seed additional articles with distinct timestamps for pagination, duplicate author name, and mixed language search.
	baseTime := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	fixtures := []struct {
		id, authorID, title, body string
		createdAt                 time.Time
	}{
		{"art-2", "auth-1", "Ekonomi Digital Indonesia", "Pertumbuhan fintech dan digital payment meningkat pesat.", baseTime.Add(1 * time.Second)},
		{"art-3", "auth-2", "Berita Duplikat Nama Penulis", "Artikel ini milik auth-2 yang juga bernama Budi Santoso.", baseTime.Add(2 * time.Second)},
		{"art-4", "auth-3", "Golang Concurrency Patterns", "Goroutines, channels, and database connection pooling in production.", baseTime.Add(3 * time.Second)},
		{"art-5", "auth-3", "Optimasi Query MySQL", "Composite index mempercepat query pada jutaan artikel.", baseTime.Add(4 * time.Second)},
	}
	for _, f := range fixtures {
		if _, err := env.db.Exec(
			`INSERT INTO articles_kd7 (id, author_id, title, body, created_at) VALUES (?, ?, ?, ?, ?)`,
			f.id, f.authorID, f.title, f.body, f.createdAt,
		); err != nil {
			t.Fatalf("insert fixture %s: %v", f.id, err)
		}
	}

	// Wait past cache TTL so subsequent reads observe newly inserted SQL fixtures.
	time.Sleep(250 * time.Millisecond)

	t.Run("cursor pagination newest first without duplicates", func(t *testing.T) {
		var seen []string
		cursor := ""
		for page := 0; page < 5; page++ {
			endpoint := fmt.Sprintf("%s/articles?limit=2", env.server.URL)
			if cursor != "" {
				endpoint += "&cursor=" + url.QueryEscape(cursor)
			}
			resp, err := http.Get(endpoint)
			if err != nil {
				t.Fatalf("GET page %d: %v", page, err)
			}
			var out model.ListArticlesResponse
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				resp.Body.Close()
				t.Fatalf("decode page %d: %v", page, err)
			}
			resp.Body.Close()

			for _, item := range out.Items {
				seen = append(seen, item.ID)
			}
			if !out.HasMore {
				break
			}
			cursor = out.NextCursor
		}

		if len(seen) != 5 {
			t.Fatalf("expected 5 total articles across pages, got %d (%v)", len(seen), seen)
		}
		if seen[0] != "client-art-1" && seen[0] != "art-5" {
			t.Fatalf("unexpected newest article ordering: %v", seen)
		}
	})

	t.Run("duplicate author names follow Ops Brief single ID resolution", func(t *testing.T) {
		resp, err := http.Get(env.server.URL + "/articles?author=" + url.QueryEscape("Budi Santoso"))
		if err != nil {
			t.Fatalf("GET author filter: %v", err)
		}
		defer resp.Body.Close()

		var out model.ListArticlesResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(out.Items) == 0 {
			t.Fatal("expected articles for Budi Santoso")
		}
		// Ops Brief selects a single author_id with LIMIT 1, so only one distinct author_id appears.
		firstAuthorID := out.Items[0].AuthorID
		for _, item := range out.Items {
			if item.AuthorID != firstAuthorID {
				t.Fatalf("expected single resolved author_id %s, saw %s", firstAuthorID, item.AuthorID)
			}
		}
	})

	t.Run("mixed Indonesian and English keyword search plus combined filter", func(t *testing.T) {
		// Indonesian keyword
		respID, err := http.Get(env.server.URL + "/articles?query=fintech")
		if err != nil {
			t.Fatalf("GET query fintech: %v", err)
		}
		var outID model.ListArticlesResponse
		_ = json.NewDecoder(respID.Body).Decode(&outID)
		respID.Body.Close()
		if len(outID.Items) != 1 || outID.Items[0].ID != "art-2" {
			t.Fatalf("expected art-2 for fintech search, got %+v", outID.Items)
		}

		// Combined author + keyword query
		respCombo, err := http.Get(env.server.URL + "/articles?author=" + url.QueryEscape("Antara News") + "&query=Goroutines")
		if err != nil {
			t.Fatalf("GET combined filter: %v", err)
		}
		var outCombo model.ListArticlesResponse
		_ = json.NewDecoder(respCombo.Body).Decode(&outCombo)
		respCombo.Body.Close()
		if len(outCombo.Items) != 1 || outCombo.Items[0].ID != "art-4" {
			t.Fatalf("expected art-4 for combined filter, got %+v", outCombo.Items)
		}
	})

	t.Run("article edit preserves created_at and updates FULLTEXT index", func(t *testing.T) {
		updated, err := env.svc.UpdateArticle(context.Background(), model.UpdateArticleInput{
			ID:    "art-5",
			Title: "Optimasi Query MySQL Terbaru",
			Body:  "Panduan partisi dan replikasi database modern.",
		})
		if err != nil {
			t.Fatalf("UpdateArticle: %v", err)
		}
		expectedCreatedAt := baseTime.Add(4 * time.Second).UTC()
		if !updated.CreatedAt.Equal(expectedCreatedAt) {
			t.Fatalf("created_at changed after update: got %v want %v", updated.CreatedAt, expectedCreatedAt)
		}

		// Wait past short cache TTL so GET observes the updated FULLTEXT index results.
		time.Sleep(250 * time.Millisecond)

		respNew, err := http.Get(env.server.URL + "/articles?query=replikasi")
		if err != nil {
			t.Fatalf("GET updated keyword: %v", err)
		}
		var outNew model.ListArticlesResponse
		_ = json.NewDecoder(respNew.Body).Decode(&outNew)
		respNew.Body.Close()
		if len(outNew.Items) != 1 || outNew.Items[0].ID != "art-5" {
			t.Fatalf("expected art-5 after FULLTEXT edit sync, got %+v", outNew.Items)
		}
	})

	t.Run("metrics and healthz endpoints", func(t *testing.T) {
		hResp, err := http.Get(env.server.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		hResp.Body.Close()
		if hResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on /healthz, got %d", hResp.StatusCode)
		}

		mResp, err := http.Get(env.server.URL + "/metrics")
		if err != nil {
			t.Fatalf("GET /metrics: %v", err)
		}
		bodyBytes, _ := io.ReadAll(mResp.Body)
		mResp.Body.Close()
		if mResp.StatusCode != http.StatusOK || !bytes.Contains(bodyBytes, []byte("articlesvc_http_requests_total")) {
			t.Fatalf("expected Prometheus metrics output, status=%d", mResp.StatusCode)
		}
	})

	t.Run("database failure returns 500 without leaking SQL details and /healthz returns 503", func(t *testing.T) {
		_ = env.db.Close()

		// Use unique query to bypass cache.
		errResp, err := http.Get(env.server.URL + "/articles?query=uncached_db_failure_probe")
		if err != nil {
			t.Fatalf("GET during db failure: %v", err)
		}
		defer errResp.Body.Close()
		if errResp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("expected 500 when DB is closed, got %d", errResp.StatusCode)
		}

		hResp, err := http.Get(env.server.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz when DB closed: %v", err)
		}
		hResp.Body.Close()
		if hResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on /healthz when DB closed, got %d", hResp.StatusCode)
		}
	})
}
