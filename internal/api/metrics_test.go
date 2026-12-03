package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type metricSample struct {
	name   string
	labels map[string]string
	value  float64
}

var metricLabelPattern = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="([^"]*)"`)

func scrapeMetrics(t *testing.T, h http.Handler) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// parseSamples reads the Prometheus text exposition format. The test payloads
// contain no escaped label values, so a small parser is enough.
func parseSamples(t *testing.T, body string) []metricSample {
	t.Helper()
	var samples []metricSample
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		samples = append(samples, parseSample(t, line))
	}
	return samples
}

func parseSample(t *testing.T, line string) metricSample {
	t.Helper()
	labels := make(map[string]string)
	name := line
	value := ""
	if start := strings.IndexByte(line, '{'); start >= 0 {
		end := strings.LastIndexByte(line, '}')
		if end < start {
			t.Fatalf("malformed metric line %q", line)
		}
		name = line[:start]
		for _, match := range metricLabelPattern.FindAllStringSubmatch(line[start+1:end], -1) {
			labels[match[1]] = match[2]
		}
		value = line[end+1:]
	} else {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed metric line %q", line)
		}
		name = fields[0]
		value = fields[1]
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		t.Fatalf("parse metric value in %q: %v", line, err)
	}
	return metricSample{name: name, labels: labels, value: parsed}
}

func labelsMatch(have, want map[string]string) bool {
	for key, value := range want {
		if have[key] != value {
			return false
		}
	}
	return true
}

// valueOf sums every sample of name whose labels contain want. It fails when no
// series matches, so a typo cannot silently compare against zero.
func valueOf(t *testing.T, samples []metricSample, name string, want map[string]string) float64 {
	t.Helper()
	found := false
	var sum float64
	for _, sample := range samples {
		if sample.name == name && labelsMatch(sample.labels, want) {
			found = true
			sum += sample.value
		}
	}
	if !found {
		t.Fatalf("metric %s with labels %v not found", name, want)
	}
	return sum
}

func TestMetricsHTTPRequestLabels(t *testing.T) {
	f := newFixture(t)

	if rec := f.do(t, http.MethodGet, "/healthz", "", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	// An unknown path keeps the chi pattern (with a placeholder), not the raw id.
	if rec := f.get(t, "/v1/jobs/00000000-0000-4000-8000-000000000000"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job status = %d", rec.Code)
	}
	// Unmatched paths use a fixed label.
	if rec := f.do(t, http.MethodGet, "/no-such-route", "", "", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unmatched status = %d", rec.Code)
	}
	// Unauthenticated requests are counted too.
	if rec := f.do(t, http.MethodPost, "/v1/jobs", "", "metrics-401", jsonType, jobBody(imageAlpine)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", rec.Code)
	}
	// Methods outside the closed set collapse to OTHER; chi answers 405.
	f.do(t, http.MethodPut, "/v1/jobs", "Bearer "+f.apiKey, "", "", "")

	samples := parseSamples(t, scrapeMetrics(t, f.metrics))

	checks := []struct {
		labels map[string]string
		want   float64
	}{
		{map[string]string{"method": "GET", "route": "/healthz", "status": "200"}, 1},
		{map[string]string{"method": "GET", "route": "/v1/jobs/{id}", "status": "404"}, 1},
		{map[string]string{"method": "GET", "route": "unmatched", "status": "404"}, 1},
		{map[string]string{"method": "POST", "route": "/v1/jobs", "status": "401"}, 1},
	}
	for _, check := range checks {
		if got := valueOf(t, samples, "sandbox_http_requests_total", check.labels); got != check.want {
			t.Errorf("http_requests%v = %v, want %v", check.labels, got, check.want)
		}
	}

	if got := valueOf(t, samples, "sandbox_http_requests_total", map[string]string{"method": "OTHER"}); got != 1 {
		t.Errorf("OTHER requests = %v, want 1", got)
	}

	allowedMethods := []string{"GET", "POST", "HEAD", "OTHER"}
	for _, sample := range samples {
		if sample.name != "sandbox_http_requests_total" {
			continue
		}
		if !slices.Contains(allowedMethods, sample.labels["method"]) {
			t.Errorf("method label %q is outside the closed set", sample.labels["method"])
		}
		route := sample.labels["route"]
		if route == "" {
			t.Error("route label is empty")
		}
		if strings.Contains(route, "00000000") || strings.Contains(route, "no-such-route") {
			t.Errorf("route label %q leaked a raw path", route)
		}
		for _, banned := range []string{"tenant", "tenant_id", "job", "job_id"} {
			if _, ok := sample.labels[banned]; ok {
				t.Errorf("label %q must not be present", banned)
			}
		}
	}

	// The latency histogram shares the route labels.
	if got := valueOf(t, samples, "sandbox_http_request_duration_seconds_count",
		map[string]string{"method": "GET", "route": "/healthz"}); got != 1 {
		t.Errorf("duration count = %v, want 1", got)
	}
}

func TestMetricsJobsSubmitted(t *testing.T) {
	f := newFixture(t)
	body := jobBody(imageAlpine)

	if rec := f.submit(t, "metrics-created", body); rec.Code != http.StatusCreated {
		t.Fatalf("created status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.submit(t, "metrics-created", body); rec.Code != http.StatusOK {
		t.Fatalf("replayed status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.submit(t, "metrics-created", fmt.Sprintf(`{"image":%q,"timeout_seconds":301}`, imageAlpine)); rec.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.submit(t, "metrics-invalid", `{"image":"alpine:latest"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("validation status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+f.apiKey, "metrics-media", "text/plain", body); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("media type status = %d; body=%s", rec.Code, rec.Body.String())
	}
	tooLarge := fmt.Sprintf(`{"image":%q,"stdin":%q}`, imageAlpine, strings.Repeat("a", 200<<10))
	if rec := f.submit(t, "metrics-large", tooLarge); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large status = %d; body=%s", rec.Code, rec.Body.String())
	}

	samples := parseSamples(t, scrapeMetrics(t, f.metrics))
	want := map[string]float64{
		"created":  1,
		"replayed": 1,
		"conflict": 1,
		"rejected": 3, // validation, media type, and body size
	}
	for result, expected := range want {
		if got := valueOf(t, samples, "sandbox_jobs_submitted_total",
			map[string]string{"result": result}); got != expected {
			t.Errorf("jobs_submitted{result=%q} = %v, want %v", result, got, expected)
		}
	}
}

func TestMetricsNotMountedOnPublicRouter(t *testing.T) {
	f := newFixture(t)

	if rec := f.do(t, http.MethodGet, "/metrics", "", "", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("public /metrics status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}

	body := scrapeMetrics(t, f.metrics)
	if !strings.Contains(body, "# HELP sandbox_http_requests_total") {
		t.Errorf("metrics listener missing http_requests help:\n%s", body)
	}
}

// Each Server owns a private registry, so a fresh fixture starts empty.
func TestMetricsRegistryIsPerServer(t *testing.T) {
	busy := newFixture(t)
	if rec := busy.submit(t, "registry-1", jobBody(imageAlpine)); rec.Code != http.StatusCreated {
		t.Fatalf("submit status = %d; body=%s", rec.Code, rec.Body.String())
	}

	fresh := newFixture(t)
	if body := scrapeMetrics(t, fresh.metrics); strings.Contains(body, "sandbox_jobs_submitted_total{") {
		t.Errorf("fresh registry observed another server's submissions:\n%s", body)
	}
}
