package config_test

import (
	"strings"
	"testing"
	"time"

	"sandbox-runner/internal/config"
)

func clearS3Env(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"S3_ENDPOINT", "S3_ACCESS_KEY", "S3_SECRET_KEY",
		"S3_BUCKET", "S3_REGION", "S3_USE_SSL", "LOG_PRESIGN_TTL",
	} {
		t.Setenv(key, "")
	}
}

func TestS3ConfigDefaultsAndValidation(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example/db")
	clearS3Env(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.S3.Enabled() {
		t.Errorf("S3.Enabled() = true with empty endpoint, want false")
	}
	if cfg.LogPresignTTL != 5*time.Minute {
		t.Errorf("LogPresignTTL = %s, want 5m", cfg.LogPresignTTL)
	}

	t.Setenv("S3_ENDPOINT", "http://localhost:9000")
	t.Setenv("S3_ACCESS_KEY", "access")
	t.Setenv("S3_SECRET_KEY", "secret")
	t.Setenv("S3_USE_SSL", "true")
	t.Setenv("LOG_PRESIGN_TTL", "2m")
	cfg, err = config.Load()
	if err != nil {
		t.Fatalf("Load() enabled S3 error = %v", err)
	}
	if !cfg.S3.Enabled() || cfg.S3.Endpoint != "http://localhost:9000" ||
		cfg.S3.AccessKey != "access" || cfg.S3.SecretKey != "secret" ||
		cfg.S3.Bucket != "sandbox-logs" || cfg.S3.Region != "us-east-1" ||
		!cfg.S3.UseSSL {
		t.Errorf("S3 config = %+v", cfg.S3)
	}
	if cfg.LogPresignTTL != 2*time.Minute {
		t.Errorf("LogPresignTTL = %s, want 2m", cfg.LogPresignTTL)
	}

	workerCfg, err := config.LoadWorker()
	if err != nil {
		t.Fatalf("LoadWorker() enabled S3 error = %v", err)
	}
	if workerCfg.S3 != cfg.S3 {
		t.Errorf("LoadWorker S3 = %+v, want %+v", workerCfg.S3, cfg.S3)
	}

	t.Setenv("S3_ACCESS_KEY", "")
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "S3_ACCESS_KEY") {
		t.Fatalf("Load() missing access key error = %v, want S3_ACCESS_KEY", err)
	}
	t.Setenv("S3_ACCESS_KEY", "access")
	t.Setenv("S3_USE_SSL", "not-a-bool")
	if _, err := config.LoadWorker(); err == nil || !strings.Contains(err.Error(), "S3_USE_SSL") {
		t.Fatalf("LoadWorker() invalid S3_USE_SSL error = %v, want S3_USE_SSL", err)
	}
	t.Setenv("S3_USE_SSL", "false")
	t.Setenv("LOG_PRESIGN_TTL", "0s")
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "LOG_PRESIGN_TTL") {
		t.Fatalf("Load() zero LOG_PRESIGN_TTL error = %v, want LOG_PRESIGN_TTL", err)
	}
}

func TestDatabaseURLRequiresValue(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if _, err := config.DatabaseURL(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("DatabaseURL() error = %v, want required error", err)
	}
	t.Setenv("DATABASE_URL", "postgres://example/db")
	got, err := config.DatabaseURL()
	if err != nil || got != "postgres://example/db" {
		t.Fatalf("DatabaseURL() = (%q, %v), want (%q, nil)", got, err, "postgres://example/db")
	}
}

func TestLoadIgnoresWorkerOnlyEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example/db")
	clearS3Env(t)
	t.Setenv("LISTEN_ADDR", "127.0.0.1:18080")
	t.Setenv("METRICS_ADDR", "127.0.0.1:19090")
	t.Setenv("ALLOWED_IMAGE_PREFIXES", "alpine, ghcr.io/example")
	t.Setenv("WORKER_CONCURRENCY", "0")
	t.Setenv("LEASE_TTL", "not-a-duration")
	t.Setenv("WORKER_METRICS_ADDR", "invalid")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil for unrelated worker env", err)
	}
	if cfg.DatabaseURL != "postgres://example/db" {
		t.Errorf("DatabaseURL = %q", cfg.DatabaseURL)
	}
	if cfg.ListenAddr != "127.0.0.1:18080" || cfg.MetricsAddr != "127.0.0.1:19090" {
		t.Errorf("addresses = (%q, %q)", cfg.ListenAddr, cfg.MetricsAddr)
	}
	if len(cfg.AllowedImagePrefixes) != 2 ||
		cfg.AllowedImagePrefixes[0] != "alpine" ||
		cfg.AllowedImagePrefixes[1] != "ghcr.io/example" {
		t.Errorf("AllowedImagePrefixes = %v", cfg.AllowedImagePrefixes)
	}
}

func clearWorkerEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"LEASE_TTL", "HEARTBEAT_INTERVAL", "RECLAIM_INTERVAL", "SWEEP_INTERVAL",
		"LOG_UPLOAD_TIMEOUT", "WORKER_POLL_INTERVAL", "WORKER_CONCURRENCY", "WORKER_METRICS_ADDR",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadWorkerDefaultsAndValidation(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example/db")
	clearS3Env(t)
	clearWorkerEnv(t)

	cfg, err := config.LoadWorker()
	if err != nil {
		t.Fatalf("LoadWorker() defaults error = %v", err)
	}
	if cfg.LeaseTTL != 60*time.Second || cfg.HeartbeatInterval != 15*time.Second ||
		cfg.ReclaimInterval != 20*time.Second || cfg.SweepInterval != 60*time.Second ||
		cfg.LogUploadTimeout != 10*time.Second || cfg.WorkerPollInterval != time.Second ||
		cfg.WorkerConcurrency != 1 || cfg.WorkerMetricsAddr != "127.0.0.1:9091" {
		t.Errorf("LoadWorker() defaults = %+v", cfg)
	}

	t.Setenv("WORKER_CONCURRENCY", "0")
	if _, err := config.LoadWorker(); err == nil || !strings.Contains(err.Error(), "WORKER_CONCURRENCY") {
		t.Fatalf("LoadWorker() with concurrency 0 error = %v, want validation error", err)
	}
	t.Setenv("WORKER_CONCURRENCY", "2")
	t.Setenv("LEASE_TTL", "not-a-duration")
	if _, err := config.LoadWorker(); err == nil || !strings.Contains(err.Error(), "LEASE_TTL") {
		t.Fatalf("LoadWorker() with bad duration error = %v, want validation error", err)
	}
}

func TestLoadWorkerDurationValidation(t *testing.T) {
	intervalVars := []string{
		"LEASE_TTL", "HEARTBEAT_INTERVAL", "RECLAIM_INTERVAL", "SWEEP_INTERVAL",
		"LOG_UPLOAD_TIMEOUT", "WORKER_POLL_INTERVAL",
	}

	type testCase struct {
		name    string
		env     map[string]string
		wantErr string // substring required in the error; empty means success
		check   func(t *testing.T, cfg config.WorkerConfig)
	}

	var cases []testCase
	for _, key := range intervalVars {
		for _, val := range []string{"0s", "-1s"} {
			cases = append(cases, testCase{
				name:    key + "=" + val,
				env:     map[string]string{key: val},
				wantErr: key,
			})
		}
		cases = append(cases, testCase{
			name:    key + " malformed",
			env:     map[string]string{key: "not-a-duration"},
			wantErr: key,
		})
	}
	cases = append(cases,
		testCase{
			name:    "heartbeat equals lease TTL",
			env:     map[string]string{"LEASE_TTL": "30s", "HEARTBEAT_INTERVAL": "30s"},
			wantErr: "HEARTBEAT_INTERVAL",
		},
		testCase{
			name:    "heartbeat greater than lease TTL",
			env:     map[string]string{"LEASE_TTL": "30s", "HEARTBEAT_INTERVAL": "31s"},
			wantErr: "HEARTBEAT_INTERVAL",
		},
		testCase{
			name: "heartbeat less than lease TTL",
			env:  map[string]string{"LEASE_TTL": "30s", "HEARTBEAT_INTERVAL": "10s"},
			check: func(t *testing.T, cfg config.WorkerConfig) {
				if cfg.LeaseTTL != 30*time.Second || cfg.HeartbeatInterval != 10*time.Second {
					t.Errorf("LeaseTTL = %s, HeartbeatInterval = %s, want 30s and 10s",
						cfg.LeaseTTL, cfg.HeartbeatInterval)
				}
			},
		},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example/db")
			clearS3Env(t)
			clearWorkerEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			cfg, err := config.LoadWorker()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("LoadWorker() error = %v, want error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadWorker() error = %v", err)
			}
			if tc.check != nil {
				tc.check(t, cfg)
			}
		})
	}
}
