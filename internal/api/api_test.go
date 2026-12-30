package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"sandbox-runner/internal/api"
	"sandbox-runner/internal/testutil"
)

const (
	jsonType  = "application/json"
	byteLimit = 64 << 10
	argvLimit = 64
)

var (
	imageAlpine = "alpine@sha256:" + strings.Repeat("a", 64)
	imageGit    = "alpine/git@sha256:" + strings.Repeat("b", 64)
	imageEvil   = "alpine-evil@sha256:" + strings.Repeat("c", 64)
)

// jobResponseKeys is the exact docs/spec.md §8 key set, sorted.
var jobResponseKeys = []string{
	"argv",
	"attempts",
	"cpu_millis",
	"created_at",
	"env_keys",
	"exit_code",
	"failure_reason",
	"finished_at",
	"has_stdin",
	"id",
	"image",
	"lease_expires_at",
	"log_bytes",
	"log_truncated",
	"max_attempts",
	"memory_mb",
	"pids_limit",
	"started_at",
	"status",
	"timeout_seconds",
}

type fixture struct {
	handler  http.Handler
	metrics  http.Handler
	apiKey   string
	tenantID string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWithPrefixes(t, []string{"alpine"})
}

func newFixtureWithPrefixes(t *testing.T, prefixes []string) *fixture {
	t.Helper()
	// These fixtures exercise handlers, not the rate limiter, and several tests
	// submit more than the production burst from one tenant. Lift the limits
	// before api.New reads them; the rate-limit test builds its own server.
	t.Setenv("RATE_LIMIT_RPS", "1000000")
	t.Setenv("RATE_LIMIT_BURST", "1000000")
	return newFixtureServer(t, prefixes)
}

// newFixtureServer builds a fixture from the current rate-limit environment, so
// a test can pick the limiter settings before constructing the server.
func newFixtureServer(t *testing.T, prefixes []string, opts ...api.Option) *fixture {
	t.Helper()
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)
	apiKey := "key-" + tenantID
	testutil.SeedAPIKey(t, tenantID, apiKey)
	srv := api.New(st, slog.New(slog.NewJSONHandler(io.Discard, nil)), prefixes, opts...)
	return &fixture{
		handler:  srv.Handler(),
		metrics:  srv.MetricsHandler(),
		apiKey:   apiKey,
		tenantID: tenantID,
	}
}

// newFixtureWithPresigner builds a high-rate-limit fixture wired to presigner.
func newFixtureWithPresigner(t *testing.T, presigner api.LogPresigner, ttl time.Duration) *fixture {
	t.Helper()
	t.Setenv("RATE_LIMIT_RPS", "1000000")
	t.Setenv("RATE_LIMIT_BURST", "1000000")
	return newFixtureServer(t, []string{"alpine"}, api.WithLogPresigner(presigner, ttl))
}

// newMultiTenantFixture builds one server with n tenants and returns their keys.
func newMultiTenantFixture(t *testing.T, prefixes []string, n int) (*fixture, []string) {
	t.Helper()
	st := testutil.NewDB(t)
	keys := make([]string, n)
	for i := range keys {
		tenantID := testutil.SeedTenant(t)
		keys[i] = fmt.Sprintf("key-%d-%s", i, tenantID)
		testutil.SeedAPIKey(t, tenantID, keys[i])
	}
	srv := api.New(st, slog.New(slog.NewJSONHandler(io.Discard, nil)), prefixes)
	return &fixture{handler: srv.Handler(), metrics: srv.MetricsHandler(), apiKey: keys[0]}, keys
}

func (f *fixture) do(t *testing.T, method, path, authHeader, idemKey, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) submit(t *testing.T, idemKey, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+f.apiKey, idemKey, jsonType, body)
}

func (f *fixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	return f.do(t, http.MethodGet, path, "Bearer "+f.apiKey, "", "", "")
}

type errorEnvelope struct {
	Error struct {
		Code    string        `json:"code"`
		Message string        `json:"message"`
		Details []fieldDetail `json:"details"`
	} `json:"error"`
}

