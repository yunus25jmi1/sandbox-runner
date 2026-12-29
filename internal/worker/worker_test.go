package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

const defaultTestDSN = "postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable"

// TestMain gives this package its own scratch database. ClaimJobs and
// ReclaimExpired are global: they pick up any queued or expired job in the
// database, regardless of tenant. `go test` runs package binaries in parallel,
// so sharing one database with internal/store lets each side steal the other's
// fixtures. A throwaway database keeps the plan's combined verify command
// deterministic while still running testutil's real migrations and the store's
// real SQL. testutil reads TEST_DATABASE_URL at call time, so setting it here
// covers both its admin pool and the per-test stores.
func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		base = defaultTestDSN
	}
	scratchDSN, drop, err := testutil.ScratchDatabase(base, "sandbox_worker_test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "worker tests: scratch database unavailable (%v); using the shared test database\n", err)
		drop = func() {}
	} else if err := os.Setenv("TEST_DATABASE_URL", scratchDSN); err != nil {
		fmt.Fprintf(os.Stderr, "worker tests: set TEST_DATABASE_URL: %v\n", err)
		drop()
		os.Exit(1)
	}
	code := m.Run()
	drop()
	os.Exit(code)
}

// runBlockMode selects how fakeRunner.Run holds a claimed job.
type runBlockMode int

const (
	// blockNone returns the configured result immediately.
	blockNone runBlockMode = iota
	// blockRelease waits for the release channel or for context cancellation.
	blockRelease
	// blockContext waits only for context cancellation.
	blockContext
)

// fakeRunner is a deterministic Runner. It records every Run spec and every
// Sweep call, and blocks only the configured job so an unrelated claim (possible
// only when the scratch database could not be created) cannot stall the
// scenario under test.
type fakeRunner struct {
	mu sync.Mutex

	blockMode  runBlockMode
	blockJobID string
	release    chan struct{}
	result     sandbox.Result

	started  chan sandbox.Spec
	finished chan string

	runs     []sandbox.Spec
	sweepsFn func(call int) []sandbox.ContainerRef
	sweeps   []sweepRecord
}

// sweepRecord is one observed Sweep call.
type sweepRecord struct {
	refs    []sandbox.ContainerRef
	removed []string
}

func newFakeRunner(result sandbox.Result) *fakeRunner {
	return &fakeRunner{
		result:   result,
		started:  make(chan sandbox.Spec, 64),
		finished: make(chan string, 64),
	}
}

// Run records the spec, signals that the run started, blocks per the configured
// mode for the configured job, and returns the configured result.
func (f *fakeRunner) Run(ctx context.Context, spec sandbox.Spec) (sandbox.Result, error) {
	f.mu.Lock()
	f.runs = append(f.runs, spec)
	mode := f.blockMode
	blockID := f.blockJobID
	release := f.release
	result := f.result
	f.mu.Unlock()

	f.started <- spec

	if blockID == "" || blockID == spec.JobID {
		switch mode {
		case blockRelease:
			select {
			case <-release:
			case <-ctx.Done():
			}
		case blockContext:
			<-ctx.Done()
		}
	}

	f.finished <- spec.JobID
	return result, nil
}

// Sweep evaluates the worker's keep predicate over the configured containers
// and records which IDs were removed. The mutex serializes calls so call 0 is
// always the startup sweep and per-call fixtures stay consistent.
func (f *fakeRunner) Sweep(_ context.Context, keep func(sandbox.ContainerRef) (bool, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	call := len(f.sweeps)
	var refs []sandbox.ContainerRef
	if f.sweepsFn != nil {
		refs = f.sweepsFn(call)
	}
	record := sweepRecord{refs: append([]sandbox.ContainerRef(nil), refs...)}
	for _, ref := range refs {
		alive, err := keep(ref)
		if err != nil {
			f.sweeps = append(f.sweeps, record)
			return err
		}
		if !alive {
			record.removed = append(record.removed, ref.ID)
		}
	}
	f.sweeps = append(f.sweeps, record)
	return nil
}

func (f *fakeRunner) sweepSnapshot() []sweepRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sweepRecord, len(f.sweeps))
	for i, record := range f.sweeps {
		out[i] = sweepRecord{
			refs:    append([]sandbox.ContainerRef(nil), record.refs...),
			removed: append([]string(nil), record.removed...),
		}
	}
	return out
}

