package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"articlesvc-kd7/internal/cache"
	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/model"
	"articlesvc-kd7/internal/repository"
)

type stubAuthorRepo struct {
	author model.Author
	err    error
	calls  int
}

func (s *stubAuthorRepo) FindFirstIDByName(_ context.Context, _ string) (model.Author, error) {
	s.calls++
	return s.author, s.err
}

type stubArticleRepo struct {
	createFn func(ctx context.Context, article model.Article) (model.Article, error)
	updateFn func(ctx context.Context, input model.UpdateArticleInput) (model.Article, error)
	listFn   func(ctx context.Context, params repository.ListParams) ([]model.Article, error)
	listCalls int
}

func (s *stubArticleRepo) Create(ctx context.Context, article model.Article) (model.Article, error) {
	if s.createFn != nil {
		return s.createFn(ctx, article)
	}
	return article, nil
}

func (s *stubArticleRepo) UpdateContent(ctx context.Context, input model.UpdateArticleInput) (model.Article, error) {
	if s.updateFn != nil {
		return s.updateFn(ctx, input)
	}
	return model.Article{ID: input.ID, Title: input.Title, Body: input.Body}, nil
}

func (s *stubArticleRepo) List(ctx context.Context, params repository.ListParams) ([]model.Article, error) {
	s.listCalls++
	if s.listFn != nil {
		return s.listFn(ctx, params)
	}
	return nil, nil
}

func TestArticleServiceCreateAndEdit(t *testing.T) {
	fixedTime := time.Date(2026, 12, 2, 12, 0, 0, 123456000, time.UTC)
	articleRepo := &stubArticleRepo{
		createFn: func(_ context.Context, a model.Article) (model.Article, error) {
			a.AuthorName = "Budi"
			return a, nil
		},
		updateFn: func(_ context.Context, input model.UpdateArticleInput) (model.Article, error) {
			return model.Article{
				ID:         input.ID,
				AuthorID:   "auth-1",
				AuthorName: "Budi",
				Title:      input.Title,
				Body:       input.Body,
				CreatedAt:  fixedTime.Truncate(time.Microsecond),
			}, nil
		},
	}

	svc := NewArticleService(articleRepo, &stubAuthorRepo{}, cache.NewBoundedArticleCache(false, 0, 0, time.Second, nil), metrics.NewRegistry(), time.Second)
	svc.now = func() time.Time { return fixedTime }

	created, err := svc.CreateArticle(context.Background(), model.CreateArticleRequest{
		AuthorID: " auth-1 ",
		Title:    " Judul ",
		Body:     " Isi ",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected generated UUID")
	}
	if created.Title != "Judul" || created.AuthorID != "auth-1" {
		t.Fatalf("expected trimmed fields, got %+v", created)
	}

	updated, err := svc.UpdateArticle(context.Background(), model.UpdateArticleInput{
		ID:    created.ID,
		Title: " Judul Baru ",
		Body:  " Isi Baru ",
	})
	if err != nil {
		t.Fatalf("unexpected update error: %v", err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("created_at changed on edit: before=%v after=%v", created.CreatedAt, updated.CreatedAt)
	}
}

func TestArticleServiceListPaginationAndAuthorMissing(t *testing.T) {
	t1 := time.Date(2026, 12, 2, 12, 0, 2, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 12, 0, 1, 0, time.UTC)
	t3 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	authorRepo := &stubAuthorRepo{author: model.Author{ID: "auth-1", Name: "Syndicate"}}
	articleRepo := &stubArticleRepo{
		listFn: func(_ context.Context, params repository.ListParams) ([]model.Article, error) {
			if params.Limit != 3 {
				t.Fatalf("expected limit+1 (3), got %d", params.Limit)
			}
			return []model.Article{
				{ID: "a3", CreatedAt: t1},
				{ID: "a2", CreatedAt: t2},
				{ID: "a1", CreatedAt: t3},
			}, nil
		},
	}

	c := cache.NewBoundedArticleCache(true, 100, time.Minute, time.Second, nil)
	svc := NewArticleService(articleRepo, authorRepo, c, nil, time.Second)

	resp, hit, err := svc.ListArticles(context.Background(), model.ListArticlesFilter{
		Author: "Syndicate",
		Limit:  2,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hit || !resp.HasMore || len(resp.Items) != 2 || resp.NextCursor == "" {
		t.Fatalf("unexpected list response: hit=%v resp=%+v", hit, resp)
	}

	// Second call with identical filter should be served from cache.
	_, hit2, err := svc.ListArticles(context.Background(), model.ListArticlesFilter{
		Author: "Syndicate",
		Limit:  2,
	})
	if err != nil || !hit2 || articleRepo.listCalls != 1 {
		t.Fatalf("expected cache hit on second call, hit=%v listCalls=%d err=%v", hit2, articleRepo.listCalls, err)
	}

	// Unknown author returns empty slice without querying articles_kd7.
	missingAuthorSvc := NewArticleService(
		&stubArticleRepo{},
		&stubAuthorRepo{err: repository.ErrAuthorNotFound},
		cache.NewBoundedArticleCache(false, 0, 0, time.Second, nil),
		nil,
		time.Second,
	)
	emptyResp, _, err := missingAuthorSvc.ListArticles(context.Background(), model.ListArticlesFilter{Author: "Nobody"})
	if err != nil {
		t.Fatalf("unexpected error for unknown author: %v", err)
	}
	if len(emptyResp.Items) != 0 || emptyResp.HasMore {
		t.Fatalf("expected empty list for unknown author, got %+v", emptyResp)
	}

	// Invalid cursor fails before calling DB.
	_, _, err = svc.ListArticles(context.Background(), model.ListArticlesFilter{Cursor: "bad-cursor"})
	if !errors.Is(err, model.ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor, got %v", err)
	}
}
