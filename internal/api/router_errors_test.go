package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type testEnvelope struct {
	Error struct {
		Code    string        `json:"code"`
		Message string        `json:"message"`
		Details []fieldDetail `json:"details"`
	} `json:"error"`
}

func decodeTestEnvelope(t *testing.T, rec *httptest.ResponseRecorder) testEnvelope {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var env testEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
	}
	if env.Error.Details == nil {
		t.Fatalf("details must be an array, not null; body=%s", rec.Body.String())
	}
	return env
}

func TestRouterNotFoundEnvelope(t *testing.T) {
	srv := New(nil, slog.New(slog.NewJSONHandler(io.Discard, nil)), []string{"alpine"})

	req := httptest.NewRequest(http.MethodGet, "/no-such-route", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	env := decodeTestEnvelope(t, rec)
	if env.Error.Code != codeNotFound {
		t.Errorf("code = %q, want %q", env.Error.Code, codeNotFound)
	}
	if len(env.Error.Details) != 0 {
		t.Errorf("details = %+v, want empty", env.Error.Details)
	}

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsRec := httptest.NewRecorder()
	srv.MetricsHandler().ServeHTTP(metricsRec, metricsReq)
	want := `sandbox_http_requests_total{method="GET",route="unmatched",status="404"} 1`
	if !strings.Contains(metricsRec.Body.String(), want) {
		t.Errorf("metrics missing %q:\n%s", want, metricsRec.Body.String())
	}
}

func TestRouterMethodNotAllowedEnvelope(t *testing.T) {
	srv := New(nil, slog.New(slog.NewJSONHandler(io.Discard, nil)), []string{"alpine"})

	req := httptest.NewRequest(http.MethodPut, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405; body=%s", rec.Code, rec.Body.String())
	}
	env := decodeTestEnvelope(t, rec)
	if env.Error.Code != codeMethodNotAllowed {
		t.Errorf("code = %q, want %q", env.Error.Code, codeMethodNotAllowed)
	}
	if len(env.Error.Details) != 0 {
		t.Errorf("details = %+v, want empty", env.Error.Details)
	}
	if got := rec.Header().Values("Allow"); !containsString(got, http.MethodGet) {
		t.Errorf("Allow = %v, want to include GET", got)
	}
}

func TestRouterRecoveredPanicEnvelope(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	// A nil store makes /healthz panic inside the handler, exercising the real
	// router middleware chain without adding a production test seam.
	srv := New(nil, logger, []string{"alpine"})

	const reqID = "panic-test-request-id"
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Request-Id", reqID)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	env := decodeTestEnvelope(t, rec)
	if env.Error.Code != codeInternal {
		t.Errorf("code = %q, want %q", env.Error.Code, codeInternal)
	}
	body := rec.Body.String()
	for _, leaked := range []string{"panic", "goroutine", "stack", "runtime error", "nil pointer", ".go:"} {
		if strings.Contains(body, leaked) {
			t.Errorf("response body leaked %q: %s", leaked, body)
		}
	}

	var sawPanicLog, sawRequestLog bool
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if entry["request_id"] != reqID {
			continue
		}
		switch entry["msg"] {
		case "panic recovered":
			sawPanicLog = true
			if entry["level"] != "ERROR" {
				t.Errorf("panic log level = %v, want ERROR", entry["level"])
			}
			if entry["method"] != http.MethodGet || entry["route"] != "/healthz" {
				t.Errorf("panic log method/route = %v/%v, want GET /healthz",
					entry["method"], entry["route"])
			}
		case "http request":
			sawRequestLog = true
			if entry["status"] != float64(http.StatusInternalServerError) {
				t.Errorf("request log status = %v, want 500", entry["status"])
			}
			if entry["route"] != "/healthz" {
				t.Errorf("request log route = %v, want /healthz", entry["route"])
			}
		}
	}
	if !sawPanicLog {
		t.Errorf("missing panic log with request_id %q:\n%s", reqID, logBuf.String())
	}
	if !sawRequestLog {
		t.Errorf("missing request log with request_id %q:\n%s", reqID, logBuf.String())
	}

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsRec := httptest.NewRecorder()
	srv.MetricsHandler().ServeHTTP(metricsRec, metricsReq)
	want := `sandbox_http_requests_total{method="GET",route="/healthz",status="500"} 1`
	if !strings.Contains(metricsRec.Body.String(), want) {
		t.Errorf("metrics missing %q:\n%s", want, metricsRec.Body.String())
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
