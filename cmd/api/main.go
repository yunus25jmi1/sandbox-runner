// Command api serves the HTTP job API and the private metrics listener.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"sandbox-runner/internal/api"
	"sandbox-runner/internal/config"
	"sandbox-runner/internal/objstore"
	"sandbox-runner/internal/store"
)

const shutdownTimeout = 10 * time.Second

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("api failed", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	st, err := store.Open(openCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	var opts []api.Option
	if cfg.S3.Enabled() {
		client, err := objstore.New(objstore.Config{
			Endpoint:  cfg.S3.Endpoint,
			AccessKey: cfg.S3.AccessKey,
			SecretKey: cfg.S3.SecretKey,
			Bucket:    cfg.S3.Bucket,
			Region:    cfg.S3.Region,
			UseSSL:    cfg.S3.UseSSL,
		})
		if err != nil {
			return fmt.Errorf("create object store client: %w", err)
		}
		opts = append(opts, api.WithLogPresigner(client, cfg.LogPresignTTL))
	}
	server := api.New(st, logger, cfg.AllowedImagePrefixes, opts...)

	// The public router never exposes /metrics. The metrics handler is bound to
	// its own listener so the API port can stay behind the public load balancer.
	apiSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           server.MetricsHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	apiErr := make(chan error, 1)
	metricsErr := make(chan error, 1)
	go func() { apiErr <- apiSrv.ListenAndServe() }()
	go func() { metricsErr <- metricsSrv.ListenAndServe() }()

	logger.Info("api listening", "addr", cfg.ListenAddr)
	logger.Info("metrics listening", "addr", cfg.MetricsAddr)

	var runErr error
	select {
	case err := <-apiErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = fmt.Errorf("serve http: %w", err)
		}
	case err := <-metricsErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = fmt.Errorf("serve metrics: %w", err)
		}
	case <-ctx.Done():
	}

	// Shut both listeners down even when only one failed, so a bind error never
	// leaves a half-running process behind.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := apiSrv.Shutdown(shutdownCtx); err != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown http server: %w", err)
	}
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown metrics server: %w", err)
	}
	return runErr
}
