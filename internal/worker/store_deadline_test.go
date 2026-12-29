package worker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

const deadlineTestDSN = "postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable"

// logBuffer is a concurrency-safe sink for slog JSON output so tests can assert
// that a timed-out store call was logged as a warning/error.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// deadlineRunner is a self-contained Runner for the store-deadline tests. It
// can hold a run until released or until its context is cancelled, which lets
// tests acquire a table lock at a precise point in the job lifecycle.
type deadlineRunner struct {
	started  chan sandbox.Spec
	finished chan string
	block    bool
	release  <-chan struct{}
}

func newDeadlineRunner() *deadlineRunner {
	return &deadlineRunner{
		started:  make(chan sandbox.Spec, 16),
		finished: make(chan string, 16),
	}
}

func (r *deadlineRunner) Run(ctx context.Context, spec sandbox.Spec) (sandbox.Result, error) {
	r.started <- spec
	if r.block {
		select {
		case <-r.release:
		case <-ctx.Done():
		}
	}
	r.finished <- spec.JobID
	return sandbox.Result{ExitCode: 0}, nil
}

func (r *deadlineRunner) Sweep(context.Context, func(sandbox.ContainerRef) (bool, error)) error {
	return nil
}

func deadlineTestConfig() Config {
	return Config{
		WorkerID:          "deadline-worker",
		Concurrency:       1,
		LeaseTTL:          5 * time.Second,
		HeartbeatInterval: 0,
		ReclaimInterval:   0,
		SweepInterval:     0,
		PollInterval:      10 * time.Millisecond,
	}
}

type deadlineHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func startDeadlineWorker(t *testing.T, w *Worker) *deadlineHandle {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &deadlineHandle{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(h.done)
		h.err = w.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(30 * time.Second):
			t.Errorf("Worker.Run did not return within 30s")
		}
	})
	return h
}

func (h *deadlineHandle) wait(t *testing.T, ceiling time.Duration) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(ceiling):
		t.Fatalf("Worker.Run did not return within %s", ceiling)
	}
	if h.err != nil {
		t.Fatalf("Worker.Run() error = %v", h.err)
	}
}

// deadlinePoll waits with a short ticker and a hard ceiling; there are no sleeps.
func deadlinePoll(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		<-ticker.C
	}
}

func deadlineWaitStarted(t *testing.T, r *deadlineRunner, jobID string, timeout time.Duration) sandbox.Spec {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case spec := <-r.started:
			if spec.JobID == jobID {
				return spec
			}
		case <-timer.C:
			t.Fatalf("timed out after %s waiting for run start of job %s", timeout, jobID)
		}
	}
}

// lockJobsTable holds an ACCESS EXCLUSIVE lock on jobs in an open transaction,
// stalling every worker store call that touches the table. release is idempotent
// and also registered with t.Cleanup.
func lockJobsTable(t *testing.T) func() {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = deadlineTestDSN
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("test database unavailable (%v); start it with `docker compose up -d postgres`", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		_ = conn.Close(ctx)
		t.Fatalf("begin lock transaction: %v", err)
	}
	if _, err := tx.Exec(ctx, "lock table jobs in access exclusive mode"); err != nil {
		_ = tx.Rollback(ctx)
		_ = conn.Close(ctx)
		t.Fatalf("lock jobs table: %v", err)
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer rcancel()
			if err := tx.Rollback(rctx); err != nil {
				t.Errorf("rollback jobs lock: %v", err)
			}
			if err := conn.Close(rctx); err != nil {
				t.Errorf("close jobs lock connection: %v", err)
			}
		})
	}
	t.Cleanup(release)
	return release
}

// deadlineClaimSeeded claims queued jobs until it owns one of want, tolerating
// unrelated queued jobs when the shared test database is used.
func deadlineClaimSeeded(t *testing.T, st *store.Store, workerID string, want map[string]bool) store.ClaimedJob {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		claimed, err := st.ClaimJobs(ctx, workerID, 1, 60*time.Second)
		if err != nil {
			t.Fatalf("ClaimJobs() error = %v", err)
		}
		if len(claimed) == 0 {
			t.Fatalf("ClaimJobs() returned no jobs while waiting for one of %v", want)
		}
		if want[claimed[0].ID] {
			return claimed[0]
		}
	}
	t.Fatalf("could not claim one of %v after 100 attempts", want)
	return store.ClaimedJob{}
}