// removedContainers flattens every removal recorded across all sweeps.
func (f *fakeRunner) removedContainers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for _, record := range f.sweeps {
		ids = append(ids, record.removed...)
	}
	return ids
}

func (f *fakeRunner) runSpecs() []sandbox.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sandbox.Spec(nil), f.runs...)
}

func testWorkerConfig() Config {
	return Config{
		WorkerID:          "test-worker",
		Concurrency:       1,
		LeaseTTL:          5 * time.Second,
		HeartbeatInterval: 0,
		ReclaimInterval:   0,
		SweepInterval:     0,
		PollInterval:      10 * time.Millisecond,
	}
}

func newTestWorker(t *testing.T, st *store.Store, runner Runner, cfg Config) *Worker {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	w, err := New(st, runner, cfg, logger)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return w
}

// workerHandle runs Worker.Run in the background and makes every test wait for
// it to return, including on failure paths.
type workerHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func startWorker(t *testing.T, w *Worker) *workerHandle {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &workerHandle{cancel: cancel, done: make(chan struct{})}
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

func (h *workerHandle) wait(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for Worker.Run to return")
	}
	if h.err != nil {
		t.Fatalf("Worker.Run() error = %v", h.err)
	}
}

func waitForRunStart(t *testing.T, runner *fakeRunner, jobID string) sandbox.Spec {
	t.Helper()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case spec := <-runner.started:
			if spec.JobID == jobID {
				return spec
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for fake runner to start job %s", jobID)
		}
	}
}

func waitForRunFinish(t *testing.T, runner *fakeRunner, jobID string) {
	t.Helper()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case id := <-runner.finished:
			if id == jobID {
				return
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for fake runner to finish job %s", jobID)
		}
	}
}

