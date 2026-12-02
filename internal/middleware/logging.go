package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"articlesvc-kd7/internal/metrics"
)

type ctxKey string

const requestIDKey ctxKey = "request_id"

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// RequestIDFromContext retrieves the request ID attached by Logging middleware.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

// Observability attaches a request ID, emits structured slog JSON logs, and updates Prometheus metrics.
func Observability(logger *slog.Logger, reg *metrics.Registry, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		reqID := r.Header.Get("X-Request-ID")
		if reqID == "" {
			reqID = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", reqID)

		ctx := context.WithValue(r.Context(), requestIDKey, reqID)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(rec, r.WithContext(ctx))

		duration := time.Since(start)
		statusStr := strconv.Itoa(rec.status)
		routePath := r.URL.Path

		if reg != nil {
			reg.HTTPRequestsTotal.WithLabelValues(r.Method, routePath, statusStr).Inc()
			reg.HTTPRequestDuration.WithLabelValues(r.Method, routePath, statusStr).Observe(duration.Seconds())
		}

		logger.InfoContext(ctx, "http request completed",
			"request_id", reqID,
			"method", r.Method,
			"path", routePath,
			"status", rec.status,
			"duration_ms", float64(duration.Microseconds())/1000.0,
			"cache", rec.Header().Get("X-Cache"),
		)
	})
}
