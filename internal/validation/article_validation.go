package validation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"articlesvc-kd7/internal/model"
)

const (
	MaxAuthorIDLen  = 64
	MaxArticleIDLen = 64
	MaxTitleRunes   = 500
	MaxBodyBytes    = 1 << 20 // 1 MiB
	MaxFilterLen    = 255
	DefaultLimit    = 20
	MaxLimit        = 100
)

var (
	// ErrPayloadTooLarge indicates the request body exceeded the configured limit.
	ErrPayloadTooLarge = errors.New("request body too large")
	// ErrInvalidJSON indicates syntactically invalid or unexpected JSON input.
	ErrInvalidJSON = errors.New("invalid JSON payload")

	safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ValidationError collects field-level validation failures.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	return "validation failed"
}

// DecodeCreateArticleRequest parses and strictly validates a POST /articles request body.
func DecodeCreateArticleRequest(r *http.Request, maxBodyBytes int64) (model.CreateArticleRequest, error) {
	if maxBodyBytes <= 0 {
		maxBodyBytes = MaxBodyBytes
	}

	limitedBody := http.MaxBytesReader(nil, r.Body, maxBodyBytes)
	defer limitedBody.Close()

	dec := json.NewDecoder(limitedBody)
	dec.DisallowUnknownFields()

	var req model.CreateArticleRequest
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return model.CreateArticleRequest{}, ErrPayloadTooLarge
		}
		if errors.Is(err, io.EOF) {
			return model.CreateArticleRequest{}, fmt.Errorf("%w: empty body", ErrInvalidJSON)
		}
		return model.CreateArticleRequest{}, fmt.Errorf("%w: %v", ErrInvalidJSON, err)
	}

	// Ensure there is no trailing non-whitespace JSON content after the object.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return model.CreateArticleRequest{}, fmt.Errorf("%w: unexpected trailing data", ErrInvalidJSON)
	}

	if err := ValidateCreateArticleRequest(&req); err != nil {
		return model.CreateArticleRequest{}, err
	}

	return req, nil
}

// ValidateCreateArticleRequest validates normalized field values for article creation.
func ValidateCreateArticleRequest(req *model.CreateArticleRequest) error {
	fields := make(map[string]string)

	req.ID = strings.TrimSpace(req.ID)
	req.AuthorID = strings.TrimSpace(req.AuthorID)
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)

	if req.ID != "" {
		if len(req.ID) > MaxArticleIDLen || !safeIDPattern.MatchString(req.ID) {
			fields["id"] = "must be 1-64 characters containing only letters, digits, '-' or '_'"
		}
	}

	if req.AuthorID == "" {
		fields["author_id"] = "is required"
	} else if len(req.AuthorID) > MaxAuthorIDLen || !safeIDPattern.MatchString(req.AuthorID) {
		fields["author_id"] = "must be 1-64 characters containing only letters, digits, '-' or '_'"
	}

	if req.Title == "" {
		fields["title"] = "is required"
	} else if utf8.RuneCountInString(req.Title) > MaxTitleRunes {
		fields["title"] = fmt.Sprintf("must not exceed %d characters", MaxTitleRunes)
	}

	if req.Body == "" {
		fields["body"] = "is required"
	} else if len(req.Body) > MaxBodyBytes {
		fields["body"] = fmt.Sprintf("must not exceed %d bytes", MaxBodyBytes)
	}

	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// ParseListArticlesFilter parses and validates GET /articles query parameters.
func ParseListArticlesFilter(q url.Values) (model.ListArticlesFilter, error) {
	fields := make(map[string]string)

	author := strings.TrimSpace(q.Get("author"))
	if utf8.RuneCountInString(author) > MaxFilterLen {
		fields["author"] = fmt.Sprintf("must not exceed %d characters", MaxFilterLen)
	}

	query := strings.TrimSpace(q.Get("query"))
	if utf8.RuneCountInString(query) > MaxFilterLen {
		fields["query"] = fmt.Sprintf("must not exceed %d characters", MaxFilterLen)
	}

	limit := DefaultLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > MaxLimit {
			fields["limit"] = fmt.Sprintf("must be an integer between 1 and %d", MaxLimit)
		} else {
			limit = parsed
		}
	}

	cursor := strings.TrimSpace(q.Get("cursor"))
	if cursor != "" {
		if _, err := model.DecodeCursor(cursor); err != nil {
			fields["cursor"] = "is malformed or invalid"
		}
	}

	if len(fields) > 0 {
		return model.ListArticlesFilter{}, &ValidationError{Fields: fields}
	}

	return model.ListArticlesFilter{
		Author: author,
		Query:  query,
		Cursor: cursor,
		Limit:  limit,
	}, nil
}