// pollUntil is the only waiting primitive in this file: a short ticker with a
// hard ceiling. There are no sleeps, and a timeout fails the test.
func pollUntil(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	ticker := time.NewTicker(15 * time.Millisecond)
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

func getJob(t *testing.T, st *store.Store, jobID string) store.Job {
	t.Helper()
	job, err := st.GetJobByID(context.Background(), jobID)
	if err != nil {
		t.Fatalf("GetJobByID(%s) error = %v", jobID, err)
	}
	return job
}

func waitJobStatus(t *testing.T, st *store.Store, jobID, status string) store.Job {
	t.Helper()
	var job store.Job
	pollUntil(t, 30*time.Second, "job "+jobID+" to reach "+status, func() bool {
		current, err := st.GetJobByID(context.Background(), jobID)
		if err != nil {
			return false
		}
		job = current
		return current.Status == status
	})
	return job
}

// claimOneOf claims jobs until it owns one of want. Foreign queued jobs are
// leased and left alone; inside this package the first call always succeeds.
func claimOneOf(t *testing.T, st *store.Store, workerID string, want map[string]bool) store.ClaimedJob {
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

func reclaimOutcome(t *testing.T, results []store.ReclaimResult, jobID string) string {
	t.Helper()
	for _, result := range results {
		if result.JobID == jobID {
			return result.Outcome
		}
	}
	t.Fatalf("ReclaimExpired() did not report job %s: %+v", jobID, results)
	return ""
}

func assertRemovedContainers(t *testing.T, removed []string, want ...string) {
	t.Helper()
	counts := make(map[string]int, len(removed))
	for _, id := range removed {
		counts[id]++
	}
	if len(counts) != len(want) {
		t.Fatalf("removed containers = %v, want exactly %v", removed, want)
	}
	for _, id := range want {
		if counts[id] == 0 {
			t.Fatalf("removed containers = %v, want %v", removed, want)
		}
	}
}

// Cases 1 and 2: a clean run records succeeded/exit 0, and a non-zero exit
// records failed/nonzero_exit with the exit code preserved.
func TestWorkerCompletion(t *testing.T) {
	exitZero := 0
	exitThree := 3
	nonzeroExit := sandbox.FailureNonzeroExit

	tests := []struct {
		name         string
		result       sandbox.Result
		wantStatus   string
		wantExitCode *int
		wantReason   *string
	}{
		{
			name:         "success",
			result:       sandbox.Result{ExitCode: 0},
			wantStatus:   "succeeded",
			wantExitCode: &exitZero,
		},
		{
			name:         "nonzero exit",
			result:       sandbox.Result{ExitCode: 3},
			wantStatus:   "failed",
			wantExitCode: &exitThree,
			wantReason:   &nonzeroExit,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := testutil.NewDB(t)
			jobID := testutil.SeedJobs(t, 1)[0]

			runner := newFakeRunner(tt.result)
			w := newTestWorker(t, st, runner, testWorkerConfig())
			h := startWorker(t, w)

			job := waitJobStatus(t, st, jobID, tt.wantStatus)
			h.cancel()
			h.wait(t)

			if job.Status != tt.wantStatus {
				t.Fatalf("job status = %q, want %q", job.Status, tt.wantStatus)
			}
			if job.Attempts != 1 {
				t.Fatalf("job attempts = %d, want 1", job.Attempts)
			}
			if job.ExitCode == nil || *job.ExitCode != *tt.wantExitCode {
				t.Fatalf("job exit code = %v, want %d", job.ExitCode, *tt.wantExitCode)
			}
			if tt.wantReason == nil {
				if job.FailureReason != nil {
					t.Fatalf("job failure reason = %q, want nil", *job.FailureReason)
				}
			} else if job.FailureReason == nil || *job.FailureReason != *tt.wantReason {
				t.Fatalf("job failure reason = %v, want %q", job.FailureReason, *tt.wantReason)
			}
			if job.FinishedAt == nil {
				t.Fatal("job finished_at = nil, want a timestamp")
			}

			// An older queued job could precede this one when the shared test
			// database is used, so find this job's spec instead of index 0.
			var spec *sandbox.Spec
			specs := runner.runSpecs()
			for i := range specs {
				if specs[i].JobID == jobID {
					spec = &specs[i]
					break
				}
			}
			if spec == nil {
				t.Fatalf("fake runner never ran job %s", jobID)
			}
			if spec.Attempt != 1 {
				t.Fatalf("Run spec attempt = %d, want 1", spec.Attempt)
			}
		})
	}
}

type sinkCall struct {
	key  string
	body []byte
	size int64
}

// fakeLogSink records PutLog calls and can fail, block until released, or wait
// for the upload context deadline.
type fakeLogSink struct {
	mu    sync.Mutex
	calls []sinkCall
	err   error
	block chan struct{}
}

func (s *fakeLogSink) PutLog(ctx context.Context, key string, r io.Reader, size int64) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.calls = append(s.calls, sinkCall{key: key, body: body, size: size})
	block := s.block
	putErr := s.err
	s.mu.Unlock()

	if putErr != nil {
		return putErr
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *fakeLogSink) snapshot() []sinkCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sinkCall(nil), s.calls...)
}

func TestWorkerUploadsLogs(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]
	body := []byte("hello from the sandbox\n")

	sink := &fakeLogSink{}
	runner := newFakeRunner(sandbox.Result{
		ExitCode: 0,
		Log: sandbox.LogResult{
			Bytes:     body,
			Truncated: true,
			Total:     128,
		},
	})
	cfg := testWorkerConfig()
	cfg.LogSink = sink
	cfg.LogUploadTimeout = time.Second

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)
	job := waitJobStatus(t, st, jobID, "succeeded")
	h.cancel()
	h.wait(t)

	wantKey := "logs/" + job.TenantID + "/" + job.ID + "/attempt-1.log"
	if job.LogObjectKey == nil || *job.LogObjectKey != wantKey {
		t.Fatalf("log_object_key = %v, want %q", job.LogObjectKey, wantKey)
	}
	if job.LogBytes == nil || *job.LogBytes != int64(len(body)) {
		t.Fatalf("log_bytes = %v, want %d", job.LogBytes, len(body))
	}
	if !job.LogTruncated {
		t.Fatal("log_truncated = false, want true")
	}

	calls := sink.snapshot()
	if len(calls) != 1 {
		t.Fatalf("PutLog calls = %d, want 1", len(calls))
	}
	if calls[0].key != wantKey || calls[0].size != int64(len(body)) ||
		!bytes.Equal(calls[0].body, body) {
		t.Fatalf("PutLog call = %+v, want key %q size %d body %q",
			calls[0], wantKey, len(body), body)
	}
}

