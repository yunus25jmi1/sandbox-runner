package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

const (
	benchQueueSize = 10000
	benchBatchSize = 100
	benchLeaseTTL  = 60 * time.Second
)

// BenchmarkClaimJobs measures a full drain of a 10,000-job queue against the
// real Postgres scratch database. Seeding happens with the timer stopped; the
// timer covers only ClaimJobs batches. Each iteration seeds a fresh tenant and
// asserts that exactly the seeded jobs were claimed once each, so a partial
// drain fails the benchmark instead of reporting a fast number.
func BenchmarkClaimJobs(b *testing.B) {
	for _, workers := range []int{1, 8} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			st := testutil.NewDB(b)
			ctx := b.Context()

			var (
				totalDur     time.Duration
				totalBatches int
			)
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				seeded := testutil.SeedJobs(b, benchQueueSize)
				b.StartTimer()

				start := time.Now()
				claimed, batches, err := drainQueue(ctx, st, workers)
				elapsed := time.Since(start)

				b.StopTimer()
				if err != nil {
					b.Fatalf("drain queue: %v", err)
				}
				verifyDrained(b, seeded, claimed)
				totalDur += elapsed
				totalBatches += batches
			}

			avgDur := float64(totalDur) / float64(b.N)
			avgBatches := float64(totalBatches) / float64(b.N)
			b.ReportMetric(float64(benchQueueSize)/(avgDur/float64(time.Second)), "jobs/s")
			b.ReportMetric(avgDur/avgBatches/float64(time.Millisecond), "ms/batch")
			if workers > 1 {
				// Wall-clock latency a single worker sees per batch while the
				// other workers claim concurrently: duration / (batches/workers).
				perWorkerLatency := avgDur / (avgBatches / float64(workers))
				b.ReportMetric(perWorkerLatency/float64(time.Millisecond), "ms/worker-batch")
			}
		})
	}
}

// drainQueue runs workers goroutines with distinct worker IDs, each claiming
// batches of benchBatchSize until the global queued set is empty. It returns
// the claimed job IDs and the total number of ClaimJobs calls.
func drainQueue(ctx context.Context, st *store.Store, workers int) ([]string, int, error) {
	idsByWorker := make([][]string, workers)
	batchesByWorker := make([]int, workers)
	errCh := make(chan error, workers)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			workerID := fmt.Sprintf("bench-worker-%d", w)
			for {
				batch, err := st.ClaimJobs(ctx, workerID, benchBatchSize, benchLeaseTTL)
				if err != nil {
					errCh <- err
					return
				}
				if len(batch) == 0 {
					return
				}
				batchesByWorker[w]++
				for _, job := range batch {
					idsByWorker[w] = append(idsByWorker[w], job.ID)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		return nil, 0, err
	}

	claimed := make([]string, 0, benchQueueSize)
	batches := 0
	for w := 0; w < workers; w++ {
		claimed = append(claimed, idsByWorker[w]...)
		batches += batchesByWorker[w]
	}
	return claimed, batches, nil
}

func verifyDrained(b *testing.B, seeded, claimed []string) {
	b.Helper()
	if len(claimed) != len(seeded) {
		b.Fatalf("claimed %d jobs, want %d", len(claimed), len(seeded))
	}
	seededSet := make(map[string]struct{}, len(seeded))
	for _, id := range seeded {
		seededSet[id] = struct{}{}
	}
	seen := make(map[string]struct{}, len(claimed))
	for _, id := range claimed {
		if _, ok := seededSet[id]; !ok {
			b.Fatalf("claimed unseeded job %s", id)
		}
		if _, dup := seen[id]; dup {
			b.Fatalf("claimed job %s more than once", id)
		}
		seen[id] = struct{}{}
	}
}
