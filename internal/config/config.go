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
	defaultMetricsAddr       = "127.0.0.1:9090"
	defaultWorkerMetrics     = "127.0.0.1:9091"
	defaultLeaseTTL          = 60 * time.Second
	defaultHeartbeat         = 15 * time.Second
	defaultReclaimInterval   = 20 * time.Second
	defaultSweepInterval     = 60 * time.Second
	defaultLogUploadTimeout  = 10 * time.Second
	defaultWorkerPoll        = 1 * time.Second
	defaultWorkerConcurrency = 1
	defaultS3Bucket          = "sandbox-logs"
	defaultS3Region          = "us-east-1"
	defaultLogPresignTTL     = 5 * time.Minute
)

// S3Config is the object-store configuration shared by the API and worker. An
// empty Endpoint disables log storage; the other fields are then ignored.
type S3Config struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	Bucket    string
	Region    string
	UseSSL    bool
}

// Enabled reports whether object storage is configured.
func (c S3Config) Enabled() bool {
	return c.Endpoint != ""
}

// Config is the API configuration. DatabaseURL is required and must never be
// logged.
type Config struct {
	DatabaseURL          string
	ListenAddr           string
	MetricsAddr          string
	AllowedImagePrefixes []string
	S3                   S3Config
	LogPresignTTL        time.Duration
}

// WorkerConfig is the worker configuration. DatabaseURL is required and must
// never be logged. Worker-only variables are parsed only by LoadWorker so an
// unrelated typo cannot stop the API or migration binaries.
type WorkerConfig struct {
	DatabaseURL string

	LeaseTTL           time.Duration
	HeartbeatInterval  time.Duration
	ReclaimInterval    time.Duration
	SweepInterval      time.Duration
	LogUploadTimeout   time.Duration
	WorkerPollInterval time.Duration
	WorkerConcurrency  int
	WorkerMetricsAddr  string
	S3                 S3Config
}

// DatabaseURL returns the required database connection string.
func DatabaseURL() (string, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return "", errors.New("DATABASE_URL is required")
	}
	return dsn, nil
}

// Load reads API configuration from the environment, applies explicit
// defaults, and rejects a missing DatabaseURL.
func Load() (Config, error) {
	dsn, err := DatabaseURL()
	if err != nil {
		return Config{}, err
	}
	s3cfg, err := loadS3()
	if err != nil {
		return Config{}, err
	}
	presignTTL, err := getduration("LOG_PRESIGN_TTL", defaultLogPresignTTL)
	if err != nil {
		return Config{}, err
	}
	if presignTTL <= 0 {
		return Config{}, fmt.Errorf("LOG_PRESIGN_TTL must be positive, got %s", presignTTL)
	}
	return Config{
		DatabaseURL:          dsn,
		ListenAddr:           getenv("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:          getenv("METRICS_ADDR", defaultMetricsAddr),
		AllowedImagePrefixes: splitList(os.Getenv("ALLOWED_IMAGE_PREFIXES")),
		S3:                   s3cfg,
		LogPresignTTL:        presignTTL,
	}, nil
}

// LoadWorker reads worker configuration from the environment, applies explicit
// defaults, and rejects a missing DatabaseURL, an unparseable duration/count,
// or a non-positive interval. HeartbeatInterval must be shorter than LeaseTTL.
func LoadWorker() (WorkerConfig, error) {
	dsn, err := DatabaseURL()
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg := WorkerConfig{
		DatabaseURL:       dsn,
		WorkerMetricsAddr: getenv("WORKER_METRICS_ADDR", defaultWorkerMetrics),
	}
	s3cfg, err := loadS3()
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg.S3 = s3cfg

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
			return WorkerConfig{}, err
		}
		if parsed <= 0 {
			return WorkerConfig{}, fmt.Errorf("%s must be positive, got %s", d.name, parsed)
		}
		*d.target = parsed
	}
	if cfg.HeartbeatInterval >= cfg.LeaseTTL {
		return WorkerConfig{}, fmt.Errorf(
			"HEARTBEAT_INTERVAL (%s) must be less than LEASE_TTL (%s)",
			cfg.HeartbeatInterval, cfg.LeaseTTL,
		)
	}

	concurrency, err := getint("WORKER_CONCURRENCY", defaultWorkerConcurrency)
	if err != nil {
		return WorkerConfig{}, err
	}
	if concurrency < 1 {
		return WorkerConfig{}, fmt.Errorf("WORKER_CONCURRENCY must be at least 1, got %d", concurrency)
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

// loadS3 reads S3 configuration. An empty S3_ENDPOINT disables object storage.
// When enabled, credentials are required; the bucket and region have local
// defaults and TLS follows S3_USE_SSL for bare host:port endpoints.
func loadS3() (S3Config, error) {
	endpoint := strings.TrimSpace(os.Getenv("S3_ENDPOINT"))
	useSSL, err := getbool("S3_USE_SSL", false)
	if err != nil {
		return S3Config{}, err
	}
	if endpoint == "" {
		return S3Config{}, nil
	}
	cfg := S3Config{
		Endpoint:  endpoint,
		AccessKey: os.Getenv("S3_ACCESS_KEY"),
		SecretKey: os.Getenv("S3_SECRET_KEY"),
		Bucket:    getenv("S3_BUCKET", defaultS3Bucket),
		Region:    getenv("S3_REGION", defaultS3Region),
		UseSSL:    useSSL,
	}
	if cfg.AccessKey == "" {
		return S3Config{}, errors.New("S3_ACCESS_KEY is required when S3_ENDPOINT is set")
	}
	if cfg.SecretKey == "" {
		return S3Config{}, errors.New("S3_SECRET_KEY is required when S3_ENDPOINT is set")
	}
	return cfg, nil
}

func getbool(key string, fallback bool) (bool, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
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