// A stale attempt that lost its lease uploads to its own attempt-fenced key,
// so it cannot overwrite the live attempt's log object.
func TestWorkerStaleAttemptLogKeyFenced(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	staleRunner := newFakeRunner(sandbox.Result{
		ExitCode: 0,
		Log:      sandbox.LogResult{Bytes: []byte("stale attempt\n"), Total: 14},
	})
	staleRunner.blockMode = blockRelease
	staleRunner.blockJobID = jobID
	staleRunner.release = make(chan struct{})

	staleSink := &fakeLogSink{}
	staleCfg := testWorkerConfig()
	staleCfg.WorkerID = "stale-worker"
	staleCfg.LogSink = staleSink
	staleCfg.LogUploadTimeout = time.Second
	staleWorker := newTestWorker(t, st, staleRunner, staleCfg)
	staleHandle := startWorker(t, staleWorker)

	if spec := waitForRunStart(t, staleRunner, jobID); spec.Attempt != 1 {
		t.Fatalf("stale Run spec attempt = %d, want 1", spec.Attempt)
	}

	testutil.ForceExpire(t, jobID)
	results, err := st.ReclaimExpired(context.Background())
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if outcome := reclaimOutcome(t, results, jobID); outcome != "requeued" {
		t.Fatalf("ReclaimExpired() outcome = %q, want requeued", outcome)
	}

	liveRunner := newFakeRunner(sandbox.Result{
		ExitCode: 0,
		Log:      sandbox.LogResult{Bytes: []byte("live attempt\n"), Total: 13},
	})
	liveSink := &fakeLogSink{}
	liveCfg := testWorkerConfig()
	liveCfg.WorkerID = "live-worker"
	liveCfg.LogSink = liveSink
	liveCfg.LogUploadTimeout = time.Second
	liveWorker := newTestWorker(t, st, liveRunner, liveCfg)
	liveHandle := startWorker(t, liveWorker)

	liveJob := waitJobStatus(t, st, jobID, "succeeded")
	if liveJob.Attempts != 2 {
		t.Fatalf("job attempts = %d, want 2", liveJob.Attempts)
	}
	wantLiveKey := "logs/" + liveJob.TenantID + "/" + liveJob.ID + "/attempt-2.log"
	if liveJob.LogObjectKey == nil || *liveJob.LogObjectKey != wantLiveKey {
		t.Fatalf("log_object_key = %v, want %q", liveJob.LogObjectKey, wantLiveKey)
	}
	liveCalls := liveSink.snapshot()
	if len(liveCalls) != 1 || liveCalls[0].key != wantLiveKey {
		t.Fatalf("live PutLog calls = %+v, want one call with key %q", liveCalls, wantLiveKey)
	}

	// Releasing the stale attempt lets it finish and upload after its lease was
	// lost. Its upload must land on a distinct attempt-1 key.
	close(staleRunner.release)
	pollUntil(t, 30*time.Second, "stale attempt log upload", func() bool {
		return len(staleSink.snapshot()) == 1
	})
	staleHandle.cancel()
	staleHandle.wait(t)
	liveHandle.cancel()
	liveHandle.wait(t)

	wantStaleKey := "logs/" + liveJob.TenantID + "/" + liveJob.ID + "/attempt-1.log"
	staleCalls := staleSink.snapshot()
	if len(staleCalls) != 1 || staleCalls[0].key != wantStaleKey {
		t.Fatalf("stale PutLog calls = %+v, want one call with key %q", staleCalls, wantStaleKey)
	}
	if staleCalls[0].key == liveCalls[0].key {
		t.Fatalf("stale and live attempts share log key %q", staleCalls[0].key)
	}

	job := getJob(t, st, jobID)
	if job.Status != "succeeded" || job.Attempts != 2 {
		t.Fatalf("job = (%q, attempts %d), want (succeeded, 2)", job.Status, job.Attempts)
	}
	if job.LogObjectKey == nil || *job.LogObjectKey != wantLiveKey {
		t.Fatalf("log_object_key = %v, want %q after stale upload", job.LogObjectKey, wantLiveKey)
	}
	if job.LogBytes == nil || *job.LogBytes != int64(len("live attempt\n")) {
		t.Fatalf("log_bytes = %v, want %d", job.LogBytes, len("live attempt\n"))
	}
}