type fieldDetail struct {
	Field string `json:"field"`
	Issue string `json:"issue"`
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorEnvelope {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
	}
	if env.Error.Code == "" {
		t.Fatalf("error envelope missing code; body=%s", rec.Body.String())
	}
	if env.Error.Details == nil {
		t.Fatalf("error details must be an array, not null; body=%s", rec.Body.String())
	}
	return env
}

func (e errorEnvelope) hasField(field string) bool {
	return slices.ContainsFunc(e.Error.Details, func(d fieldDetail) bool {
		return d.Field == field
	})
}

// assertJobResponse enforces the exact 20-key DTO and returns the raw keys plus
// the typed response.
func assertJobResponse(t *testing.T, rec *httptest.ResponseRecorder) (map[string]json.RawMessage, api.JobResponse) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode job response: %v; body=%s", err, rec.Body.String())
	}
	got := make([]string, 0, len(raw))
	for key := range raw {
		got = append(got, key)
	}
	sort.Strings(got)
	if !slices.Equal(got, jobResponseKeys) {
		t.Fatalf("job response keys = %v, want exactly %v", got, jobResponseKeys)
	}

	var typed api.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &typed); err != nil {
		t.Fatalf("decode typed job response: %v", err)
	}
	return raw, typed
}

func jobBody(image string) string {
	return fmt.Sprintf(`{"image":%q}`, image)
}

func TestSubmitCreateAndReplay(t *testing.T) {
	f := newFixture(t)
	body := fmt.Sprintf(`{"image":%q,"argv":["sh","-c","true"],"env":{"B":"2","A":"1"},"stdin":"stdin-secret"}`, imageAlpine)

	first := f.submit(t, "create-1", body)
	if first.Code != http.StatusCreated {
		t.Fatalf("first submit status = %d, want 201; body=%s", first.Code, first.Body.String())
	}
	raw, job := assertJobResponse(t, first)
	if job.Status != "queued" {
		t.Errorf("status = %q, want queued", job.Status)
	}
	if !slices.Equal(job.Argv, []string{"sh", "-c", "true"}) {
		t.Errorf("argv = %v", job.Argv)
	}
	if !slices.Equal(job.EnvKeys, []string{"A", "B"}) {
		t.Errorf("env_keys = %v, want sorted [A B]", job.EnvKeys)
	}
	if !job.HasStdin {
		t.Error("has_stdin = false, want true")
	}
	if job.TimeoutSeconds != 300 || job.CPUMillis != 500 || job.MemoryMB != 512 ||
		job.PIDsLimit != 128 || job.MaxAttempts != 2 || job.Attempts != 0 {
		t.Errorf("defaults = %+v", job)
	}
	if string(raw["exit_code"]) != "null" || string(raw["failure_reason"]) != "null" ||
		string(raw["log_bytes"]) != "null" || string(raw["started_at"]) != "null" {
		t.Errorf("nullable fields not null: %s", first.Body.String())
	}
	// Env values and stdin are inputs only; the DTO carries env_keys and a flag.
	if strings.Contains(first.Body.String(), "stdin-secret") {
		t.Error("response leaked stdin")
	}

	second := f.submit(t, "create-1", body)
	if second.Code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200; body=%s", second.Code, second.Body.String())
	}
	if first.Body.String() != second.Body.String() {
		t.Errorf("replay body differs\nfirst:  %s\nsecond: %s", first.Body.String(), second.Body.String())
	}

	conflict := f.submit(t, "create-1", jobBody(imageAlpine))
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409; body=%s", conflict.Code, conflict.Body.String())
	}
	if env := decodeError(t, conflict); env.Error.Code != "idempotency_conflict" {
		t.Errorf("conflict code = %q", env.Error.Code)
	}
}

