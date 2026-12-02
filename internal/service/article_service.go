package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"articlesvc-kd7/internal/cache"
	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/model"
	"articlesvc-kd7/internal/repository"
)

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

// ArticleService orchestrates article creation, internal updates, and cached listing.
type ArticleService struct {
	articles     repository.ArticleRepository
	authors      repository.AuthorRepository
	cache        cache.ListCache
	metrics      *metrics.Registry
	queryTimeout time.Duration
	now          func() time.Time
}

// NewArticleService constructs an ArticleService with its required dependencies.
func NewArticleService(
	articles repository.ArticleRepository,
	authors repository.AuthorRepository,
	listCache cache.ListCache,
	reg *metrics.Registry,
	queryTimeout time.Duration,
) *ArticleService {
	if queryTimeout <= 0 {
		queryTimeout = 5 * time.Second
	}
	return &ArticleService{
		articles:     articles,
		authors:      authors,
		cache:        listCache,
		metrics:      reg,
		queryTimeout: queryTimeout,
		now:          time.Now,
	}
}

// CreateArticle stores a new article, generating a time-ordered UUIDv7 if req.ID is omitted.
func (s *ArticleService) CreateArticle(ctx context.Context, req model.CreateArticleRequest) (model.Article, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		generated, err := uuid.NewV7()
		if err != nil {
			id = uuid.NewString()
		} else {
			id = generated.String()
		}
	}

	article := model.Article{
		ID:        id,
		AuthorID:  strings.TrimSpace(req.AuthorID),
		Title:     strings.TrimSpace(req.Title),
		Body:      strings.TrimSpace(req.Body),
		CreatedAt: s.now().UTC().Truncate(time.Microsecond),
	}

	dbCtx, cancel := context.WithTimeout(ctx, s.queryTimeout)
	defer cancel()

	start := time.Now()
	created, err := s.articles.Create(dbCtx, article)
	s.metrics.ObserveDB("create_article", start)
	if err != nil {
		return model.Article{}, err
	}
	return created, nil
}

// UpdateArticle updates an existing article's title and body without modifying created_at.
// This internal flow keeps the MySQL FULLTEXT index synchronously updated while list caches
// converge via short-TTL eventual consistency.
func (s *ArticleService) UpdateArticle(ctx context.Context, input model.UpdateArticleInput) (model.Article, error) {
	dbCtx, cancel := context.WithTimeout(ctx, s.queryTimeout)
	defer cancel()

	start := time.Now()
	updated, err := s.articles.UpdateContent(dbCtx, model.UpdateArticleInput{
		ID:    strings.TrimSpace(input.ID),
		Title: strings.TrimSpace(input.Title),
		Body:  strings.TrimSpace(input.Body),
	})
	s.metrics.ObserveDB("update_article", start)
	if err != nil {
		return model.Article{}, err
	}
	return updated, nil
}

// ListArticles returns newest-first articles with optional author filter, keyword search,
// and keyset cursor pagination. The boolean return value indicates whether the response came from cache.
func (s *ArticleService) ListArticles(ctx context.Context, filter model.ListArticlesFilter) (model.ListArticlesResponse, bool, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	decodedCursor, err := model.DecodeCursor(filter.Cursor)
	if err != nil {
		return model.ListArticlesResponse{}, false, err
	}

	normalized := model.ListArticlesFilter{
		Author: strings.TrimSpace(filter.Author),
		Query:  strings.TrimSpace(filter.Query),
		Cursor: strings.TrimSpace(filter.Cursor),
		Limit:  limit,
	}

	cacheKey := BuildListCacheKey(normalized)
	return s.cache.GetOrLoad(ctx, cacheKey, func(loadCtx context.Context) (model.ListArticlesResponse, error) {
		return s.loadArticlesFromDB(loadCtx, normalized, decodedCursor)
	})
}

func (s *ArticleService) loadArticlesFromDB(
	ctx context.Context,
	filter model.ListArticlesFilter,
	cursor *model.Cursor,
) (model.ListArticlesResponse, error) {
	params := repository.ListParams{
		Query:  filter.Query,
		Cursor: cursor,
		Limit:  filter.Limit + 1, // Fetch one extra row to determine HasMore without COUNT(*).
	}

	if filter.Author != "" {
		authorStart := time.Now()
		author, err := s.authors.FindFirstIDByName(ctx, filter.Author)
		s.metrics.ObserveDB("find_author_by_name", authorStart)
		if err != nil {
			if errors.Is(err, repository.ErrAuthorNotFound) {
				return model.ListArticlesResponse{
					Items:   []model.Article{},
					HasMore: false,
					Limit:   filter.Limit,
				}, nil
			}
			return model.ListArticlesResponse{}, err
		}
		params.AuthorID = author.ID
		params.AuthorName = author.Name
	}

	listStart := time.Now()
	rows, err := s.articles.List(ctx, params)
	s.metrics.ObserveDB("list_articles", listStart)
	if err != nil {
		return model.ListArticlesResponse{}, err
	}

	hasMore := false
	var nextCursor string
	if len(rows) > filter.Limit {
		hasMore = true
		rows = rows[:filter.Limit]
		last := rows[len(rows)-1]
		nextCursor = model.NewCursor(last.CreatedAt, last.ID).Encode()
	}

	if rows == nil {
		rows = []model.Article{}
	}

	return model.ListArticlesResponse{
		Items:      rows,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Limit:      filter.Limit,
	}, nil
}

// BuildListCacheKey returns a deterministic, collision-free cache key for normalized filter inputs.
func BuildListCacheKey(f model.ListArticlesFilter) string {
	return fmt.Sprintf(
		"articles:v1:a=%s&q=%s&c=%s&l=%s",
		url.QueryEscape(f.Author),
		url.QueryEscape(f.Query),
		url.QueryEscape(f.Cursor),
		strconv.Itoa(f.Limit),
	)
}
