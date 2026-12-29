package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
)

// sweepOnce removes sandbox containers that no longer belong to a live attempt.
// It runs at startup and on every tick, closing the crash window between a job
// completing and its container being removed. A keep error aborts the sweep;
// the next tick retries.
func (w *Worker) sweepOnce(ctx context.Context) error {
	err := w.runner.Sweep(ctx, func(ref sandbox.ContainerRef) (bool, error) {
		jobCtx, cancelJob := w.storeContext(ctx)
		job, err := w.store.GetJobByID(jobCtx, ref.JobID)
		cancelJob()
		if errors.Is(err, store.ErrNotFound) {
			// The job row is gone: the container is an orphan.
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if job.Status != "leased" && job.Status != "running" {
			// Only a live attempt owns a container: terminal jobs and queued
			// jobs (no active attempt) must have theirs removed.
			return false, nil
		}
		// Keep only the current live attempt of a leased or running job.
		return job.Attempts == ref.Attempt, nil
	})
	if err != nil {
		return fmt.Errorf("sweep sandbox containers: %w", err)
	}
	return nil
}

// sweepLoop runs sweepOnce on the configured interval until ctx is cancelled.
// A non-positive interval disables the loop; startup sweep still runs.
func (w *Worker) sweepLoop(ctx context.Context) {
	if w.cfg.SweepInterval <= 0 {
		return
	}
	ticker := time.NewTicker(w.cfg.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.sweepOnce(ctx); err != nil && ctx.Err() == nil {
				w.log.Warn("sweep failed", "error", err)
			}
		}
	}
}