func TestSubmitCanonicalDefaults(t *testing.T) {
	f := newFixture(t)

	minimal := f.submit(t, "canonical-1", jobBody(imageAlpine))
	if minimal.Code != http.StatusCreated {
		t.Fatalf("minimal status = %d; body=%s", minimal.Code, minimal.Body.String())
	}
	_, first := assertJobResponse(t, minimal)

	explicit := fmt.Sprintf(`{
		"image":%q,"argv":[],"env":{},"stdin":null,
		"timeout_seconds":300,"cpu_millis":500,"memory_mb":512,
		"pids_limit":128,"max_attempts":2
	}`, imageAlpine)
	replay := f.submit(t, "canonical-1", explicit)
	if replay.Code != http.StatusOK {
		t.Fatalf("explicit-defaults status = %d, want 200; body=%s", replay.Code, replay.Body.String())
	}
	_, second := assertJobResponse(t, replay)
	if first.ID != second.ID {
		t.Errorf("explicit defaults produced a different job: %s vs %s", first.ID, second.ID)
	}

	// Adding env to the previously minimal payload changes the hash.
	churn := fmt.Sprintf(`{"image":%q,"env":{"A":"1","B":"2"}}`, imageAlpine)
	churnReplay := f.submit(t, "canonical-1", churn)
	if churnReplay.Code != http.StatusConflict {
		t.Errorf("added env status = %d, want 409", churnReplay.Code)
	}

	// A real change is a conflict, not a replay.
	changed := f.submit(t, "canonical-1", fmt.Sprintf(`{"image":%q,"timeout_seconds":301}`, imageAlpine))
	if changed.Code != http.StatusConflict {
		t.Fatalf("changed payload status = %d, want 409", changed.Code)
	}

	// Same env in a different spelling order replays.
	envA := f.submit(t, "canonical-env", fmt.Sprintf(`{"image":%q,"env":{"B":"2","A":"1"}}`, imageAlpine))
	if envA.Code != http.StatusCreated {
		t.Fatalf("envA status = %d; body=%s", envA.Code, envA.Body.String())
	}
	envB := f.submit(t, "canonical-env", fmt.Sprintf(`{"image":%q,"env":{"A":"1","B":"2"}}`, imageAlpine))
	if envB.Code != http.StatusOK {
		t.Fatalf("envB status = %d, want 200; body=%s", envB.Code, envB.Body.String())
	}
}