func TestWorkerUploadFailureStillSucceeds(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	sink := &fakeLogSink{err: errors.New("object store unavailable")}
	runner := newFakeRunner(sandbox.Result{
		ExitCode: 0,
		Log:      sandbox.LogResult{Bytes: []byte("lost log\n"), Total: 9},
	})
	cfg := testWorkerConfig()
	cfg.LogSink = sink
	cfg.LogUploadTimeout = time.Second

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)
	job := waitJobStatus(t, st, jobID, "succeeded")
	h.cancel()
	h.wait(t)

	if job.ExitCode == nil || *job.ExitCode != 0 {
		t.Fatalf("exit_code = %v, want 0", job.ExitCode)
	}
	if job.LogObjectKey != nil || job.LogBytes != nil || job.LogTruncated {
		t.Fatalf("log fields = (%v, %v, %v), want all unset",
			job.LogObjectKey, job.LogBytes, job.LogTruncated)
	}
	if calls := sink.snapshot(); len(calls) != 1 {
		t.Fatalf("PutLog calls = %d, want 1", len(calls))
	}
}

func TestWorkerLogUploadTimeout(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	// A sink that never releases is bounded by LOG_UPLOAD_TIMEOUT; the job
	// still completes, with no log key.
	sink := &fakeLogSink{block: make(chan struct{})}
	runner := newFakeRunner(sandbox.Result{
		ExitCode: 0,
		Log:      sandbox.LogResult{Bytes: []byte("slow log\n"), Total: 9},
	})
	cfg := testWorkerConfig()
	cfg.LogSink = sink
	cfg.LogUploadTimeout = 50 * time.Millisecond

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)
	job := waitJobStatus(t, st, jobID, "succeeded")
	h.cancel()
	h.wait(t)

	if job.LogObjectKey != nil || job.LogBytes != nil {
		t.Fatalf("log fields = (%v, %v), want nil after upload timeout",
			job.LogObjectKey, job.LogBytes)
	}
	if calls := sink.snapshot(); len(calls) != 1 {
		t.Fatalf("PutLog calls = %d, want 1", len(calls))
	}
}

func TestWorkerHeartbeatStaysAliveDuringUpload(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	sink := &fakeLogSink{block: make(chan struct{})}
	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	cfg := testWorkerConfig()
	cfg.HeartbeatInterval = 15 * time.Millisecond
	cfg.LeaseTTL = 5 * time.Second
	cfg.LogSink = sink
	cfg.LogUploadTimeout = 5 * time.Second

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)

	pollUntil(t, 30*time.Second, "log upload to start", func() bool {
		return len(sink.snapshot()) == 1
	})
	before := getJob(t, st, jobID)
	if before.Status != "running" || before.LeaseExpiresAt == nil {
		t.Fatalf("job during upload = (%q, lease %v), want running with lease",
			before.Status, before.LeaseExpiresAt)
	}

	// Heartbeats continue while PutLog is blocked, so the lease advances even
	// though CompleteJob has not run yet.
	pollUntil(t, 30*time.Second, "lease renewal during upload", func() bool {
		current := getJob(t, st, jobID)
		return current.LeaseExpiresAt != nil && current.LeaseExpiresAt.After(*before.LeaseExpiresAt)
	})

	close(sink.block)
	job := waitJobStatus(t, st, jobID, "succeeded")
	h.cancel()
	h.wait(t)
	if job.LogObjectKey == nil {
		t.Fatal("log_object_key = nil after upload released, want a key")
	}
}

// Case 3: without heartbeats an expired lease can be reclaimed mid-run; the
// late completion is a no-op and the reclaim path owns the row.
func TestWorkerLeaseLostCompletionNoOp(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.blockMode = blockRelease
	runner.blockJobID = jobID
	runner.release = make(chan struct{})

	w := newTestWorker(t, st, runner, testWorkerConfig())
	h := startWorker(t, w)

	spec := waitForRunStart(t, runner, jobID)
	if spec.Attempt != 1 {
		t.Fatalf("Run spec attempt = %d, want 1", spec.Attempt)
	}

	// Stop the loop before requeueing so it cannot claim the job again while the
	// original attempt is still in flight.
	h.cancel()

	testutil.ForceExpire(t, jobID)
	results, err := st.ReclaimExpired(context.Background())
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if outcome := reclaimOutcome(t, results, jobID); outcome != "requeued" {
		t.Fatalf("ReclaimExpired() outcome = %q, want requeued", outcome)
	}

	close(runner.release)
	h.wait(t)

	job := getJob(t, st, jobID)
	if job.Status != "queued" || job.Attempts != 1 {
		t.Fatalf("job = (%q, attempts %d), want (queued, 1)", job.Status, job.Attempts)
	}
	if job.ExitCode != nil || job.FailureReason != nil || job.FinishedAt != nil {
		t.Fatalf("job = (exit %v, reason %v, finished %v), want all nil",
			job.ExitCode, job.FailureReason, job.FinishedAt)
	}
}

