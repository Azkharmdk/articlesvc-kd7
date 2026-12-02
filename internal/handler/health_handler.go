package handler

import (
	"context"
	"net/http"
	"time"
)

// DBPinger checks database connectivity for operational health checks.
type DBPinger interface {
	PingContext(ctx context.Context) error
}

// HealthHandler serves the operational GET /healthz endpoint.
type HealthHandler struct {
	db DBPinger
}

// NewHealthHandler constructs a HealthHandler.
func NewHealthHandler(db DBPinger) *HealthHandler {
	return &HealthHandler{db: db}
}

// RegisterRoutes attaches GET /healthz to mux.
func (h *HealthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.Check)
}

// Check verifies MySQL reachability within a short timeout.
func (h *HealthHandler) Check(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := h.db.PingContext(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "DB_UNAVAILABLE", "database health check failed", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}