func TestSubmitValidation(t *testing.T) {
	argv65, err := json.Marshal(makeArgv(argvLimit+1, 1))
	if err != nil {
		t.Fatalf("marshal argv65: %v", err)
	}
	hugeArgv, err := json.Marshal([]string{strings.Repeat("a", byteLimit+1)})
	if err != nil {
		t.Fatalf("marshal huge argv: %v", err)
	}
	env65, err := json.Marshal(makeEnv(65, 1))
	if err != nil {
		t.Fatalf("marshal env65: %v", err)
	}
	hugeEnv, err := json.Marshal(map[string]string{"K": strings.Repeat("v", byteLimit+1)})
	if err != nil {
		t.Fatalf("marshal huge env: %v", err)
	}
	hugeStdin, err := json.Marshal(map[string]any{
		"image": imageAlpine,
		"stdin": strings.Repeat("s", byteLimit+1),
	})
	if err != nil {
		t.Fatalf("marshal huge stdin: %v", err)
	}

	tests := []struct {
		name        string
		idemKey     string
		skipIdemKey bool
		body        string
		wantField   string
	}{
		{
			name:      "tag instead of digest",
			body:      `{"image":"alpine:latest"}`,
			wantField: "image",
		},
		{
			name:      "digest not sha256",
			body:      `{"image":"alpine@sha256:deadbeef"}`,
			wantField: "image",
		},
		{
			name:      "sibling prefix",
			body:      jobBody(imageEvil),
			wantField: "image",
		},
		{
			name:      "sibling segment prefix",
			body:      fmt.Sprintf(`{"image":%q}`, "alpinex/git@sha256:"+strings.Repeat("d", 64)),
			wantField: "image",
		},
		{
			name:      "empty image",
			body:      `{"image":""}`,
			wantField: "image",
		},
		{
			name:      "timeout low",
			body:      fmt.Sprintf(`{"image":%q,"timeout_seconds":0}`, imageAlpine),
			wantField: "timeout_seconds",
		},
		{
			name:      "timeout high",
			body:      fmt.Sprintf(`{"image":%q,"timeout_seconds":3601}`, imageAlpine),
			wantField: "timeout_seconds",
		},
		{
			name:      "cpu low",
			body:      fmt.Sprintf(`{"image":%q,"cpu_millis":99}`, imageAlpine),
			wantField: "cpu_millis",
		},
		{
			name:      "cpu high",
			body:      fmt.Sprintf(`{"image":%q,"cpu_millis":2001}`, imageAlpine),
			wantField: "cpu_millis",
		},
		{
			name:      "memory low",
			body:      fmt.Sprintf(`{"image":%q,"memory_mb":63}`, imageAlpine),
			wantField: "memory_mb",
		},
		{
			name:      "memory high",
			body:      fmt.Sprintf(`{"image":%q,"memory_mb":3073}`, imageAlpine),
			wantField: "memory_mb",
		},
		{
			name:      "pids low",
			body:      fmt.Sprintf(`{"image":%q,"pids_limit":15}`, imageAlpine),
			wantField: "pids_limit",
		},
		{
			name:      "pids high",
			body:      fmt.Sprintf(`{"image":%q,"pids_limit":513}`, imageAlpine),
			wantField: "pids_limit",
		},
		{
			name:      "attempts low",
			body:      fmt.Sprintf(`{"image":%q,"max_attempts":0}`, imageAlpine),
			wantField: "max_attempts",
		},
		{
			name:      "attempts high",
			body:      fmt.Sprintf(`{"image":%q,"max_attempts":6}`, imageAlpine),
			wantField: "max_attempts",
		},
		{
			name:      "argv too many elements",
			body:      fmt.Sprintf(`{"image":%q,"argv":%s}`, imageAlpine, argv65),
			wantField: "argv",
		},
		{
			name:      "argv too many bytes",
			body:      fmt.Sprintf(`{"image":%q,"argv":%s}`, imageAlpine, hugeArgv),
			wantField: "argv",
		},
		{
			name:      "env too many keys",
			body:      fmt.Sprintf(`{"image":%q,"env":%s}`, imageAlpine, env65),
			wantField: "env",
		},
		{
			name:      "env too many bytes",
			body:      fmt.Sprintf(`{"image":%q,"env":%s}`, imageAlpine, hugeEnv),
			wantField: "env",
		},
		{
			name:      "stdin too large",
			body:      string(hugeStdin),
			wantField: "stdin",
		},
		{
			name:      "argv null element",
			body:      fmt.Sprintf(`{"image":%q,"argv":["ok",null]}`, imageAlpine),
			wantField: "argv",
		},
		{
			name:      "argv top-level null",
			body:      fmt.Sprintf(`{"image":%q,"argv":null}`, imageAlpine),
			wantField: "argv",
		},
		{
			name:      "env null value",
			body:      fmt.Sprintf(`{"image":%q,"env":{"K":null}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "env top-level null",
			body:      fmt.Sprintf(`{"image":%q,"env":null}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "timeout null",
			body:      fmt.Sprintf(`{"image":%q,"timeout_seconds":null}`, imageAlpine),
			wantField: "timeout_seconds",
		},
		{
			name:      "cpu null",
			body:      fmt.Sprintf(`{"image":%q,"cpu_millis":null}`, imageAlpine),
			wantField: "cpu_millis",
		},
		{
			name:      "memory null",
			body:      fmt.Sprintf(`{"image":%q,"memory_mb":null}`, imageAlpine),
			wantField: "memory_mb",
		},
		{
			name:      "pids null",
			body:      fmt.Sprintf(`{"image":%q,"pids_limit":null}`, imageAlpine),
			wantField: "pids_limit",
		},
		{
			name:      "attempts null",
			body:      fmt.Sprintf(`{"image":%q,"max_attempts":null}`, imageAlpine),
			wantField: "max_attempts",
		},
		{
			name:      "malformed json",
			body:      `{"image":`,
			wantField: "body",
		},
		{
			name:      "unknown field",
			body:      fmt.Sprintf(`{"image":%q,"bogus":true}`, imageAlpine),
			wantField: "body",
		},
		{
			name:      "wrong field type",
			body:      fmt.Sprintf(`{"image":%q,"timeout_seconds":"soon"}`, imageAlpine),
			wantField: "body",
		},
		{
			name:      "trailing token",
			body:      jobBody(imageAlpine) + jobBody(imageAlpine),
			wantField: "body",
		},
		{
			name:      "image tag with space",
			body:      `{"image":"alpine:bad tag@sha256:` + strings.Repeat("a", 64) + `"}`,
			wantField: "image",
		},
		{
			name:      "image tag with at sign",
			body:      `{"image":"alpine:bad@tag@sha256:` + strings.Repeat("a", 64) + `"}`,
			wantField: "image",
		},
		{
			name:      "image tag with NUL",
			body:      `{"image":"alpine:bad\u0000tag@sha256:` + strings.Repeat("a", 64) + `"}`,
			wantField: "image",
		},
		{
			name:        "missing idempotency key",
			skipIdemKey: true,
			body:        jobBody(imageAlpine),
			wantField:   "Idempotency-Key",
		},
		{
			name:      "idempotency key too long",
			idemKey:   strings.Repeat("k", 129),
			body:      jobBody(imageAlpine),
			wantField: "Idempotency-Key",
		},
		{
			name:      "idempotency key not printable",
			idemKey:   "bad\x00key",
			body:      jobBody(imageAlpine),
			wantField: "Idempotency-Key",
		},
	}

	f := newFixture(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idemKey := tc.idemKey
			if idemKey == "" && !tc.skipIdemKey {
				idemKey = "v-" + strings.ReplaceAll(tc.name, " ", "-")
			}
			rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+f.apiKey, idemKey, jsonType, tc.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			env := decodeError(t, rec)
			if env.Error.Code != "validation_failed" {
				t.Errorf("code = %q, want validation_failed", env.Error.Code)
			}
			if !env.hasField(tc.wantField) {
				t.Errorf("details = %+v, want field %q", env.Error.Details, tc.wantField)
			}
		})
	}
}

