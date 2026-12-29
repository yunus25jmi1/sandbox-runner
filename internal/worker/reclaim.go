package worker

import (
	"context"
	"time"

	"sandbox-runner/internal/sandbox"
)

// reclaimLoop periodically returns expired leases to the queue. The store owns
// the transition: a lease past its TTL is either requeued for another attempt or
// marked exhausted once the attempt budget is spent. Only an exhausted job needs
// its containers swept here; a requeued job's next claimant sweeps its own
// attempt through the claim path.
func (w *Worker) reclaimLoop(ctx context.Context) {
	if w.cfg.ReclaimInterval <= 0 {
		return
	}
	ticker := time.NewTicker(w.cfg.ReclaimInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reclaimCtx, cancelReclaim := w.storeContext(ctx)
			results, err := w.store.ReclaimExpired(reclaimCtx)
			cancelReclaim()
			if err != nil {
				if ctx.Err() == nil {
					w.log.Warn("reclaim expired leases failed", "error", err)
				}
				continue
			}
			for _, result := range results {
				w.metrics.reclaimed.WithLabelValues(result.Outcome).Inc()
				if result.Outcome == "requeued" {
					w.log.Info("expired lease requeued",
						"job_id", result.JobID, "outcome", result.Outcome)
					continue
				}
				w.log.Warn("expired lease not requeued",
					"job_id", result.JobID, "outcome", result.Outcome)
				if result.Outcome != "exhausted" {
					continue
				}
				// Remove every stale container of the exhausted job and leave
				// every other job's containers untouched.
				if err := w.runner.Sweep(ctx, func(ref sandbox.ContainerRef) (bool, error) {
					return ref.JobID != result.JobID, nil
				}); err != nil {
					w.log.Warn("reclaim sweep failed",
						"job_id", result.JobID, "error", err)
				}
			}
		}
	}
}