func deadlineNewWorker(t *testing.T, st *store.Store, runner Runner, cfg Config, logs *logBuffer) *Worker {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	w, err := New(st, runner, cfg, logger)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return w
}

// deadlineSeedJob seeds one job with attempt headroom. A claim whose client-side
// context expires can still commit on the server, spending an attempt without
// running it; the default max_attempts=2 would let one such lost claim exhaust
// the job, so the bounded-store tests allow up to the schema maximum of 5.
func deadlineSeedJob(t *testing.T) string {
	t.Helper()
	jobID := testutil.SeedJobs(t, 1)[0]
	rows, err := testutil.ExecAdmin(t,
		`update jobs set max_attempts = 5 where id = $1::uuid`, jobID)
	if err != nil || rows != 1 {
		t.Fatalf("raise max_attempts for %s: rows=%d err=%v", jobID, rows, err)
	}
	return jobID
}

// A stalled claim times out, logs a warning, and the loop retries on the next
// tick so the job still runs once the database lock is released. A claim whose
// client context expires can still commit on the server when the lock releases
// at the same moment; that lease is recovered only by lease expiry and reclaim,
// so this test enables reclaim with a short TTL instead of disabling it.
func TestWorkerClaimStoreTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := deadlineSeedJob(t)

	runner := newDeadlineRunner()
	cfg := deadlineTestConfig()
	cfg.StoreCallTimeout = 100 * time.Millisecond
	cfg.LeaseTTL = 2 * time.Second
	cfg.ReclaimInterval = 100 * time.Millisecond
	logs := &logBuffer{}

	release := lockJobsTable(t)
	w := deadlineNewWorker(t, st, runner, cfg, logs)
	h := startDeadlineWorker(t, w)

	deadlinePoll(t, 15*time.Second, "two claim timeouts while jobs is locked", func() bool {
		return strings.Count(logs.String(), "claim jobs failed") >= 2
	})
	if !strings.Contains(logs.String(), "context deadline exceeded") {
		t.Fatalf("claim timeout log missing context deadline exceeded: %s", logs.String())
	}

	release()

	deadlinePoll(t, 15*time.Second, "job completion after lock release", func() bool {
		job, err := st.GetJobByID(context.Background(), jobID)
		return err == nil && job.Status == "succeeded" && job.ExitCode != nil && *job.ExitCode == 0
	})
	h.cancel()
	h.wait(t, 15*time.Second)
}

// A stalled GetJobByID during a sweep is bounded by StoreCallTimeout instead of
// hanging the sweep loop on the long-lived run context.
func TestWorkerSweepStoreTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	runner := newFakeRunner(sandbox.Result{})
	runner.sweepsFn = func(int) []sandbox.ContainerRef {
		return []sandbox.ContainerRef{{
			ID:      "ctr-sweep",
			JobID:   "00000000-0000-0000-0000-000000000001",
			Attempt: 1,
		}}
	}
	cfg := deadlineTestConfig()
	cfg.StoreCallTimeout = 100 * time.Millisecond
	logs := &logBuffer{}
	w := deadlineNewWorker(t, st, runner, cfg, logs)

	release := lockJobsTable(t)
	done := make(chan error, 1)
	go func() { done <- w.sweepOnce(context.Background()) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("sweepOnce() error = %v, want context deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("sweepOnce GetJobByID was not bounded by StoreCallTimeout")
	}
	release()
}