func makeArgv(n, size int) []string {
	argv := make([]string, n)
	for i := range argv {
		argv[i] = strings.Repeat("a", size)
	}
	return argv
}

func makeEnv(n, valueSize int) map[string]string {
	env := make(map[string]string, n)
	for i := 0; i < n; i++ {
		env[fmt.Sprintf("K%03d", i)] = strings.Repeat("v", valueSize)
	}
	return env
}

func TestSubmitBodyTooLarge(t *testing.T) {
	f := newFixture(t)
	body := fmt.Sprintf(`{"image":%q,"stdin":%q}`, imageAlpine, strings.Repeat("a", 200<<10))

	rec := f.submit(t, "too-large", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
	if env := decodeError(t, rec); env.Error.Code != "request_too_large" {
		t.Errorf("code = %q", env.Error.Code)
	}
}

func TestSubmitContentType(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		wantStatus  int
	}{
		{name: "text plain", contentType: "text/plain", wantStatus: http.StatusUnsupportedMediaType},
		{name: "missing", contentType: "", wantStatus: http.StatusUnsupportedMediaType},
		{name: "json with charset", contentType: "application/json; charset=utf-8", wantStatus: http.StatusCreated},
		{name: "json uppercase type", contentType: "Application/JSON", wantStatus: http.StatusCreated},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			contentType := tc.contentType
			if tc.name == "missing" {
				// The helper omits the header when the value is empty; that is the
				// "missing Content-Type" case.
				contentType = ""
			}
			rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+f.apiKey, "ct-"+tc.name, contentType, jobBody(imageAlpine))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusUnsupportedMediaType {
				if env := decodeError(t, rec); env.Error.Code != "unsupported_media_type" {
					t.Errorf("code = %q", env.Error.Code)
				}
			}
		})
	}
}

