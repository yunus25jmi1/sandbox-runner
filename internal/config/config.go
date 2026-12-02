// Package config loads process configuration from the environment.
package config

import (
	"errors"
	"os"
	"strings"
)

const (
	defaultListenAddr  = ":8080"
	defaultMetricsAddr = ":9090"
)

// Config is the process configuration shared by the API, worker, and migrate
// binaries. DatabaseURL is required and must never be logged.
type Config struct {
	DatabaseURL          string
	ListenAddr           string
	MetricsAddr          string
	AllowedImagePrefixes []string
}

// Load reads configuration from the environment, applies explicit defaults, and
// rejects a missing DatabaseURL.
func Load() (Config, error) {
	cfg := Config{
		DatabaseURL:          os.Getenv("DATABASE_URL"),
		ListenAddr:           getenv("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:          getenv("METRICS_ADDR", defaultMetricsAddr),
		AllowedImagePrefixes: splitList(os.Getenv("ALLOWED_IMAGE_PREFIXES")),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	return cfg, nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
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