// A stalled MarkRunning times out, abandons the attempt, and leaves the job
// leased without ever starting the sandbox.
func TestWorkerMarkRunningStoreTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]
	job := deadlineClaimSeeded(t, st, "setup-worker", map[string]bool{jobID: true})

	runner := newDeadlineRunner()
	cfg := deadlineTestConfig()
	cfg.StoreCallTimeout = 100 * time.Millisecond
	logs := &logBuffer{}
	w := deadlineNewWorker(t, st, runner, cfg, logs)

	release := lockJobsTable(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		w.execute(context.Background(), job)
	}()

	deadlinePoll(t, 15*time.Second, "mark running timeout", func() bool {
		return strings.Contains(logs.String(), "mark job running failed")
	})
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("execute did not return after MarkRunning timed out")
	}
	if !strings.Contains(logs.String(), "context deadline exceeded") {
		t.Fatalf("mark running timeout log missing context deadline exceeded: %s", logs.String())
	}

	release()

	after := getJob(t, st, jobID)
	if after.Status != "leased" || after.Attempts != 1 {
		t.Fatalf("job = (%q, attempts %d), want (leased, 1)", after.Status, after.Attempts)
	}
	select {
	case spec := <-runner.started:
		t.Fatalf("runner started job %s despite MarkRunning timeout", spec.JobID)
	default:
	}
}

// A heartbeat that stalls past StoreCallTimeout is a failed heartbeat: the run
// context is cancelled, the result is discarded, and CompleteJob is skipped.
func TestWorkerHeartbeatStoreTimeoutCancelsRun(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newDeadlineRunner()
	runner.block = true
	runner.release = make(chan struct{})
	cfg := deadlineTestConfig()
	cfg.HeartbeatInterval = 15 * time.Millisecond
	cfg.StoreCallTimeout = 100 * time.Millisecond
	logs := &logBuffer{}

	w := deadlineNewWorker(t, st, runner, cfg, logs)
	h := startDeadlineWorker(t, w)

	deadlineWaitStarted(t, runner, jobID, 15*time.Second)

	// Stall every jobs write so the next heartbeat tick blocks on the lock.
	release := lockJobsTable(t)

	select {
	case id := <-runner.finished:
		if id != jobID {
			t.Fatalf("runner finished job %s, want %s", id, jobID)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("heartbeat timeout did not cancel the run within 15s")
	}

	deadlinePoll(t, 15*time.Second, "heartbeat timeout warning", func() bool {
		return strings.Contains(logs.String(), "heartbeat lost; cancelling run")
	})
	deadlinePoll(t, 15*time.Second, "lease loss discard warning", func() bool {
		return strings.Contains(logs.String(), "lease lost during run; result discarded")
	})

	// Shutdown must return even while the database lock is still held.
	h.cancel()
	h.wait(t, 15*time.Second)

	release()

	job := getJob(t, st, jobID)
	if job.Status != "running" || job.Attempts != 1 {
		t.Fatalf("job = (%q, attempts %d), want (running, 1)", job.Status, job.Attempts)
	}
	if job.ExitCode != nil || job.FailureReason != nil || job.FinishedAt != nil {
		t.Fatalf("job = (exit %v, reason %v, finished %v), want all nil",
			job.ExitCode, job.FailureReason, job.FinishedAt)
	}
}

// A stalled completion times out, logs an error, and neither the job goroutine
// nor Worker.Run shutdown hangs.
func TestWorkerCompleteJobStoreTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newDeadlineRunner()
	runner.block = true
	releaseRun := make(chan struct{})
	runner.release = releaseRun
	cfg := deadlineTestConfig()
	cfg.StoreCallTimeout = 100 * time.Millisecond
	logs := &logBuffer{}

	w := deadlineNewWorker(t, st, runner, cfg, logs)
	h := startDeadlineWorker(t, w)

	deadlineWaitStarted(t, runner, jobID, 15*time.Second)

	// Hold the lock before letting the run finish so CompleteJob is the call
	// that stalls on the table.
	releaseLock := lockJobsTable(t)
	close(releaseRun)

	deadlinePoll(t, 15*time.Second, "complete job timeout error", func() bool {
		return strings.Contains(logs.String(), "complete job failed")
	})
	if !strings.Contains(logs.String(), "context deadline exceeded") {
		t.Fatalf("complete timeout log missing context deadline exceeded: %s", logs.String())
	}

	h.cancel()
	h.wait(t, 15*time.Second)

	releaseLock()

	job := getJob(t, st, jobID)
	if job.Status != "running" || job.Attempts != 1 {
		t.Fatalf("job = (%q, attempts %d), want (running, 1)", job.Status, job.Attempts)
	}
	if job.ExitCode != nil || job.FailureReason != nil || job.FinishedAt != nil {
		t.Fatalf("job = (exit %v, reason %v, finished %v), want all nil",
			job.ExitCode, job.FailureReason, job.FinishedAt)
	}
}