func TestAuthentication(t *testing.T) {
	f := newFixture(t)

	revokedTenant := testutil.SeedTenant(t)
	revokedKey := "key-" + revokedTenant
	testutil.SeedAPIKey(t, revokedTenant, revokedKey)
	testutil.RevokeAPIKey(t, revokedKey)

	tests := []struct {
		name   string
		header string
	}{
		{name: "missing", header: ""},
		{name: "unknown key", header: "Bearer does-not-exist"},
		{name: "wrong scheme", header: "Token " + f.apiKey},
		{name: "revoked key", header: "Bearer " + revokedKey},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(t, http.MethodPost, "/v1/jobs", tc.header, "auth-"+tc.name, jsonType, jobBody(imageAlpine))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
			}
			if env := decodeError(t, rec); env.Error.Code != "unauthorized" {
				t.Errorf("code = %q", env.Error.Code)
			}
		})
	}

	// Spec §4 allows any 16–128 printable ASCII key, including spaces. The
	// bearer parser must pass every byte after "Bearer " through unchanged.
	spaceKey := " key-with-outer-space "
	spaceTenant := testutil.SeedTenant(t)
	testutil.SeedAPIKey(t, spaceTenant, spaceKey)
	rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+spaceKey, "auth-space-key", jsonType, jobBody(imageAlpine))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 for a spec-valid key with spaces; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuthStoreErrorWithNilLogger(t *testing.T) {
	t.Setenv("RATE_LIMIT_RPS", "")
	t.Setenv("RATE_LIMIT_BURST", "")
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)
	key := "key-" + tenantID
	testutil.SeedAPIKey(t, tenantID, key)

	srv := api.New(st, nil, []string{"alpine"})
	st.Close()

	req := httptest.NewRequest(http.MethodGet,
		"/v1/jobs/00000000-0000-4000-8000-000000000000", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
}

func TestGetJobAndLogs(t *testing.T) {
	f := newFixture(t)
	created := f.submit(t, "get-1", jobBody(imageAlpine))
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d; body=%s", created.Code, created.Body.String())
	}
	_, job := assertJobResponse(t, created)

	t.Run("get own job", func(t *testing.T) {
		rec := f.get(t, "/v1/jobs/"+job.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		_, got := assertJobResponse(t, rec)
		if got.ID != job.ID {
			t.Errorf("id = %q, want %q", got.ID, job.ID)
		}
	})

	t.Run("cross tenant", func(t *testing.T) {
		otherTenant := testutil.SeedTenant(t)
		otherKey := "key-" + otherTenant
		testutil.SeedAPIKey(t, otherTenant, otherKey)
		rec := f.do(t, http.MethodGet, "/v1/jobs/"+job.ID, "Bearer "+otherKey, "", "", "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); env.Error.Code != "not_found" {
			t.Errorf("code = %q", env.Error.Code)
		}
	})

	t.Run("unknown job", func(t *testing.T) {
		rec := f.get(t, "/v1/jobs/00000000-0000-4000-8000-000000000000")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if env := decodeError(t, rec); env.Error.Code != "not_found" {
			t.Errorf("code = %q", env.Error.Code)
		}
	})

	t.Run("malformed job id", func(t *testing.T) {
		paths := []string{
			"/v1/jobs/not-a-uuid",
			"/v1/jobs/not-a-uuid/logs",
			"/v1/jobs/" + strings.ToUpper(job.ID),
		}
		for _, path := range paths {
			rec := f.get(t, path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404; body=%s", path, rec.Code, rec.Body.String())
			}
			if env := decodeError(t, rec); env.Error.Code != "not_found" {
				t.Errorf("%s code = %q, want not_found", path, env.Error.Code)
			}
		}
	})

	t.Run("logs not ready", func(t *testing.T) {
		rec := f.get(t, "/v1/jobs/"+job.ID+"/logs")
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); env.Error.Code != "logs_not_ready" {
			t.Errorf("code = %q", env.Error.Code)
		}
	})

	t.Run("logs unknown job", func(t *testing.T) {
		rec := f.get(t, "/v1/jobs/00000000-0000-4000-8000-000000000000/logs")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if env := decodeError(t, rec); env.Error.Code != "not_found" {
			t.Errorf("code = %q", env.Error.Code)
		}
	})
}

