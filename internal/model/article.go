package model

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrInvalidCursor indicates a malformed or unparseable pagination cursor.
var ErrInvalidCursor = errors.New("invalid pagination cursor")

// Author represents a record in the authors table.
type Author struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Article represents an article record joined with its author name.
type Article struct {
	ID         string    `json:"id"`
	AuthorID   string    `json:"author_id"`
	AuthorName string    `json:"author_name,omitempty"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

// CreateArticleRequest is the JSON payload accepted by POST /articles.
// Optional ID allows client-side idempotency; when empty, the server generates a UUID.
type CreateArticleRequest struct {
	ID       string `json:"id,omitempty"`
	AuthorID string `json:"author_id"`
	Title    string `json:"title"`
	Body     string `json:"body"`
}

// UpdateArticleInput models internal article content edits where created_at stays immutable.
type UpdateArticleInput struct {
	ID    string
	Title string
	Body  string
}

// ListArticlesFilter defines query parameters for GET /articles.
type ListArticlesFilter struct {
	Author string
	Query  string
	Cursor string
	Limit  int
}

// ListArticlesResponse is the JSON envelope returned by GET /articles.
type ListArticlesResponse struct {
	Items      []Article `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
	Limit      int       `json:"limit"`
}

// Cursor encodes the (created_at, id) keyset boundary in UTC microseconds.
type Cursor struct {
	CreatedAtUnixMicro int64  `json:"t"`
	ID                 string `json:"id"`
}

// NewCursor builds a keyset cursor from an Article.
func NewCursor(createdAt time.Time, id string) Cursor {
	return Cursor{
		CreatedAtUnixMicro: createdAt.UTC().UnixMicro(),
		ID:                 id,
	}
}

// CreatedAt returns the cursor timestamp as a UTC time.Time with microsecond precision.
func (c Cursor) CreatedAt() time.Time {
	return time.UnixMicro(c.CreatedAtUnixMicro).UTC()
}

// Encode serializes the cursor into an opaque URL-safe base64 string.
func (c Cursor) Encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor parses and validates an encoded keyset cursor.
func DecodeCursor(token string) (*Cursor, error) {
	if token == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode failed", ErrInvalidCursor)
	}
	var c Cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%w: json decode failed", ErrInvalidCursor)
	}
	if c.CreatedAtUnixMicro <= 0 || c.ID == "" {
		return nil, fmt.Errorf("%w: missing cursor fields", ErrInvalidCursor)
	}
	return &c, nil
}
