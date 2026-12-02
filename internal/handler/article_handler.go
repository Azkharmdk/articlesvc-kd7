package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"articlesvc-kd7/internal/model"
	"articlesvc-kd7/internal/repository"
	"articlesvc-kd7/internal/validation"
)

// ArticleService defines the business operations needed by ArticleHandler.
type ArticleService interface {
	CreateArticle(ctx context.Context, req model.CreateArticleRequest) (model.Article, error)
	ListArticles(ctx context.Context, filter model.ListArticlesFilter) (model.ListArticlesResponse, bool, error)
}

// ArticleHandler handles HTTP endpoints for articles.
type ArticleHandler struct {
	service      ArticleService
	logger       *slog.Logger
	maxBodyBytes int64
}

// NewArticleHandler constructs an ArticleHandler.
func NewArticleHandler(svc ArticleService, logger *slog.Logger, maxBodyBytes int64) *ArticleHandler {
	return &ArticleHandler{
		service:      svc,
		logger:       logger,
		maxBodyBytes: maxBodyBytes,
	}
}

// RegisterRoutes attaches the article endpoints to mux.
func (h *ArticleHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /articles", h.CreateArticle)
	mux.HandleFunc("GET /articles", h.ListArticles)
}

// CreateArticle handles POST /articles.
func (h *ArticleHandler) CreateArticle(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json", nil)
		return
	}

	req, err := validation.DecodeCreateArticleRequest(r, h.maxBodyBytes)
	if err != nil {
		h.handleDecodeOrValidationError(w, err)
		return
	}

	created, err := h.service.CreateArticle(r.Context(), req)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusCreated, created)
}

// ListArticles handles GET /articles.
func (h *ArticleHandler) ListArticles(w http.ResponseWriter, r *http.Request) {
	filter, err := validation.ParseListArticlesFilter(r.URL.Query())
	if err != nil {
		h.handleDecodeOrValidationError(w, err)
		return
	}

	resp, cacheHit, err := h.service.ListArticles(r.Context(), filter)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	if cacheHit {
		w.Header().Set("X-Cache", "HIT")
	} else {
		w.Header().Set("X-Cache", "MISS")
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *ArticleHandler) handleDecodeOrValidationError(w http.ResponseWriter, err error) {
	var valErr *validation.ValidationError
	switch {
	case errors.Is(err, validation.ErrPayloadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body exceeds maximum allowed size", nil)
	case errors.Is(err, validation.ErrInvalidJSON):
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
	case errors.As(err, &valErr):
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "request validation failed", valErr.Fields)
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request", nil)
	}
}

func (h *ArticleHandler) handleServiceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, repository.ErrAuthorNotFound):
		writeError(w, http.StatusNotFound, "AUTHOR_NOT_FOUND", "referenced author_id does not exist", nil)
	case errors.Is(err, repository.ErrDuplicateArticleID):
		writeError(w, http.StatusConflict, "DUPLICATE_ARTICLE_ID", "an article with the provided id already exists", nil)
	case errors.Is(err, model.ErrInvalidCursor):
		writeError(w, http.StatusBadRequest, "INVALID_CURSOR", "cursor is malformed or invalid", nil)
	case errors.Is(err, context.DeadlineExceeded):
		h.logger.WarnContext(r.Context(), "request timed out", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusGatewayTimeout, "GATEWAY_TIMEOUT", "database request timed out", nil)
	default:
		h.logger.ErrorContext(r.Context(), "internal error handling request", "path", r.URL.Path, "method", r.Method, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error", nil)
	}
}
