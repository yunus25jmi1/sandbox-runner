package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// apiMetrics owns the process-local collectors. Every Server gets a private
// registry, so a second server (or a test fixture) can never collide with the
// default registry. Labels deliberately exclude tenant and job IDs.
type apiMetrics struct {
	registry  *prometheus.Registry
	requests  *prometheus.CounterVec
	duration  *prometheus.HistogramVec
	submitted *prometheus.CounterVec
	handler   http.Handler
}

func newAPIMetrics() *apiMetrics {
	registry := prometheus.NewRegistry()
	m := &apiMetrics{
		registry: registry,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_http_requests_total",
			Help: "HTTP requests served, by method, chi route pattern, and status.",
		}, []string{"method", "route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "sandbox_http_request_duration_seconds",
			Help:    "HTTP request latency in seconds, by method and chi route pattern.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		submitted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_jobs_submitted_total",
			Help: "Job submissions by result: created, replayed, conflict, or rejected.",
		}, []string{"result"}),
	}
	registry.MustRegister(m.requests, m.duration, m.submitted)
	m.handler = promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	return m
}

// metricsMiddleware observes every request, including 401/403/404/429 responses
// and unmatched routes. It wraps the router globally; auth and the rate limiter
// sit inside it. The chi pattern is read after routing because it is empty
// before next.ServeHTTP populates the route context.
func (s *Server) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			route := chi.RouteContext(r.Context()).RoutePattern()
			if route == "" {
				route = "unmatched"
			}
			method := normalizeMethod(r.Method)
			status := ww.Status()
			if status == 0 {
				// The handler never wrote a status (for example, a panic
				// unwinding through a recoverer). Report it as a server error.
				status = http.StatusInternalServerError
			}
			s.metrics.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
			s.metrics.duration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
		}()
		next.ServeHTTP(ww, r)
	})
}

// normalizeMethod keeps the method label to a closed set so an arbitrary client
// verb cannot grow the series count.
func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodHead:
		return method
	default:
		return "OTHER"
	}
}
