// Package config loads process configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultListenAddr        = ":8080"
	defaultMetricsAddr       = ":9090"
	defaultWorkerMetrics     = ":9091"
	defaultLeaseTTL          = 60 * time.Second
	defaultHeartbeat         = 15 * time.Second
	defaultReclaimInterval   = 20 * time.Second
	defaultSweepInterval     = 60 * time.Second
	defaultLogUploadTimeout  = 10 * time.Second
	defaultWorkerPoll        = 1 * time.Second
	defaultWorkerConcurrency = 1
)

// Config is the process configuration shared by the API, worker, and migrate
// binaries. DatabaseURL is required and must never be logged.
type Config struct {
	DatabaseURL          string
	ListenAddr           string
	MetricsAddr          string
	AllowedImagePrefixes []string

	LeaseTTL           time.Duration
	HeartbeatInterval  time.Duration
	ReclaimInterval    time.Duration
	SweepInterval      time.Duration
	LogUploadTimeout   time.Duration
	WorkerPollInterval time.Duration
	WorkerConcurrency  int
	WorkerMetricsAddr  string
}

// Load reads configuration from the environment, applies explicit defaults, and
// rejects a missing DatabaseURL or an unparseable duration/count.
func Load() (Config, error) {
	cfg := Config{
		DatabaseURL:          os.Getenv("DATABASE_URL"),
		ListenAddr:           getenv("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:          getenv("METRICS_ADDR", defaultMetricsAddr),
		AllowedImagePrefixes: splitList(os.Getenv("ALLOWED_IMAGE_PREFIXES")),
		WorkerMetricsAddr:    getenv("WORKER_METRICS_ADDR", defaultWorkerMetrics),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	durations := []struct {
		name   string
		target *time.Duration
		value  time.Duration
	}{
		{"LEASE_TTL", &cfg.LeaseTTL, defaultLeaseTTL},
		{"HEARTBEAT_INTERVAL", &cfg.HeartbeatInterval, defaultHeartbeat},
		{"RECLAIM_INTERVAL", &cfg.ReclaimInterval, defaultReclaimInterval},
		{"SWEEP_INTERVAL", &cfg.SweepInterval, defaultSweepInterval},
		{"LOG_UPLOAD_TIMEOUT", &cfg.LogUploadTimeout, defaultLogUploadTimeout},
		{"WORKER_POLL_INTERVAL", &cfg.WorkerPollInterval, defaultWorkerPoll},
	}
	for _, d := range durations {
		parsed, err := getduration(d.name, d.value)
		if err != nil {
			return Config{}, err
		}
		*d.target = parsed
	}

	concurrency, err := getint("WORKER_CONCURRENCY", defaultWorkerConcurrency)
	if err != nil {
		return Config{}, err
	}
	if concurrency < 1 {
		return Config{}, fmt.Errorf("WORKER_CONCURRENCY must be at least 1, got %d", concurrency)
	}
	cfg.WorkerConcurrency = concurrency

	return cfg, nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getduration(key string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
}

func getint(key string, fallback int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
}

func splitList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