// Case 4: a failed heartbeat cancels the run and records nothing; the row stays
// running for the reclaim path.
func TestWorkerHeartbeatLossCancelsRun(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.blockMode = blockContext
	runner.blockJobID = jobID

	cfg := testWorkerConfig()
	cfg.HeartbeatInterval = 15 * time.Millisecond
	cfg.LeaseTTL = time.Second

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)

	spec := waitForRunStart(t, runner, jobID)
	if spec.Attempt != 1 {
		t.Fatalf("Run spec attempt = %d, want 1", spec.Attempt)
	}

	testutil.ForceExpire(t, jobID)
	waitForRunFinish(t, runner, jobID)

	h.cancel()
	h.wait(t)

	job := getJob(t, st, jobID)
	if job.Status != "running" || job.Attempts != 1 {
		t.Fatalf("job = (%q, attempts %d), want (running, 1)", job.Status, job.Attempts)
	}
	if job.ExitCode != nil || job.FailureReason != nil || job.FinishedAt != nil {
		t.Fatalf("job = (exit %v, reason %v, finished %v), want all nil",
			job.ExitCode, job.FailureReason, job.FinishedAt)
	}
}

// Case 5: the claim-path sweep removes only stale attempts of the claimed job,
// keeping that job's live attempt and every other job's container.
func TestWorkerClaimPathSweep(t *testing.T) {
	st := testutil.NewDB(t)
	ids := testutil.SeedJobs(t, 2)
	seeded := map[string]bool{ids[0]: true, ids[1]: true}

	other := claimOneOf(t, st, "setup-worker", seeded)
	if other.Attempts != 1 {
		t.Fatalf("setup claim attempts = %d, want 1", other.Attempts)
	}
	if err := st.MarkRunning(context.Background(), other.ID, "setup-worker", other.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	var target string
	for _, id := range ids {
		if id != other.ID {
			target = id
			break
		}
	}
	if target == "" {
		t.Fatal("could not identify the unclaimed job")
	}

	refs := []sandbox.ContainerRef{
		{ID: "stale-container", JobID: target, Attempt: 0},
		{ID: "live-container", JobID: target, Attempt: 1},
		{ID: "other-container", JobID: other.ID, Attempt: other.Attempts},
	}

	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.sweepsFn = func(call int) []sandbox.ContainerRef {
		if call == 0 {
			return nil // the startup sweep sees no containers
		}
		// Serve these refs only during target's own claim-path sweep, which runs
		// while target is leased/running at attempt 1. An unrelated queued job
		// could be claimed first when the shared test database is used.
		job, err := st.GetJobByID(context.Background(), target)
		if err != nil {
			return nil
		}
		if job.Attempts != 1 || (job.Status != "leased" && job.Status != "running") {
			return nil
		}
		return refs
	}

	w := newTestWorker(t, st, runner, testWorkerConfig())
	h := startWorker(t, w)

	waitJobStatus(t, st, target, "succeeded")
	h.cancel()
	h.wait(t)

	sweeps := runner.sweepSnapshot()
	if len(sweeps) < 2 {
		t.Fatalf("recorded %d sweeps, want at least 2", len(sweeps))
	}
	if len(sweeps[0].removed) != 0 {
		t.Fatalf("startup sweep removed %v, want none", sweeps[0].removed)
	}
	assertRemovedContainers(t, runner.removedContainers(), "stale-container")

	otherJob := getJob(t, st, other.ID)
	if otherJob.Status != "running" || otherJob.Attempts != other.Attempts {
		t.Fatalf("other job = (%q, attempts %d), want (running, %d)",
			otherJob.Status, otherJob.Attempts, other.Attempts)
	}
}

// Case 6: the reclaim path sweeps only an exhausted job's containers.
func TestWorkerReclaimSweepsExhaustedOnly(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()

	exhaustedID := testutil.SeedJobs(t, 1)[0]
	one := claimOneOf(t, st, "setup-worker", map[string]bool{exhaustedID: true})
	if one.Attempts != 1 {
		t.Fatalf("first claim attempts = %d, want 1", one.Attempts)
	}
	if err := st.MarkRunning(ctx, one.ID, "setup-worker", one.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	testutil.ForceExpire(t, exhaustedID)
	results, err := st.ReclaimExpired(ctx)
	if err != nil {
		t.Fatalf("ReclaimExpired() error = %v", err)
	}
	if outcome := reclaimOutcome(t, results, exhaustedID); outcome != "requeued" {
		t.Fatalf("first ReclaimExpired() outcome = %q, want requeued", outcome)
	}
	testutil.ClearBackoff(t, exhaustedID)

	two := claimOneOf(t, st, "setup-worker", map[string]bool{exhaustedID: true})
	if two.Attempts != 2 {
		t.Fatalf("second claim attempts = %d, want 2", two.Attempts)
	}
	if err := st.MarkRunning(ctx, two.ID, "setup-worker", two.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	liveID := testutil.SeedJobs(t, 1)[0]
	live := claimOneOf(t, st, "setup-worker", map[string]bool{liveID: true})
	if live.Attempts != 1 {
		t.Fatalf("live claim attempts = %d, want 1", live.Attempts)
	}
	if err := st.MarkRunning(ctx, live.ID, "setup-worker", live.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	testutil.ForceExpire(t, exhaustedID)

	refs := []sandbox.ContainerRef{
		{ID: "exhausted-container", JobID: exhaustedID, Attempt: two.Attempts},
		{ID: "live-container", JobID: liveID, Attempt: live.Attempts},
	}
	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.sweepsFn = func(int) []sandbox.ContainerRef { return refs }

	cfg := testWorkerConfig()
	cfg.ReclaimInterval = 15 * time.Millisecond

	w := newTestWorker(t, st, runner, cfg)
	h := startWorker(t, w)

	job := waitJobStatus(t, st, exhaustedID, "failed")
	pollUntil(t, 30*time.Second, "exhausted job container removal", func() bool {
		for _, id := range runner.removedContainers() {
			if id == "exhausted-container" {
				return true
			}
		}
		return false
	})

	h.cancel()
	h.wait(t)

	if job.FailureReason == nil || *job.FailureReason != "lease_exhausted" {
		t.Fatalf("exhausted job failure reason = %v, want lease_exhausted", job.FailureReason)
	}
	assertRemovedContainers(t, runner.removedContainers(), "exhausted-container")

	liveJob := getJob(t, st, liveID)
	if liveJob.Status != "running" || liveJob.Attempts != live.Attempts {
		t.Fatalf("live job = (%q, attempts %d), want (running, %d)",
			liveJob.Status, liveJob.Attempts, live.Attempts)
	}
}

// Case 7: the startup sweep removes containers for terminal jobs and queued
// jobs (which own no live attempt) and keeps a leased or running job's container
// at its current attempt.
func TestWorkerStartupSweep(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()

	// Terminal job: claimed, marked running, and completed successfully.
	terminalID := testutil.SeedJobs(t, 1)[0]
	terminal := claimOneOf(t, st, "setup-worker", map[string]bool{terminalID: true})
	if terminal.Attempts != 1 {
		t.Fatalf("terminal claim attempts = %d, want 1", terminal.Attempts)
	}
	if err := st.MarkRunning(ctx, terminal.ID, "setup-worker", terminal.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}
	exitZero := 0
	if err := st.CompleteJob(ctx, store.Completion{
		JobID:    terminal.ID,
		WorkerID: "setup-worker",
		Attempt:  terminal.Attempts,
		Status:   "succeeded",
		ExitCode: &exitZero,
	}); err != nil {
		t.Fatalf("CompleteJob() error = %v", err)
	}

	// Running job: claimed and marked running; it stays live for the whole test.
	runningID := testutil.SeedJobs(t, 1)[0]
	running := claimOneOf(t, st, "setup-worker", map[string]bool{runningID: true})
	if running.Attempts != 1 {
		t.Fatalf("running claim attempts = %d, want 1", running.Attempts)
	}
	if err := st.MarkRunning(ctx, running.ID, "setup-worker", running.Attempts); err != nil {
		t.Fatalf("MarkRunning() error = %v", err)
	}

	// Leased job: claimed but not yet marked running; it also stays live.
	leasedID := testutil.SeedJobs(t, 1)[0]
	leased := claimOneOf(t, st, "setup-worker", map[string]bool{leasedID: true})
	if leased.Attempts != 1 {
		t.Fatalf("leased claim attempts = %d, want 1", leased.Attempts)
	}

	// Queued job: no attempt has started, so any container carrying its ID is
	// stale even when its attempt number matches the row.
	queuedID := testutil.SeedJobs(t, 1)[0]

	refs := []sandbox.ContainerRef{
		{ID: "terminal-container", JobID: terminal.ID, Attempt: terminal.Attempts},
		{ID: "queued-container", JobID: queuedID, Attempt: 0},
		{ID: "running-container", JobID: running.ID, Attempt: running.Attempts},
		{ID: "running-stale-container", JobID: running.ID, Attempt: running.Attempts - 1},
		{ID: "leased-container", JobID: leased.ID, Attempt: leased.Attempts},
	}
	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.sweepsFn = func(call int) []sandbox.ContainerRef {
		if call == 0 {
			return refs
		}
		return nil
	}

	w := newTestWorker(t, st, runner, testWorkerConfig())
	h := startWorker(t, w)

	// The worker claims and completes the queued job after the startup sweep.
	waitJobStatus(t, st, queuedID, "succeeded")
	h.cancel()
	h.wait(t)

	sweeps := runner.sweepSnapshot()
	if len(sweeps) == 0 {
		t.Fatal("recorded no sweeps")
	}
	assertRemovedContainers(t, sweeps[0].removed,
		"terminal-container", "queued-container", "running-stale-container")
	assertRemovedContainers(t, runner.removedContainers(),
		"terminal-container", "queued-container", "running-stale-container")

	runningJob := getJob(t, st, running.ID)
	if runningJob.Status != "running" || runningJob.Attempts != running.Attempts {
		t.Fatalf("running job = (%q, attempts %d), want (running, %d)",
			runningJob.Status, runningJob.Attempts, running.Attempts)
	}
	leasedJob := getJob(t, st, leased.ID)
	if leasedJob.Status != "leased" || leasedJob.Attempts != leased.Attempts {
		t.Fatalf("leased job = (%q, attempts %d), want (leased, %d)",
			leasedJob.Status, leasedJob.Attempts, leased.Attempts)
	}
}

// Case 8: shutdown stops claiming but waits for the in-flight run and records
// its result.
func TestWorkerShutdownWaitsForInflightRun(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	runner.blockMode = blockRelease
	runner.blockJobID = jobID
	runner.release = make(chan struct{})

	w := newTestWorker(t, st, runner, testWorkerConfig())
	h := startWorker(t, w)

	waitForRunStart(t, runner, jobID)
	h.cancel()

	select {
	case <-h.done:
		t.Fatal("Worker.Run returned while a run was still in flight")
	case <-time.After(100 * time.Millisecond):
	}

	if job := getJob(t, st, jobID); job.Status != "running" {
		t.Fatalf("job status = %q while the run was in flight, want running", job.Status)
	}

	close(runner.release)
	h.wait(t)

	job := waitJobStatus(t, st, jobID, "succeeded")
	if job.ExitCode == nil || *job.ExitCode != 0 {
		t.Fatalf("job exit code = %v, want 0", job.ExitCode)
	}
}

// Case 9: Run leaves no goroutines behind.
func TestWorkerNoGoroutineLeak(t *testing.T) {
	st := testutil.NewDB(t)
	jobID := testutil.SeedJobs(t, 1)[0]

	runner := newFakeRunner(sandbox.Result{ExitCode: 0})
	w := newTestWorker(t, st, runner, testWorkerConfig())

	baseline := runtime.NumGoroutine()
	h := startWorker(t, w)

	waitJobStatus(t, st, jobID, "succeeded")
	h.cancel()
	h.wait(t)

	pollUntil(t, 5*time.Second, "goroutines to drop back to baseline", func() bool {
		return runtime.NumGoroutine() <= baseline
	})
}