type fakePresigner struct {
	mu    sync.Mutex
	key   string
	ttl   time.Duration
	calls int
	url   string
	err   error
}

func (p *fakePresigner) PresignGet(_ context.Context, key string, ttl time.Duration) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.key = key
	p.ttl = ttl
	if p.err != nil {
		return "", p.err
	}
	return p.url, nil
}

func (p *fakePresigner) snapshot() (key string, ttl time.Duration, calls int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key, p.ttl, p.calls
}

func TestGetJobLogsPresigned(t *testing.T) {
	t.Run("presigner redirects", func(t *testing.T) {
		presigner := &fakePresigner{url: "https://logs.example.test/signed"}
		f := newFixtureWithPresigner(t, presigner, 5*time.Minute)
		created := f.submit(t, "logs-presign-1", jobBody(imageAlpine))
		if created.Code != http.StatusCreated {
			t.Fatalf("create status = %d; body=%s", created.Code, created.Body.String())
		}
		_, job := assertJobResponse(t, created)

		logKey := "logs/" + f.tenantID + "/" + job.ID + "/attempt-1.log"
		testutil.SetLogFields(t, job.ID, logKey, 12, false)

		rec := f.get(t, "/v1/jobs/"+job.ID+"/logs")
		if rec.Code != http.StatusFound {
			t.Fatalf("logs status = %d, want 302; body=%s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Location"); got != presigner.url {
			t.Errorf("Location = %q, want %q", got, presigner.url)
		}
		key, ttl, calls := presigner.snapshot()
		if calls != 1 || key != logKey || ttl != 5*time.Minute {
			t.Errorf("PresignGet() = (calls %d, key %q, ttl %s), want (1, %q, 5m)",
				calls, key, ttl, logKey)
		}

		// A job that has not produced a log object stays 409 and does not call
		// the presigner.
		noLog := f.submit(t, "logs-presign-2", jobBody(imageAlpine))
		if noLog.Code != http.StatusCreated {
			t.Fatalf("second create status = %d; body=%s", noLog.Code, noLog.Body.String())
		}
		_, noLogJob := assertJobResponse(t, noLog)
		rec = f.get(t, "/v1/jobs/"+noLogJob.ID+"/logs")
		if rec.Code != http.StatusConflict {
			t.Fatalf("logs without object status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); env.Error.Code != "logs_not_ready" {
			t.Errorf("code = %q, want logs_not_ready", env.Error.Code)
		}
		if _, _, calls := presigner.snapshot(); calls != 1 {
			t.Errorf("presigner called %d times, want 1", calls)
		}
	})

	t.Run("no presigner remains not ready", func(t *testing.T) {
		f := newFixture(t)
		created := f.submit(t, "logs-no-presigner", jobBody(imageAlpine))
		if created.Code != http.StatusCreated {
			t.Fatalf("create status = %d; body=%s", created.Code, created.Body.String())
		}
		_, job := assertJobResponse(t, created)
		testutil.SetLogFields(t, job.ID, "logs/"+f.tenantID+"/"+job.ID+"/attempt-1.log", 4, false)

		rec := f.get(t, "/v1/jobs/"+job.ID+"/logs")
		if rec.Code != http.StatusConflict {
			t.Fatalf("logs status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); env.Error.Code != "logs_not_ready" {
			t.Errorf("code = %q, want logs_not_ready", env.Error.Code)
		}
	})

	t.Run("presign error is internal", func(t *testing.T) {
		presigner := &fakePresigner{err: errors.New("store unavailable")}
		f := newFixtureWithPresigner(t, presigner, 5*time.Minute)
		created := f.submit(t, "logs-presign-err", jobBody(imageAlpine))
		if created.Code != http.StatusCreated {
			t.Fatalf("create status = %d; body=%s", created.Code, created.Body.String())
		}
		_, job := assertJobResponse(t, created)
		testutil.SetLogFields(t, job.ID, "logs/"+f.tenantID+"/"+job.ID+"/attempt-1.log", 4, false)

		rec := f.get(t, "/v1/jobs/"+job.ID+"/logs")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("logs status = %d, want 500; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); env.Error.Code != "internal" {
			t.Errorf("code = %q, want internal", env.Error.Code)
		}
	})
}

func TestImageAllowlist(t *testing.T) {
	t.Run("segment boundary", func(t *testing.T) {
		f := newFixture(t)
		tests := []struct {
			name     string
			image    string
			wantCode int
		}{
			{name: "root repo", image: imageAlpine, wantCode: http.StatusCreated},
			{name: "child repo", image: imageGit, wantCode: http.StatusCreated},
			{name: "tagged digest", image: "alpine:3.19@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusCreated},
			{name: "sibling with hyphen", image: imageEvil, wantCode: http.StatusUnprocessableEntity},
			{name: "sibling prefix", image: "alpinex@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
			{name: "parent segment", image: "alpine/../evil@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
			{name: "dot segment", image: "alpine/./evil@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
			{name: "ellipsis segment", image: "alpine/...@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
			{name: "double slash", image: "alpine//evil@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
			{name: "trailing slash", image: "alpine/@sha256:" + strings.Repeat("d", 64), wantCode: http.StatusUnprocessableEntity},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rec := f.submit(t, "allow-"+tc.name, jobBody(tc.image))
				if rec.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantCode, rec.Body.String())
				}
				if tc.wantCode == http.StatusUnprocessableEntity {
					if env := decodeError(t, rec); !env.hasField("image") {
						t.Errorf("details = %+v, want image", env.Error.Details)
					}
				}
			})
		}
	})

	t.Run("deny all when unset", func(t *testing.T) {
		f := newFixtureWithPrefixes(t, nil)
		rec := f.submit(t, "deny-all", jobBody(imageAlpine))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}
		if env := decodeError(t, rec); !env.hasField("image") {
			t.Errorf("details = %+v, want image", env.Error.Details)
		}
	})
}

func TestHealthz(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodGet, "/healthz", "", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status = %q, want ok", body.Status)
	}
}

func TestUnknownFieldIssueDoesNotEchoPayload(t *testing.T) {
	f := newFixture(t)
	longField := strings.Repeat("x", 4096)
	body := fmt.Sprintf(`{"image":%q,%q:1}`, imageAlpine, longField)

	rec := f.submit(t, "unknown-field-echo", body)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), longField) {
		t.Errorf("error response echoed the unknown field name")
	}
}

func TestNoFourHundredResponses(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name        string
		contentType string
		body        string
	}{
		{name: "garbage", contentType: jsonType, body: "{"},
		{name: "wrong type content", contentType: "text/plain", body: "x"},
		{name: "oversized", contentType: jsonType, body: strings.Repeat("x", 200<<10)},
		{name: "trailing", contentType: jsonType, body: jobBody(imageAlpine) + "{}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(t, http.MethodPost, "/v1/jobs", "Bearer "+f.apiKey, "no400-"+tc.name, tc.contentType, tc.body)
			if rec.Code == http.StatusBadRequest {
				t.Fatalf("v1 must never answer 400; body=%s", rec.Body.String())
			}
		})
	}
}

func TestErrorEnvelopeHasEmptyDetailsArray(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodGet, "/v1/jobs/not-a-uuid", "Bearer "+f.apiKey, "", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	// Raw shape matters: details is [] not null.
	var raw struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := string(raw.Error["details"]); got != "[]" {
		t.Errorf("details = %s, want []", got)
	}
}
