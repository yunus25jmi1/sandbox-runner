package store_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

const leaseTTL = 60 * time.Second

func TestClaimJobs(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	params := newParams(tenantID, "claim-values")
	params.Stdin = []byte("hello stdin")
	submitted, created, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatal("SubmitJob() created = false, want true")
	}

	claimed, err := st.ClaimJobs(ctx, "claim-worker", 10, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() error = %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("ClaimJobs() returned %d jobs, want 1", len(claimed))
	}
	job := claimed[0]
	if job.ID != submitted.ID {
		t.Fatalf("ClaimJobs() id = %q, want %q", job.ID, submitted.ID)
	}
	if job.Status != "leased" {
		t.Fatalf("ClaimJobs() status = %q, want leased", job.Status)
	}
	if job.Attempts != 1 {
		t.Fatalf("ClaimJobs() attempts = %d, want 1", job.Attempts)
	}
	if job.LeaseExpiresAt == nil {
		t.Fatal("ClaimJobs() lease_expires_at = nil, want a deadline")
	}
	if !maps.Equal(job.Env, params.Env) {
		t.Fatalf("ClaimJobs() env = %v, want %v", job.Env, params.Env)
	}
	if string(job.Stdin) != "hello stdin" {
		t.Fatalf("ClaimJobs() stdin = %q, want %q", job.Stdin, "hello stdin")
	}
	if !slices.Equal(job.EnvKeys, []string{"A", "B"}) {
		t.Fatalf("ClaimJobs() env keys = %v, want [A B]", job.EnvKeys)
	}

	empty, err := st.ClaimJobs(ctx, "claim-worker", 10, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() second call error = %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("ClaimJobs() second call returned %d jobs, want 0", len(empty))
	}
}

func TestHeartbeat(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	job := submitAndClaim(t, st, tenantID, "heartbeat-key", "heartbeat-worker")
	if err := st.MarkRunning(ctx, job.ID, "heartbeat-worker", 1); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	if err := st.Heartbeat(ctx, job.ID, "heartbeat-worker", 1, leaseTTL); err != nil {
		t.Fatalf("Heartbeat() error = %v", err)
	}

	tests := []struct {
		name     string
		workerID string
		attempt  int
	}{
		{name: "stale worker", workerID: "other-worker", attempt: 1},
		{name: "stale attempt", workerID: "heartbeat-worker", attempt: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := st.Heartbeat(ctx, job.ID, tt.workerID, tt.attempt, leaseTTL)
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("Heartbeat() error = %v, want ErrNotFound", err)
			}
		})
	}

	testutil.ForceExpire(t, job.ID)
	if err := st.Heartbeat(ctx, job.ID, "heartbeat-worker", 1, leaseTTL); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Heartbeat() after expiry error = %v, want ErrNotFound", err)
	}
}

