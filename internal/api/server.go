package api

import (
	"log/slog"
	"net/http"
	"sync"

	"golang.org/x/time/rate"

	"sandbox-runner/internal/store"
)

// Server wires the HTTP handlers to the store. The log presigner is added to
// this struct in M2-T3.
type Server struct {
	store                *store.Store
	log                  *slog.Logger
	allowedImagePrefixes []string
	metrics              *apiMetrics

	rateLimitPerSec rate.Limit
	rateBurst       int
	rateMu          sync.Mutex
	rateLimits      map[string]*rate.Limiter
}

func New(st *store.Store, log *slog.Logger, allowedImagePrefixes []string) *Server {
	rps, burst := limitersFromEnv(log)
	return &Server{
		store:                st,
		log:                  log,
		allowedImagePrefixes: allowedImagePrefixes,
		metrics:              newAPIMetrics(),
		rateLimitPerSec:      rps,
		rateBurst:            burst,
		rateLimits:           make(map[string]*rate.Limiter),
	}
}

func (s *Server) Handler() http.Handler {
	return s.router()
}

// MetricsHandler serves this server's private Prometheus registry. cmd/api
// mounts it on its own listener so the public API router never exposes
// /metrics.
func (s *Server) MetricsHandler() http.Handler {
	return s.metrics.handler
}
