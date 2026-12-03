package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// router builds the HTTP surface. Only /v1/* requires authentication; healthz
// stays reachable for the load balancer.
func (s *Server) router() http.Handler {
	r := chi.NewRouter()
	r.Use(s.metricsMiddleware, middleware.RequestID, middleware.Recoverer, s.requestLog)

	r.Get("/healthz", s.health)

	r.Group(func(r chi.Router) {
		r.Use(s.requireAuth)
		r.With(s.rateLimit).Post("/v1/jobs", s.submitJob)
		r.Get("/v1/jobs/{id}", s.getJob)
		r.Get("/v1/jobs/{id}/logs", s.getJobLogs)
	})
	return r
}

// requestLog records method, route pattern, status, and duration. It logs the
// chi pattern rather than the raw path so job IDs do not spread into logs.
func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)

		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		s.logger().Info("http request",
			"method", r.Method,
			"route", route,
			"status", ww.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", middleware.GetReqID(r.Context()),
		)
	})
}
