package api

import (
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"golang.org/x/time/rate"
)

const (
	defaultRateLimitRPS   = 10
	defaultRateLimitBurst = 20
)

// limitersFromEnv reads the per-tenant token-bucket settings once at
// construction. os.LookupEnv is deliberate: an explicit "0" must stay zero
// (a zero-burst limiter never admits) instead of falling back to a default.
// An empty or malformed value is ignored with a warning.
func limitersFromEnv(log *slog.Logger) (rate.Limit, int) {
	rps := nonNegativeIntEnv(log, "RATE_LIMIT_RPS", defaultRateLimitRPS)
	burst := nonNegativeIntEnv(log, "RATE_LIMIT_BURST", defaultRateLimitBurst)
	return rate.Limit(rps), burst
}

func nonNegativeIntEnv(log *slog.Logger, key string, fallback int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		if log == nil {
			log = slog.Default()
		}
		log.Warn("invalid rate limit env, using default", "key", key, "value", raw)
		return fallback
	}
	return value
}

// limiterFor returns the tenant's token bucket, creating it on first use. The
// map is bounded by the tenant set, which is finite (tenants come from
// api_keys).
func (s *Server) limiterFor(tenantID string) *rate.Limiter {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if limiter, ok := s.rateLimits[tenantID]; ok {
		return limiter
	}
	limiter := rate.NewLimiter(s.rateLimitPerSec, s.rateBurst)
	s.rateLimits[tenantID] = limiter
	return limiter
}

// rateLimit enforces the tenant's token bucket. It is mounted only on
// POST /v1/jobs and runs after requireAuth, so the tenant is already on the
// context; GETs and /healthz stay unlimited.
func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant, ok := tenantFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "missing bearer token")
			return
		}
		if !s.limiterFor(tenant.ID).Allow() {
			s.metrics.submitted.WithLabelValues("rejected").Inc()
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, codeRateLimited, "rate limit exceeded")
			return
		}
		next.ServeHTTP(w, r)
	})
}
