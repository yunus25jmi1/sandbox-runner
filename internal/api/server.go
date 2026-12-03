package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"sandbox-runner/internal/store"
)

const shutdownTimeout = 10 * time.Second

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

// Serve binds addr and blocks until ctx is cancelled, then shuts the HTTP
// server down gracefully. cmd/api ties ctx to SIGINT/SIGTERM.
func (s *Server) Serve(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown http server: %w", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	}
}