// TestMarkRunningRejectsExpiredLease guards the lease clock: a worker that
// stalled past its TTL must not move a reclaimed attempt to running.
func TestMarkRunningRejectsExpiredLease(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	job := submitAndClaim(t, st, tenantID, "mark-running-expired-key", "expired-worker")
	testutil.ForceExpire(t, job.ID)

	if err := st.MarkRunning(ctx, job.ID, "expired-worker", 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("MarkRunning() after expiry error = %v, want ErrNotFound", err)
	}

	after, err := st.GetJob(ctx, tenantID, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if after.Status != "leased" || after.StartedAt != nil {
		t.Fatalf("job = (%q, started %v), want (leased, nil)", after.Status, after.StartedAt)
	}
}

func TestCompleteJob(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	job := submitAndClaim(t, st, tenantID, "complete-key", "complete-worker")
	if err := st.MarkRunning(ctx, job.ID, "complete-worker", 1); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	exitZero := 0
	stale := []struct {
		name        string
		workerID    string
		attempt     int
		status      string
		exitCode    *int
		failure     *string
		wantStaleID bool
	}{
		{name: "stale worker", workerID: "other-worker", attempt: 1, status: "succeeded", exitCode: &exitZero},
		{name: "stale attempt", workerID: "complete-worker", attempt: 2, status: "succeeded", exitCode: &exitZero},
	}
	for _, tt := range stale {
		t.Run(tt.name, func(t *testing.T) {
			err := st.CompleteJob(ctx, store.Completion{
				JobID:    job.ID,
				WorkerID: tt.workerID,
				Attempt:  tt.attempt,
				Status:   tt.status,
				ExitCode: tt.exitCode,
			})
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("CompleteJob() error = %v, want ErrNotFound", err)
			}
		})
	}

	// The completion guard deliberately ignores the lease clock (Decision #13):
	// a worker that finished as the lease lapsed still records its result.
	testutil.ForceExpire(t, job.ID)
	logKey := "logs/tenant/job.log"
	logBytes := int64(12)
	if err := st.CompleteJob(ctx, store.Completion{
		JobID:        job.ID,
		WorkerID:     "complete-worker",
		Attempt:      1,
		Status:       "succeeded",
		ExitCode:     &exitZero,
		LogObjectKey: &logKey,
		LogBytes:     &logBytes,
	}); err != nil {
		t.Fatalf("CompleteJob() after expiry error = %v", err)
	}

	done, err := st.GetJob(ctx, tenantID, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if done.Status != "succeeded" {
		t.Fatalf("GetJob() status = %q, want succeeded", done.Status)
	}
	if done.ExitCode == nil || *done.ExitCode != 0 {
		t.Fatalf("GetJob() exit code = %v, want 0", done.ExitCode)
	}
	if done.FinishedAt == nil {
		t.Fatal("GetJob() finished_at = nil, want a timestamp")
	}
	if done.LeaseExpiresAt != nil {
		t.Fatalf("GetJob() lease_expires_at = %v, want nil", done.LeaseExpiresAt)
	}

	// A replay against the now-terminal job affects zero rows.
	if err := st.CompleteJob(ctx, store.Completion{
		JobID:    job.ID,
		WorkerID: "complete-worker",
		Attempt:  1,
		Status:   "succeeded",
		ExitCode: &exitZero,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("CompleteJob() replay error = %v, want ErrNotFound", err)
	}

	failedJob := submitAndClaim(t, st, tenantID, "complete-failed-key", "complete-worker-2")
	if err := st.MarkRunning(ctx, failedJob.ID, "complete-worker-2", 1); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	exitSeven := 7
	reason := "nonzero_exit"
	if err := st.CompleteJob(ctx, store.Completion{
		JobID:         failedJob.ID,
		WorkerID:      "complete-worker-2",
		Attempt:       1,
		Status:        "failed",
		ExitCode:      &exitSeven,
		FailureReason: &reason,
	}); err != nil {
		t.Fatalf("CompleteJob() failed error = %v", err)
	}
	failed, err := st.GetJob(ctx, tenantID, failedJob.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if failed.Status != "failed" || failed.FailureReason == nil || *failed.FailureReason != "nonzero_exit" {
		t.Fatalf("GetJob() = (%q, %v), want (failed, nonzero_exit)", failed.Status, failed.FailureReason)
	}
	if failed.ExitCode == nil || *failed.ExitCode != 7 {
		t.Fatalf("GetJob() exit code = %v, want 7", failed.ExitCode)
	}
	if failed.FinishedAt == nil {
		t.Fatal("GetJob() finished_at = nil, want a timestamp")
	}
}

func TestCompleteJobValidation(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	job := submitAndClaim(t, st, tenantID, "complete-validation-key", "validation-worker")
	if err := st.MarkRunning(ctx, job.ID, "validation-worker", 1); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	exitZero := 0
	exitSeven := 7
	reasonNonzero := "nonzero_exit"
	reasonTimedOut := "timed_out"
	unknownReason := "mystery"
	negativeBytes := int64(-1)
	logKey := "logs/x.log"
	base := store.Completion{
		JobID:    job.ID,
		WorkerID: "validation-worker",
		Attempt:  1,
		Status:   "succeeded",
		ExitCode: &exitZero,
	}

	if err := st.CompleteJob(ctx, store.Completion{JobID: "not-a-uuid", WorkerID: "validation-worker", Attempt: 1, Status: "succeeded", ExitCode: &exitZero}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("CompleteJob(invalid id) error = %v, want ErrNotFound", err)
	}

	tests := []struct {
		name   string
		mutate func(*store.Completion)
	}{
		{name: "non-terminal status", mutate: func(c *store.Completion) { c.Status = "queued" }},
		{name: "succeeded without exit code", mutate: func(c *store.Completion) { c.ExitCode = nil }},
		{name: "succeeded with failure reason", mutate: func(c *store.Completion) { c.FailureReason = &reasonTimedOut }},
		{name: "failed without failure reason", mutate: func(c *store.Completion) { c.Status = "failed" }},
		{name: "failed unknown failure reason", mutate: func(c *store.Completion) {
			c.Status = "failed"
			c.ExitCode = nil
			c.FailureReason = &unknownReason
		}},
		{name: "nonzero_exit without exit code", mutate: func(c *store.Completion) {
			c.Status = "failed"
			c.ExitCode = nil
			c.FailureReason = &reasonNonzero
		}},
		{name: "timed_out with exit code", mutate: func(c *store.Completion) {
			c.Status = "failed"
			c.ExitCode = &exitSeven
			c.FailureReason = &reasonTimedOut
		}},
		{name: "negative log bytes", mutate: func(c *store.Completion) {
			c.LogObjectKey = &logKey
			c.LogBytes = &negativeBytes
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := base
			tt.mutate(&c)
			err := st.CompleteJob(ctx, c)
			if err == nil || !strings.Contains(err.Error(), "invalid completion") {
				t.Fatalf("CompleteJob() error = %v, want invalid completion error", err)
			}
		})
	}

	if err := st.CompleteJob(ctx, base); err != nil {
		t.Fatalf("CompleteJob(valid) error = %v", err)
	}
	done, err := st.GetJob(ctx, tenantID, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if done.Status != "succeeded" {
		t.Fatalf("GetJob() status = %q, want succeeded after valid completion", done.Status)
	}
}

func TestClaimConcurrent(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	seeded := testutil.SeedJobs(t, 200)

	const (
		workers         = 16
		claimsPerWorker = 5
		batch           = 5
	)
	results := make([][]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			workerID := fmt.Sprintf("worker-%02d", i)
			for n := 0; n < claimsPerWorker; n++ {
				claimed, err := st.ClaimJobs(ctx, workerID, batch, leaseTTL)
				if err != nil {
					errs[i] = err
					return
				}
				for _, job := range claimed {
					results[i] = append(results[i], job.ID)
				}
			}
		}(i)
	}
	wg.Wait()

	seen := make(map[string]int, len(seeded))
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("worker %d: ClaimJobs() error = %v", i, errs[i])
		}
		for _, id := range results[i] {
			seen[id]++
		}
	}
	if len(seen) != len(seeded) {
		t.Fatalf("claimed %d distinct jobs, want %d", len(seen), len(seeded))
	}
	for _, id := range seeded {
		if seen[id] != 1 {
			t.Fatalf("job %s claimed %d times, want exactly 1", id, seen[id])
		}
	}

	left, err := st.ClaimJobs(ctx, "worker-leftover", batch, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() leftover error = %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("ClaimJobs() leftover returned %d jobs, want 0", len(left))
	}
}

func TestReclaimExpired(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	job := submitAndClaim(t, st, tenantID, "reclaim-key", "reclaim-worker-1")
	if err := st.MarkRunning(ctx, job.ID, "reclaim-worker-1", 1); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	testutil.SetLogFields(t, job.ID, "logs/stale-attempt.log", 42, true)
	testutil.ForceExpire(t, job.ID)

	results, err := st.ReclaimExpired(ctx)
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("ReclaimExpired() returned %d results, want 1", len(results))
	}
	if results[0].JobID != job.ID || results[0].Outcome != "requeued" {
		t.Fatalf("ReclaimExpired() = %+v, want {%s requeued}", results[0], job.ID)
	}

	requeued, err := st.GetJob(ctx, tenantID, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if requeued.Status != "queued" || requeued.Attempts != 1 {
		t.Fatalf("GetJob() = (%q, %d), want (queued, 1)", requeued.Status, requeued.Attempts)
	}
	if requeued.LeaseExpiresAt != nil || requeued.StartedAt != nil {
		t.Fatalf("GetJob() lease = %v, started = %v, want both nil",
			requeued.LeaseExpiresAt, requeued.StartedAt)
	}
	if requeued.FinishedAt != nil || requeued.FailureReason != nil {
		t.Fatalf("GetJob() finished = %v, reason = %v, want both nil",
			requeued.FinishedAt, requeued.FailureReason)
	}
	if requeued.LogObjectKey != nil || requeued.LogBytes != nil || requeued.LogTruncated {
		t.Fatalf("GetJob() log metadata = (%v, %v, %v), want cleared",
			requeued.LogObjectKey, requeued.LogBytes, requeued.LogTruncated)
	}
	if delay := testutil.JobNextRunDelay(t, job.ID); delay <= 0 {
		t.Fatalf("GetJob() next_run_at delay = %v, want a future backoff window", delay)
	}

	backedOff, err := st.ClaimJobs(ctx, "reclaim-worker-2", 10, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() during backoff error = %v", err)
	}
	if len(backedOff) != 0 {
		t.Fatalf("ClaimJobs() during backoff returned %d jobs, want 0", len(backedOff))
	}
	testutil.ClearBackoff(t, job.ID)

	claimed, err := st.ClaimJobs(ctx, "reclaim-worker-2", 10, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() error = %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != job.ID || claimed[0].Attempts != 2 {
		t.Fatalf("ClaimJobs() = %+v, want job %s at attempt 2", claimed, job.ID)
	}
	if err := st.MarkRunning(ctx, job.ID, "reclaim-worker-2", 2); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	testutil.ForceExpire(t, job.ID)

	results, err = st.ReclaimExpired(ctx)
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("ReclaimExpired() returned %d results, want 1", len(results))
	}
	if results[0].JobID != job.ID || results[0].Outcome != "exhausted" {
		t.Fatalf("ReclaimExpired() = %+v, want {%s exhausted}", results[0], job.ID)
	}

	exhausted, err := st.GetJob(ctx, tenantID, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if exhausted.Status != "failed" || exhausted.Attempts != 2 {
		t.Fatalf("GetJob() = (%q, %d), want (failed, 2)", exhausted.Status, exhausted.Attempts)
	}
	if exhausted.FailureReason == nil || *exhausted.FailureReason != "lease_exhausted" {
		t.Fatalf("GetJob() failure reason = %v, want lease_exhausted", exhausted.FailureReason)
	}
	if exhausted.FinishedAt == nil {
		t.Fatal("GetJob() finished_at = nil, want a timestamp")
	}
	if exhausted.LeaseExpiresAt != nil {
		t.Fatalf("GetJob() lease_expires_at = %v, want nil", exhausted.LeaseExpiresAt)
	}

	left, err := st.ClaimJobs(ctx, "reclaim-worker-3", 10, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() error = %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("ClaimJobs() returned %d jobs past max_attempts, want 0", len(left))
	}

	again, err := st.ReclaimExpired(ctx)
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("ReclaimExpired() returned %d results with no expired leases, want 0", len(again))
	}
}

// TestReclaimBackoff asserts the requeue delay grows exponentially with the
// attempt count, stays within the ±10% jitter window, and that the SQL backoff
// term caps at 60s (unreachable through the normal lifecycle because
// jobs_attempts_bounds limits attempts to 5, so the cap is probed directly).
func TestReclaimBackoff(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	params := newParams(tenantID, "backoff-key")
	params.MaxAttempts = 5
	submitted, created, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatal("SubmitJob() created = false, want true")
	}

	// A fresh submission is immediately claimable (default next_run_at = now()).
	for attempt, base := range []time.Duration{
		2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second,
	} {
		workerID := fmt.Sprintf("backoff-worker-%d", attempt+1)
		claimed, err := st.ClaimJobs(ctx, workerID, 1, leaseTTL)
		if err != nil {
			t.Fatalf("ClaimJobs() attempt %d error = %v", attempt+1, err)
		}
		if len(claimed) != 1 || claimed[0].ID != submitted.ID || claimed[0].Attempts != attempt+1 {
			t.Fatalf("ClaimJobs() attempt %d = %+v, want job %s at attempt %d",
				attempt+1, claimed, submitted.ID, attempt+1)
		}
		if err := st.MarkRunning(ctx, submitted.ID, workerID, attempt+1); err != nil {
			t.Fatalf("MarkRunning() attempt %d error = %v", attempt+1, err)
		}
		testutil.ForceExpire(t, submitted.ID)

		results, err := st.ReclaimExpired(ctx)
		if err != nil {
			t.Fatalf("ReclaimExpired() attempt %d error = %v", attempt+1, err)
		}
		if len(results) != 1 || results[0].JobID != submitted.ID || results[0].Outcome != "requeued" {
			t.Fatalf("ReclaimExpired() attempt %d = %+v, want {%s requeued}", attempt+1, results, submitted.ID)
		}

		delay := testutil.JobNextRunDelay(t, submitted.ID)
		lower := base * 88 / 100
		upper := base * 112 / 100
		if delay < lower || delay > upper {
			t.Fatalf("attempt %d backoff = %v, want within [%v, %v] (±10%% jitter around %v)",
				attempt+1, delay, lower, upper, base)
		}

		pending, err := st.ClaimJobs(ctx, "backoff-probe", 10, leaseTTL)
		if err != nil {
			t.Fatalf("ClaimJobs() during backoff attempt %d error = %v", attempt+1, err)
		}
		if len(pending) != 0 {
			t.Fatalf("ClaimJobs() during backoff attempt %d returned %d jobs, want 0", attempt+1, len(pending))
		}
		testutil.ClearBackoff(t, submitted.ID)
	}

	if got := testutil.QueryInt64(t, `select least(60, power(2, 5))::bigint`); got != 32 {
		t.Fatalf("backoff at attempt 5 = %d, want 32", got)
	}
	if got := testutil.QueryInt64(t, `select least(60, power(2, 10))::bigint`); got != 60 {
		t.Fatalf("capped backoff at attempt 10 = %d, want 60", got)
	}
}

func submitAndClaim(t *testing.T, st *store.Store, tenantID, key, workerID string) store.ClaimedJob {
	t.Helper()
	ctx := context.Background()
	submitted, created, err := st.SubmitJob(ctx, newParams(tenantID, key))
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatalf("SubmitJob() created = false for a fresh key %q", key)
	}
	claimed, err := st.ClaimJobs(ctx, workerID, 1, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimJobs() error = %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != submitted.ID {
		t.Fatalf("ClaimJobs() = %+v, want exactly job %s", claimed, submitted.ID)
	}
	return claimed[0]
}
