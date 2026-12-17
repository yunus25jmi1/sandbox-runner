package config_test

import (
	"strings"
	"testing"
	"time"

	"sandbox-runner/internal/config"
)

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

func TestLoadWorkerDefaultsAndValidation(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example/db")
	for _, key := range []string{
		"LEASE_TTL", "HEARTBEAT_INTERVAL", "RECLAIM_INTERVAL", "SWEEP_INTERVAL",
		"LOG_UPLOAD_TIMEOUT", "WORKER_POLL_INTERVAL", "WORKER_CONCURRENCY", "WORKER_METRICS_ADDR",
	} {
		t.Setenv(key, "")
	}

	cfg, err := config.LoadWorker()
	if err != nil {
		t.Fatalf("LoadWorker() defaults error = %v", err)
	}
	if cfg.LeaseTTL != 60*time.Second || cfg.HeartbeatInterval != 15*time.Second ||
		cfg.ReclaimInterval != 20*time.Second || cfg.SweepInterval != 60*time.Second ||
		cfg.LogUploadTimeout != 10*time.Second || cfg.WorkerPollInterval != time.Second ||
		cfg.WorkerConcurrency != 1 || cfg.WorkerMetricsAddr != ":9091" {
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
