//go:build integration

package objstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"sandbox-runner/internal/api"
	"sandbox-runner/internal/objstore"
	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func clientFromEnv(t *testing.T) *objstore.Client {
	t.Helper()
	endpoint := os.Getenv("S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("S3_ENDPOINT is not set; start MinIO with `docker compose up -d`")
	}
	useSSL := false
	if raw := os.Getenv("S3_USE_SSL"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			t.Fatalf("parse S3_USE_SSL: %v", err)
		}
		useSSL = parsed
	}
	client, err := objstore.New(objstore.Config{
		Endpoint:  endpoint,
		AccessKey: envOr("S3_ACCESS_KEY", "minioadmin"),
		SecretKey: envOr("S3_SECRET_KEY", "minioadmin"),
		Bucket:    envOr("S3_BUCKET", "sandbox-logs"),
		Region:    envOr("S3_REGION", "us-east-1"),
		UseSSL:    useSSL,
	})
	if err != nil {
		t.Fatalf("objstore.New() error = %v", err)
	}
	return client
}

func TestLogKey(t *testing.T) {
	tests := []struct {
		name    string
		attempt int
		want    string
	}{
		{
			name:    "attempt 1",
			attempt: 1,
			want:    "logs/00000000-0000-4000-8000-000000000001/11111111-1111-4111-8111-111111111111/attempt-1.log",
		},
		{
			name:    "attempt 2",
			attempt: 2,
			want:    "logs/00000000-0000-4000-8000-000000000001/11111111-1111-4111-8111-111111111111/attempt-2.log",
		},
	}
	seen := make(map[string]int, len(tests))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := objstore.LogKey("00000000-0000-4000-8000-000000000001", "11111111-1111-4111-8111-111111111111", tt.attempt)
			if got != tt.want {
				t.Fatalf("LogKey() = %q, want %q", got, tt.want)
			}
			if prev, ok := seen[got]; ok {
				t.Fatalf("LogKey() attempt %d collides with attempt %d at %q", tt.attempt, prev, got)
			}
			seen[got] = tt.attempt
		})
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	base := objstore.Config{
		Endpoint:  "http://localhost:9000",
		AccessKey: "minioadmin",
		SecretKey: "minioadmin",
		Bucket:    "sandbox-logs",
		Region:    "us-east-1",
	}
	tests := []struct {
		name   string
		mutate func(*objstore.Config)
	}{
		{name: "empty bucket", mutate: func(c *objstore.Config) { c.Bucket = "" }},
		{name: "missing secret", mutate: func(c *objstore.Config) { c.SecretKey = "" }},
		{name: "empty endpoint", mutate: func(c *objstore.Config) { c.Endpoint = "" }},
		{name: "endpoint path", mutate: func(c *objstore.Config) { c.Endpoint = "http://localhost:9000/extra" }},
		{name: "bad scheme", mutate: func(c *objstore.Config) { c.Endpoint = "ftp://localhost:9000" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			tt.mutate(&cfg)
			if _, err := objstore.New(cfg); err == nil {
				t.Fatal("objstore.New() error = nil, want validation error")
			}
		})
	}
}

func TestPutLogPresignRoundTrip(t *testing.T) {
	client := clientFromEnv(t)
	ctx := context.Background()

	key := objstore.LogKey(
		"00000000-0000-4000-8000-000000000001",
		fmt.Sprintf("roundtrip-%d", time.Now().UnixNano()),
		1,
	)
	payload := []byte("first line\nsecond line\n\x00\xffbinary still byte-for-byte\n")

	if err := client.PutLog(ctx, key, bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("PutLog() error = %v", err)
	}
	location, err := client.PresignGet(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	if !strings.Contains(location, "/sandbox-logs/logs/") {
		t.Errorf("presigned URL %q is not path-style for bucket sandbox-logs", location)
	}

	resp, err := http.Get(location)
	if err != nil {
		t.Fatalf("GET presigned URL error = %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read presigned body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("presigned GET status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("presigned GET body = %q, want %q", body, payload)
	}
}

func TestLogsEndpointRedirectsToMinIO(t *testing.T) {
	client := clientFromEnv(t)
	st := testutil.NewDB(t)
	ctx := context.Background()

	tenantID := testutil.SeedTenant(t)
	apiKey := "key-" + tenantID
	testutil.SeedAPIKey(t, tenantID, apiKey)

	hash := sha256.Sum256([]byte("m2-t3-integration-log-job"))
	job, _, err := st.SubmitJob(ctx, store.SubmitParams{
		TenantID:       tenantID,
		IdempotencyKey: fmt.Sprintf("m2-t3-logs-%d", time.Now().UnixNano()),
		PayloadHash:    hash,
		Image:          "alpine@sha256:" + strings.Repeat("a", 64),
		Argv:           []string{"sh", "-c", "echo hi"},
		Env:            map[string]string{},
		TimeoutSeconds: 30,
		CPUMillis:      500,
		MemoryMB:       256,
		PIDsLimit:      128,
		MaxAttempts:    1,
	})
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}

	payload := []byte("end-to-end log body\n")
	key := objstore.LogKey(tenantID, job.ID, job.Attempts)
	if err := client.PutLog(ctx, key, bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("PutLog() error = %v", err)
	}
	testutil.SetLogFields(t, job.ID, key, int64(len(payload)), false)

	srv := api.New(st, slog.New(slog.NewJSONHandler(io.Discard, nil)),
		[]string{"alpine"}, api.WithLogPresigner(client, 5*time.Minute))
	req := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+job.ID+"/logs", nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("GET logs status = %d, want 302; body=%s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if location == "" {
		t.Fatal("302 response has no Location header")
	}
	resp, err := http.Get(location)
	if err != nil {
		t.Fatalf("GET redirect Location error = %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read redirected body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("redirected GET status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("redirected body = %q, want %q", body, payload)
	}
}
