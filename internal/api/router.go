package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// router builds the HTTP surface. Only /v1/* requires authentication; healthz
// stays reachable for the load balancer.
func (s *Server) router() http.Handler {
	mux := chi.NewRouter()
	mux.Use(s.metricsMiddleware, middleware.RequestID, sanitizeRequestID, s.requestLog, s.recoverer, headNoBody, middleware.GetHead)

	mux.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, codeNotFound, "route not found")
	})
	mux.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		for _, method := range allowedMethodsFor(mux, r.URL.Path) {
			w.Header().Add("Allow", method)
		}
		writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "method not allowed")
	})

	mux.Get("/healthz", s.health)

	mux.Group(func(r chi.Router) {
		r.Use(s.requireAuth)
		r.With(s.rateLimit).Post("/v1/jobs", s.submitJob)
		r.Get("/v1/jobs/{id}", s.getJob)
		r.Get("/v1/jobs/{id}/logs", s.getJobLogs)
	})
	return mux
}

// headNoBody drops the response body for HEAD requests so the result matches
// the wire behaviour net/http applies, including under httptest recorders.
func headNoBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w = &headResponseWriter{ResponseWriter: w}
		}
		next.ServeHTTP(w, r)
	})
}

type headResponseWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *headResponseWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *headResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return len(p), nil
}

// allowedMethodsFor lists the methods the router would accept for path, so a
// 405 response keeps the standard Allow header.
func allowedMethodsFor(mux *chi.Mux, path string) []string {
	var allowed []string
	for _, method := range []string{
		http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions,
	} {
		if mux.Match(chi.NewRouteContext(), method, path) {
			allowed = append(allowed, method)
		}
	}
	return allowed
}

const maxRequestIDLength = 64

// sanitizeRequestID replaces client-supplied request IDs that are empty, too
// long, or contain characters outside printable ASCII with a fresh random ID,
// so X-Request-Id cannot spoof or bloat the structured request logs.
func sanitizeRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !safeRequestID(middleware.GetReqID(r.Context())) {
			ctx := context.WithValue(r.Context(), middleware.RequestIDKey, newRequestID())
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

func safeRequestID(id string) bool {
	if len(id) == 0 || len(id) > maxRequestIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// recoverer turns a handler panic into the spec's 500 internal envelope. The
// panic value and stack go to the structured log only; clients never see them.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				s.logger().Error("panic recovered",
					"method", r.Method,
					"route", routeLabel(r),
					"request_id", middleware.GetReqID(r.Context()),
					"panic_type", fmt.Sprintf("%T", rec),
					"stack", string(debug.Stack()),
				)
				writeInternal(w)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// routeLabel returns the chi route pattern, or "unmatched" when routing did not
// select a pattern. Raw paths are never used as labels.
func routeLabel(r *http.Request) string {
	route := chi.RouteContext(r.Context()).RoutePattern()
	if route == "" {
		return "unmatched"
	}
	return route
}

// requestLog records method, route pattern, status, and duration. It logs the
// chi pattern rather than the raw path so job IDs do not spread into logs.
func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			s.logger().Info("http request",
				"method", r.Method,
				"route", routeLabel(r),
				"status", ww.Status(),
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", middleware.GetReqID(r.Context()),
			)
		}()
		next.ServeHTTP(ww, r)
	})
}
