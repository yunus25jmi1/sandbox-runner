package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

// A zero-burst limiter never admits, so the 429 path is deterministic without
// sleeping or tuning timeouts.
func TestRateLimitZeroBurstRejectsEverySubmit(t *testing.T) {
	t.Setenv("RATE_LIMIT_RPS", "0")
	t.Setenv("RATE_LIMIT_BURST", "0")
	f := newFixtureServer(t, []string{"alpine"})

	const attempts = 3
	for i := 0; i < attempts; i++ {
		rec := f.submit(t, fmt.Sprintf("rl-%d", i), jobBody(imageAlpine))
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt %d status = %d, want 429; body=%s", i, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Retry-After"); got != "1" {
			t.Errorf("attempt %d Retry-After = %q, want 1", i, got)
		}
		if env := decodeError(t, rec); env.Error.Code != "rate_limited" {
			t.Errorf("attempt %d code = %q, want rate_limited", i, env.Error.Code)
		}
	}

	// GETs and /healthz are never rate limited.
	if rec := f.get(t, "/v1/jobs/00000000-0000-4000-8000-000000000000"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET job status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.do(t, http.MethodGet, "/healthz", "", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}

	samples := parseSamples(t, scrapeMetrics(t, f.metrics))
	if got := valueOf(t, samples, "sandbox_jobs_submitted_total",
		map[string]string{"result": "rejected"}); got != attempts {
		t.Errorf("jobs_submitted rejected = %v, want %d", got, attempts)
	}
}

// One tenant exhausting its bucket must not spend another tenant's tokens.
func TestRateLimitIsPerTenant(t *testing.T) {
	t.Setenv("RATE_LIMIT_RPS", "0")
	t.Setenv("RATE_LIMIT_BURST", "1")
	f, keys := newMultiTenantFixture(t, []string{"alpine"}, 2)

	for i, key := range keys {
		rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+key,
			fmt.Sprintf("isolation-%d", i), jsonType, jobBody(imageAlpine))
		if rec.Code != http.StatusCreated {
			t.Fatalf("tenant %d first submit status = %d, want 201; body=%s", i, rec.Code, rec.Body.String())
		}
	}

	for i, key := range keys {
		rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+key,
			fmt.Sprintf("isolation-again-%d", i), jsonType, jobBody(imageAlpine))
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("tenant %d second submit status = %d, want 429; body=%s", i, rec.Code, rec.Body.String())
		}
	}
}
