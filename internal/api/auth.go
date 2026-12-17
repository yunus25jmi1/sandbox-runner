package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"sandbox-runner/internal/store"
)

type tenantContextKey struct{}

// tenantFrom returns the authenticated tenant placed by requireAuth.
func tenantFrom(ctx context.Context) (store.Tenant, bool) {
	tenant, ok := ctx.Value(tenantContextKey{}).(store.Tenant)
	return tenant, ok
}

// requireAuth resolves the bearer token to a tenant and stores it on the
// request context. Every /v1 route sits behind this middleware; /healthz does
// not.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, prefix) {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "missing bearer token")
			return
		}
		rawKey := strings.TrimSpace(strings.TrimPrefix(header, prefix))
		if rawKey == "" {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "missing bearer token")
			return
		}

		tenant, err := s.store.Authenticate(r.Context(), rawKey)
		if errors.Is(err, store.ErrUnauthorized) {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "invalid api key")
			return
		}
		if err != nil {
			s.logger().Error("authenticate api key", "error", err)
			writeInternal(w)
			return
		}
		ctx := context.WithValue(r.Context(), tenantContextKey{}, tenant)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// logger returns the server logger, falling back to the default so a nil
// logger in tests can never panic a request path.
func (s *Server) logger() *slog.Logger {
	if s.log == nil {
		return slog.Default()
	}
	return s.log
}
