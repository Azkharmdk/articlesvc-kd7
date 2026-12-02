package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds all Prometheus metrics exposed by articlesvc-kd7.
type Registry struct {
	promRegistry            *prometheus.Registry
	HTTPRequestsTotal       *prometheus.CounterVec
	HTTPRequestDuration     *prometheus.HistogramVec
	CacheRequestsTotal      *prometheus.CounterVec
	SingleflightSharedTotal prometheus.Counter
	DBQueryDuration         *prometheus.HistogramVec
}

// NewRegistry creates an isolated Prometheus registry with application and Go runtime metrics.
func NewRegistry() *Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	httpRequestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "articlesvc_http_requests_total",
			Help: "Total number of HTTP requests handled by method, path, and status.",
		},
		[]string{"method", "path", "status"},
	)

	httpRequestDuration := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "articlesvc_http_request_duration_seconds",
			Help:    "HTTP request latency distribution in seconds.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		},
		[]string{"method", "path", "status"},
	)

	cacheRequestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "articlesvc_cache_requests_total",
			Help: "Total number of article list cache lookups by outcome (hit, miss, bypass).",
		},
		[]string{"result"},
	)

	singleflightSharedTotal := prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "articlesvc_singleflight_shared_total",
			Help: "Total number of concurrent requests deduplicated by singleflight.",
		},
	)

	dbQueryDuration := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "articlesvc_db_query_duration_seconds",
			Help:    "MySQL query duration distribution by operation.",
			Buckets: []float64{0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
		},
		[]string{"operation"},
	)

	reg.MustRegister(
		httpRequestsTotal,
		httpRequestDuration,
		cacheRequestsTotal,
		singleflightSharedTotal,
		dbQueryDuration,
	)

	return &Registry{
		promRegistry:            reg,
		HTTPRequestsTotal:       httpRequestsTotal,
		HTTPRequestDuration:     httpRequestDuration,
		CacheRequestsTotal:      cacheRequestsTotal,
		SingleflightSharedTotal: singleflightSharedTotal,
		DBQueryDuration:         dbQueryDuration,
	}
}

// Handler returns the HTTP handler serving /metrics.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.promRegistry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}

// ObserveDB records the elapsed time of a database operation.
func (r *Registry) ObserveDB(operation string, start time.Time) {
	if r == nil {
		return
	}
	r.DBQueryDuration.WithLabelValues(operation).Observe(time.Since(start).Seconds())
}