// A stalled reclaim times out with a warning and the loop retries on the next
// tick, requeueing the expired lease once the lock is released.
func TestWorkerReclaimStoreTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	jobID := deadlineSeedJob(t)

	claimed := deadlineClaimSeeded(t, st, "setup-worker", map[string]bool{jobID: true})
	if err := st.MarkRunning(ctx, claimed.ID, "setup-worker", claimed.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	testutil.ForceExpire(t, jobID)

	runner := newDeadlineRunner()
	cfg := deadlineTestConfig()
	cfg.ReclaimInterval = 15 * time.Millisecond
	cfg.StoreCallTimeout = 100 * time.Millisecond
	logs := &logBuffer{}

	release := lockJobsTable(t)
	w := deadlineNewWorker(t, st, runner, cfg, logs)
	h := startDeadlineWorker(t, w)

	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		job, err := st.GetJobByID(context.Background(), jobID)
		t.Logf("job at failure: %+v err=%v", job, err)
		entries := logs.String()
		if len(entries) > 4000 {
			entries = entries[len(entries)-4000:]
		}
		t.Logf("worker log tail:\n%s", entries)
	})

	deadlinePoll(t, 15*time.Second, "reclaim timeout warning", func() bool {
		return strings.Contains(logs.String(), "reclaim expired leases failed")
	})
	if !strings.Contains(logs.String(), "context deadline exceeded") {
		t.Fatalf("reclaim timeout log missing context deadline exceeded: %s", logs.String())
	}

	release()

	// A reclaim call that timed out can still commit on the server when the
	// lock releases, so the requeued log line may never be emitted. Assert the
	// job state instead: expired lease requeued, then claimed and succeeded on a
	// later attempt. attempts >= 2 requires a second claim, so it can only hold
	// if the lease was requeued; an exact count would also fail whenever a
	// bounded store call abandoned an attempt under load.
	deadlinePoll(t, 15*time.Second, "requeued job to succeed on retry", func() bool {
		job, err := st.GetJobByID(ctx, jobID)
		return err == nil && job.Status == "succeeded" && job.Attempts >= 2
	})

	h.cancel()
	h.wait(t, 15*time.Second)
}

// stopHeartbeat must not hang when it stops while a heartbeat store call is
// blocked on a stalled database.
func TestWorkerStopHeartbeatWhileStoreBlocked(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]
	job := deadlineClaimSeeded(t, st, "setup-worker", map[string]bool{jobID: true})
	if err := st.MarkRunning(context.Background(), job.ID, "setup-worker", job.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	runner := newDeadlineRunner()
	cfg := deadlineTestConfig()
	cfg.HeartbeatInterval = 15 * time.Millisecond
	// Long store timeout so the blocked call would stay stuck without stop
	// cancelling the per-call context.
	cfg.StoreCallTimeout = 30 * time.Second
	logs := &logBuffer{}
	w := deadlineNewWorker(t, st, runner, cfg, logs)

	release := lockJobsTable(t)

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	stop, _ := w.startHeartbeat(runCtx, job, cancelRun)

	// Wait until a heartbeat UPDATE is actually waiting on the table lock.
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = deadlineTestDSN
	}
	observeCtx, cancelObserve := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelObserve()
	observer, err := pgx.Connect(observeCtx, dsn)
	if err != nil {
		t.Fatalf("connect observer: %v", err)
	}
	defer observer.Close(context.Background())
	deadlinePoll(t, 15*time.Second, "heartbeat waiting on jobs lock", func() bool {
		var waiting int
		err := observer.QueryRow(context.Background(), `
			select count(*) from pg_stat_activity
			where state = 'active'
			  and wait_event_type = 'Lock'
			  and query ilike '%lease_expires_at = now()%'`).Scan(&waiting)
		return err == nil && waiting > 0
	})

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stopHeartbeat hung on a blocked heartbeat store call")
	}

	release()
}
