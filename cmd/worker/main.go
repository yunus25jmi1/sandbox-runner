// Command worker consumes the job queue and runs each claim in the sandbox.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"sandbox-runner/internal/config"
	"sandbox-runner/internal/objstore"
	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
	"sandbox-runner/internal/worker"
)

const shutdownTimeout = 10 * time.Second

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if len(os.Args) > 1 {
		if len(os.Args) == 2 && os.Args[1] == "reap" {
			if err := reap(logger); err != nil {
				logger.Error("reaper failed", "error", err)
				os.Exit(1)
			}
			return
		}
		logger.Error("usage: worker [reap]")
		os.Exit(2)
	}
	if err := run(logger); err != nil {
		logger.Error("worker failed", "error", err)
		os.Exit(1)
	}
}

// reap is the one-shot host deadline reaper. The sandbox-reaper.timer runs it
// independently of the worker process, so a container whose worker was killed
// is still removed once its sandbox.deadline label has passed.
func reap(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cli, err := sandbox.NewClient()
	if err != nil {
		return fmt.Errorf("create sandbox client: %w", err)
	}
	removed, err := sandbox.ReapExpired(ctx, cli, time.Now())
	if err != nil {
		return fmt.Errorf("reap expired containers: %w", err)
	}
	logger.Info("reaper finished", "removed", removed)
	return nil
}

func run(logger *slog.Logger) error {
	cfg, err := config.LoadWorker()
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

	cli, err := sandbox.NewClient()
	if err != nil {
		return fmt.Errorf("create sandbox client: %w", err)
	}
	runtimeCtx, cancelRuntime := context.WithTimeout(ctx, 15*time.Second)
	err = sandbox.RequireRuntime(runtimeCtx, cli, sandboxRuntime)
	cancelRuntime()
	if err != nil {
		return fmt.Errorf("sandbox runtime: %w", err)
	}
	runner := sandbox.NewRunner(cli, sandboxRuntime)

	workerID := os.Getenv("WORKER_ID")
	if workerID == "" {
		hostname, err := os.Hostname()
		if err != nil {
			return fmt.Errorf("resolve hostname: %w", err)
		}
		workerID = hostname + ":" + strconv.Itoa(os.Getpid())
	}

	var sink worker.LogSink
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
		sink = client
	}

	w, err := worker.New(st, runner, worker.Config{
		WorkerID:          workerID,
		Concurrency:       cfg.WorkerConcurrency,
		LeaseTTL:          cfg.LeaseTTL,
		HeartbeatInterval: cfg.HeartbeatInterval,
		ReclaimInterval:   cfg.ReclaimInterval,
		SweepInterval:     cfg.SweepInterval,
		PollInterval:      cfg.WorkerPollInterval,
		LogUploadTimeout:  cfg.LogUploadTimeout,
		LogSink:           sink,
	}, logger)
	if err != nil {
		return fmt.Errorf("create worker: %w", err)
	}

	// The worker metrics listener is private; nothing else is exposed.
	metricsSrv := &http.Server{
		Addr:              cfg.WorkerMetricsAddr,
		Handler:           w.MetricsHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	metricsErr := make(chan error, 1)
	go func() { metricsErr <- metricsSrv.ListenAndServe() }()
	logger.Info("worker metrics listening", "addr", cfg.WorkerMetricsAddr)

	workerErr := make(chan error, 1)
	go func() { workerErr <- w.Run(ctx) }()
	logger.Info("worker started", "worker_id", workerID, "concurrency", cfg.WorkerConcurrency)

	var runErr error
	select {
	case err := <-workerErr:
		if err != nil {
			runErr = fmt.Errorf("worker loop: %w", err)
		}
	case err := <-metricsErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = fmt.Errorf("serve worker metrics: %w", err)
		}
	case <-ctx.Done():
		// Shutdown requested: Run stops claiming, drains in-flight jobs, and
		// returns, so wait for it before tearing down the metrics server.
		if err := <-workerErr; err != nil {
			runErr = fmt.Errorf("worker loop: %w", err)
		}
	}

	// Shut the metrics listener down with a fresh context so a cancelled parent
	// does not abort the cleanup.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown worker metrics: %w", err)
	}
	return runErr
}
