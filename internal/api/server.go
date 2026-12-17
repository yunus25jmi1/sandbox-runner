package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"sandbox-runner/internal/store"
)

// LogPresigner returns a short-lived GET URL for one stored log object.
type LogPresigner interface {
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Option customizes a Server at construction time.
type Option func(*Server)

// WithLogPresigner enables GET /v1/jobs/{id}/logs to redirect to presigned
// object-store URLs that expire after ttl.
func WithLogPresigner(p LogPresigner, ttl time.Duration) Option {
	return func(s *Server) {
		s.logPresigner = p
		s.logPresignTTL = ttl
	}
}

// Server wires the HTTP handlers to the store.
type Server struct {
	store                *store.Store
	log                  *slog.Logger
	allowedImagePrefixes []string
	metrics              *apiMetrics
	logPresigner         LogPresigner
	logPresignTTL        time.Duration

	rateLimitPerSec rate.Limit
	rateBurst       int
	rateMu          sync.Mutex
	rateLimits      map[string]*rate.Limiter
}

func New(st *store.Store, log *slog.Logger, allowedImagePrefixes []string, opts ...Option) *Server {
	rps, burst := limitersFromEnv(log)
	s := &Server{
		store:                st,
		log:                  log,
		allowedImagePrefixes: allowedImagePrefixes,
		metrics:              newAPIMetrics(),
		rateLimitPerSec:      rps,
		rateBurst:            burst,
		rateLimits:           make(map[string]*rate.Limiter),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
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
