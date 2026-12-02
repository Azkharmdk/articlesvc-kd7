package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"articlesvc-kd7/internal/model"
	"articlesvc-kd7/internal/repository"
)

type stubArticleService struct {
	createFn func(ctx context.Context, req model.CreateArticleRequest) (model.Article, error)
	listFn   func(ctx context.Context, filter model.ListArticlesFilter) (model.ListArticlesResponse, bool, error)
}

func (s *stubArticleService) CreateArticle(ctx context.Context, req model.CreateArticleRequest) (model.Article, error) {
	return s.createFn(ctx, req)
}

func (s *stubArticleService) ListArticles(ctx context.Context, filter model.ListArticlesFilter) (model.ListArticlesResponse, bool, error) {
	return s.listFn(ctx, filter)
}

type stubPinger struct {
	err error
}

func (s stubPinger) PingContext(context.Context) error {
	return s.err
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestArticleHandlerCreate(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		contentType string
		body        string
		svcErr      error
		wantStatus  int
		wantCode    string
	}{
		{
			name:        "created",
			contentType: "application/json",
			body:        `{"author_id":"auth-1","title":"Halo","body":"Konten artikel"}`,
			wantStatus:  http.StatusCreated,
		},
		{
			name:        "unsupported content type",
			contentType: "text/plain",
			body:        `{"author_id":"auth-1","title":"Halo","body":"Konten"}`,
			wantStatus:  http.StatusUnsupportedMediaType,
			wantCode:    "UNSUPPORTED_MEDIA_TYPE",
		},
		{
			name:        "validation error",
			contentType: "application/json",
			body:        `{"author_id":"","title":"Halo","body":"Konten"}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "VALIDATION_ERROR",
		},
		{
			name:        "author not found",
			contentType: "application/json",
			body:        `{"author_id":"missing","title":"Halo","body":"Konten"}`,
			svcErr:      repository.ErrAuthorNotFound,
			wantStatus:  http.StatusNotFound,
			wantCode:    "AUTHOR_NOT_FOUND",
		},
		{
			name:        "duplicate client id conflict",
			contentType: "application/json",
			body:        `{"id":"art-1","author_id":"auth-1","title":"Halo","body":"Konten"}`,
			svcErr:      repository.ErrDuplicateArticleID,
			wantStatus:  http.StatusConflict,
			wantCode:    "DUPLICATE_ARTICLE_ID",
		},
		{
			name:        "internal database error masked",
			contentType: "application/json",
			body:        `{"author_id":"auth-1","title":"Halo","body":"Konten"}`,
			svcErr:      errors.New("raw sql connection reset"),
			wantStatus:  http.StatusInternalServerError,
			wantCode:    "INTERNAL_ERROR",
		},
		{
			name:        "deadline exceeded",
			contentType: "application/json",
			body:        `{"author_id":"auth-1","title":"Halo","body":"Konten"}`,
			svcErr:      context.DeadlineExceeded,
			wantStatus:  http.StatusGatewayTimeout,
			wantCode:    "GATEWAY_TIMEOUT",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &stubArticleService{
				createFn: func(_ context.Context, req model.CreateArticleRequest) (model.Article, error) {
					if tc.svcErr != nil {
						return model.Article{}, tc.svcErr
					}
					return model.Article{
						ID:         "art-generated",
						AuthorID:   req.AuthorID,
						AuthorName: "Budi",
						Title:      req.Title,
						Body:       req.Body,
						CreatedAt:  now,
					}, nil
				},
			}

			mux := http.NewServeMux()
			NewArticleHandler(svc, testLogger(), 1<<20).RegisterRoutes(mux)

			req := httptest.NewRequest(http.MethodPost, "/articles", bytes.NewBufferString(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tc.wantStatus, rec.Code, rec.Body.String())
			}

			if tc.wantCode != "" {
				var env ErrorEnvelope
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode error envelope: %v", err)
				}
				if env.Error.Code != tc.wantCode {
					t.Fatalf("expected error code %q, got %q", tc.wantCode, env.Error.Code)
				}
			}
		})
	}
}

func TestArticleHandlerListAndHealth(t *testing.T) {
	svc := &stubArticleService{
		listFn: func(_ context.Context, filter model.ListArticlesFilter) (model.ListArticlesResponse, bool, error) {
			return model.ListArticlesResponse{
				Items:   []model.Article{{ID: "a1", Title: "Hello"}},
				Limit:   filter.Limit,
				HasMore: false,
			}, true, nil
		},
	}

	mux := http.NewServeMux()
	NewArticleHandler(svc, testLogger(), 1<<20).RegisterRoutes(mux)
	NewHealthHandler(stubPinger{}).RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/articles?limit=10", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("unexpected GET /articles response: status=%d cache=%s", rec.Code, rec.Header().Get("X-Cache"))
	}

	badReq := httptest.NewRequest(http.MethodGet, "/articles?limit=500", nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad limit, got %d", badRec.Code)
	}

	healthReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	healthRec := httptest.NewRecorder()
	mux.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for healthy /healthz, got %d", healthRec.Code)
	}

	failMux := http.NewServeMux()
	NewHealthHandler(stubPinger{err: errors.New("down")}).RegisterRoutes(failMux)
	failRec := httptest.NewRecorder()
	failMux.ServeHTTP(failRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for unhealthy /healthz, got %d", failRec.Code)
	}
}
