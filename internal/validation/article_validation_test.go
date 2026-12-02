package validation

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"articlesvc-kd7/internal/model"
)

func TestDecodeCreateArticleRequest(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		maxBytes     int64
		wantErr      error
		wantValField string
	}{
		{
			name: "valid payload without id",
			body: `{"author_id":"auth-1","title":"Berita Teknologi","body":"Isi artikel dalam bahasa Indonesia and English."}`,
		},
		{
			name: "valid payload with optional id",
			body: `{"id":"art-123_abc","author_id":"auth-1","title":"Title","body":"Body"}`,
		},
		{
			name:    "empty body",
			body:    "",
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "unknown field rejected",
			body:    `{"author_id":"auth-1","title":"Title","body":"Body","extra":"nope"}`,
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "trailing json rejected",
			body:    `{"author_id":"auth-1","title":"Title","body":"Body"}{"a":1}`,
			wantErr: ErrInvalidJSON,
		},
		{
			name:     "exceeds max body size",
			body:     `{"author_id":"auth-1","title":"Title","body":"` + strings.Repeat("a", 200) + `"}`,
			maxBytes: 64,
			wantErr:  ErrPayloadTooLarge,
		},
		{
			name:         "missing required fields",
			body:         `{"author_id":"   ","title":"","body":""}`,
			wantValField: "author_id",
		},
		{
			name:         "invalid client id characters",
			body:         `{"id":"bad id!","author_id":"auth-1","title":"Title","body":"Body"}`,
			wantValField: "id",
		},
		{
			name:         "title exceeds 500 runes",
			body:         `{"author_id":"auth-1","title":"` + strings.Repeat("á", 501) + `","body":"Body"}`,
			wantValField: "title",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/articles", bytes.NewBufferString(tc.body))
			got, err := DecodeCreateArticleRequest(req, tc.maxBytes)

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got %v", tc.wantErr, err)
				}
				return
			}
			if tc.wantValField != "" {
				var valErr *ValidationError
				if !errors.As(err, &valErr) {
					t.Fatalf("expected ValidationError, got %v", err)
				}
				if _, ok := valErr.Fields[tc.wantValField]; !ok {
					t.Fatalf("expected validation field %q in %+v", tc.wantValField, valErr.Fields)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.AuthorID != "auth-1" {
				t.Fatalf("expected AuthorID auth-1, got %q", got.AuthorID)
			}
		})
	}
}

func TestParseListArticlesFilter(t *testing.T) {
	validCursor := model.NewCursor(time.Now().UTC(), "art-1").Encode()

	tests := []struct {
		name         string
		rawQuery     string
		wantLimit    int
		wantValField string
	}{
		{
			name:      "defaults",
			rawQuery:  "",
			wantLimit: DefaultLimit,
		},
		{
			name:      "valid filters and cursor",
			rawQuery:  "author=Antara&query=ekonomi&limit=50&cursor=" + url.QueryEscape(validCursor),
			wantLimit: 50,
		},
		{
			name:         "invalid limit non numeric",
			rawQuery:     "limit=abc",
			wantValField: "limit",
		},
		{
			name:         "invalid limit too large",
			rawQuery:     "limit=101",
			wantValField: "limit",
		},
		{
			name:         "invalid limit zero",
			rawQuery:     "limit=0",
			wantValField: "limit",
		},
		{
			name:         "malformed cursor",
			rawQuery:     "cursor=not-valid-base64",
			wantValField: "cursor",
		},
		{
			name:         "query too long",
			rawQuery:     "query=" + strings.Repeat("x", MaxFilterLen+1),
			wantValField: "query",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			values, err := url.ParseQuery(tc.rawQuery)
			if err != nil {
				t.Fatalf("parse query: %v", err)
			}
			got, err := ParseListArticlesFilter(values)
			if tc.wantValField != "" {
				var valErr *ValidationError
				if !errors.As(err, &valErr) {
					t.Fatalf("expected ValidationError, got %v", err)
				}
				if _, ok := valErr.Fields[tc.wantValField]; !ok {
					t.Fatalf("expected field %q in %+v", tc.wantValField, valErr.Fields)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Limit != tc.wantLimit {
				t.Fatalf("expected limit %d, got %d", tc.wantLimit, got.Limit)
			}
		})
	}
}
