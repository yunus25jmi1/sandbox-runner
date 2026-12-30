// Package worker consumes the job queue and runs each claim in the sandbox.
package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"sandbox-runner/internal/objstore"
	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
)

// Runner is the sandbox surface the worker depends on. *sandbox.Runner
// implements it; tests substitute a fake.
type Runner interface {
	Run(ctx context.Context, spec sandbox.Spec) (sandbox.Result, error)
	Sweep(ctx context.Context, keep func(sandbox.ContainerRef) (bool, error)) error
}

// LogSink stores one attempt's bounded log output. It is optional: a worker
// without a sink completes jobs with a null log key.
type LogSink interface {
	PutLog(ctx context.Context, key string, r io.Reader, size int64) error
}

const (
	defaultLogUploadTimeout = 10 * time.Second
	defaultStoreCallTimeout = 10 * time.Second
)

// Config controls the worker loop. A non-positive interval disables that
// ticker; tests use that to drive the loop deterministically.
type Config struct {
	// WorkerID identifies this process in lease guards. Required.
	WorkerID          string
	Concurrency       int
	LeaseTTL          time.Duration
	HeartbeatInterval time.Duration
	ReclaimInterval   time.Duration
	SweepInterval     time.Duration
	PollInterval      time.Duration
	// LogUploadTimeout bounds each log upload; non-positive uses 10s.
	LogUploadTimeout time.Duration
	// StoreCallTimeout bounds each store call made by the worker; non-positive
	// uses 10s. A stalled Postgres must not hang claim, heartbeat, completion,
	// reclaim, or shutdown.
	StoreCallTimeout time.Duration
	// LogSink is optional object storage for job logs.
	LogSink LogSink
}

// Worker claims queued jobs and executes them one sandbox container per
// attempt. All queue state lives in Postgres; the worker keeps nothing in
// memory across claims.
type Worker struct {
	store   *store.Store
	runner  Runner
	cfg     Config
	log     *slog.Logger
	metrics *workerMetrics
}

// New validates cfg and returns a worker.
func New(st *store.Store, runner Runner, cfg Config, logger *slog.Logger) (*Worker, error) {
	if st == nil {
		return nil, errors.New("worker: nil store")
	}
	if runner == nil {
		return nil, errors.New("worker: nil runner")
	}
	if cfg.WorkerID == "" {
		return nil, errors.New("worker: WorkerID is required")
	}
	if cfg.Concurrency < 1 {
		return nil, fmt.Errorf("worker: concurrency must be at least 1, got %d", cfg.Concurrency)
	}
	if cfg.LeaseTTL <= 0 {
		return nil, errors.New("worker: lease TTL must be positive")
	}
	if cfg.LogUploadTimeout <= 0 {
		cfg.LogUploadTimeout = defaultLogUploadTimeout
	}
	if cfg.StoreCallTimeout <= 0 {
		cfg.StoreCallTimeout = defaultStoreCallTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store:   st,
		runner:  runner,
		cfg:     cfg,
		log:     logger,
		metrics: newWorkerMetrics(),
	}, nil
}

// storeContext derives a per-call deadline from parent so a stalled Postgres
// cannot hang a worker store call indefinitely. Callers must cancel the
// returned function to release the timer.
func (w *Worker) storeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, w.cfg.StoreCallTimeout)
}

// Run claims and executes jobs until ctx is cancelled. Cancellation stops new
// claims but never interrupts an in-flight run: shutdown waits for every claimed
// job to finish and record its result. Run returns after all helper goroutines
// have exited.
func (w *Worker) Run(ctx context.Context) error {
	var helpers sync.WaitGroup
	if w.cfg.ReclaimInterval > 0 {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			w.reclaimLoop(ctx)
		}()
	}
	if w.cfg.SweepInterval > 0 {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			w.sweepLoop(ctx)
		}()
	}

	if err := w.sweepOnce(ctx); err != nil && ctx.Err() == nil {
		w.log.Warn("startup sweep failed", "error", err)
	}

	// finished carries one token per job goroutine. Its capacity equals
	// Concurrency so a completing job can never block while Run is claiming.
	finished := make(chan struct{}, w.cfg.Concurrency)
	inflight := 0

	for {
		for inflight < w.cfg.Concurrency && ctx.Err() == nil {
			claimCtx, cancelClaim := w.storeContext(ctx)
			jobs, err := w.store.ClaimJobs(claimCtx, w.cfg.WorkerID, w.cfg.Concurrency-inflight, w.cfg.LeaseTTL)
			cancelClaim()
			if err != nil {
				if ctx.Err() == nil {
					w.log.Warn("claim jobs failed", "error", err)
				}
				break
			}
			if len(jobs) == 0 {
				break
			}
			w.metrics.claimed.Add(float64(len(jobs)))
			for _, job := range jobs {
				inflight++
				go func(job store.ClaimedJob) {
					defer func() { finished <- struct{}{} }()
					w.execute(ctx, job)
				}(job)
			}
		}

		if ctx.Err() != nil {
			break
		}

		var pollC <-chan time.Time
		var timer *time.Timer
		if w.cfg.PollInterval > 0 {
			timer = time.NewTimer(w.cfg.PollInterval)
			pollC = timer.C
		}
		select {
		case <-ctx.Done():
		case <-finished:
			inflight--
		case <-pollC:
		}
		if timer != nil {
			timer.Stop()
		}
	}

	// Drain every claimed job. execute detaches from the shutdown signal, so
	// these goroutines still hold their leases and can record results.
	for inflight > 0 {
		<-finished
		inflight--
	}
	helpers.Wait()
	return nil
}

// execute runs one claim through start, heartbeat, sandbox, and completion.
// The job's context is detached from the parent so a shutdown signal cannot
// abandon a claimed attempt mid-run.
func (w *Worker) execute(parent context.Context, job store.ClaimedJob) {
	started := time.Now()
	defer func() {
		w.metrics.duration.Observe(time.Since(started).Seconds())
	}()

	stageStart := started
	stagesMs := map[string]int64{}
	observe := func(name string, d time.Duration) {
		stagesMs[name] = d.Milliseconds()
		w.metrics.stages.WithLabelValues(name).Observe(d.Seconds())
	}
	lap := func(name string) {
		now := time.Now()
		observe(name, now.Sub(stageStart))
		stageStart = now
	}
	report := func(status string) {
		w.log.Info("job stages",
			"job_id", job.ID,
			"attempt", job.Attempts,
			"worker_id", w.cfg.WorkerID,
			"status", status,
			"stage_ms", stagesMs,
		)
	}

	workCtx := context.WithoutCancel(parent)

	// Claim-path sweep: only this claim's stale attempts may die. Every other
	// job's container belongs to a different, concurrently running claim.
	if err := w.runner.Sweep(workCtx, func(ref sandbox.ContainerRef) (bool, error) {
		return ref.JobID != job.ID || ref.Attempt == job.Attempts, nil
	}); err != nil {
		// A sweep failure must not strand the claim; Runner.Run still removes
		// its own container, and the next sweep retries.
		w.log.Warn("claim-path sweep failed", "job_id", job.ID, "error", err)
	}
	lap("claim_sweep")

	markCtx, cancelMark := w.storeContext(workCtx)
	err := w.store.MarkRunning(markCtx, job.ID, w.cfg.WorkerID, job.Attempts)
	cancelMark()
	lap("mark_running")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			w.log.Warn("claim lost before start", "job_id", job.ID, "attempt", job.Attempts)
		} else {
			w.log.Warn("mark job running failed", "job_id", job.ID, "error", err)
		}
		report("mark_failed")
		return
	}

	runCtx, cancelRun := context.WithCancel(workCtx)
	defer cancelRun()

	stopHeartbeat, heartbeatLost := w.startHeartbeat(workCtx, job, cancelRun)

	result, _ := w.runner.Run(runCtx, specFor(job))
	for name, d := range result.Stages {
		observe("sandbox_"+name, d)
	}
	lap("sandbox_run")

	// A lost lease cancels the run context. The attempt's result is worthless:
	// the reclaim path owns the row now, so record nothing.
	lostLease := func() bool {
		select {
		case <-heartbeatLost:
			return true
		default:
			return false
		}
	}
	if lostLease() {
		stopHeartbeat()
		w.log.Warn("lease lost during run; result discarded",
			"job_id", job.ID, "attempt", job.Attempts)
		report("lease_lost")
		return
	}

	completion := completionFor(job, w.cfg.WorkerID, result)

	// Upload while the heartbeat is still running so a slow object store
	// cannot let the lease lapse; CompleteJob happens before the heartbeat
	// stops below.
	if w.cfg.LogSink != nil {
		key := objstore.LogKey(job.TenantID, job.ID, job.Attempts)
		size := int64(len(result.Log.Bytes))
		uploadCtx, cancelUpload := context.WithTimeout(workCtx, w.cfg.LogUploadTimeout)
		err := w.cfg.LogSink.PutLog(uploadCtx, key, bytes.NewReader(result.Log.Bytes), size)
		cancelUpload()
		if err != nil {
			// A log failure never fails the job: complete with a null log key.
			w.log.Warn("log upload failed; completing without logs",
				"job_id", job.ID, "attempt", job.Attempts, "error", err)
		} else {
			completion.LogObjectKey = &key
			completion.LogBytes = &size
			completion.LogTruncated = result.Log.Truncated
		}
	}
	lap("log_upload")

	if lostLease() {
		stopHeartbeat()
		w.log.Warn("lease lost during log upload; result discarded",
			"job_id", job.ID, "attempt", job.Attempts)
		report("lease_lost")
		return
	}

	completeCtx, cancelComplete := w.storeContext(workCtx)
	err = w.store.CompleteJob(completeCtx, completion)
	cancelComplete()
	lap("complete")

	// The heartbeat must outlive CompleteJob so a slow completion cannot let
	// the lease lapse; it stops only now, after the guarded write returned.
	stopHeartbeat()

	switch {
	case errors.Is(err, store.ErrNotFound):
		w.log.Warn("completion was a no-op; lease lost",
			"job_id", job.ID, "attempt", job.Attempts)
		report("lease_lost")
	case err != nil:
		w.log.Error("complete job failed", "job_id", job.ID, "error", err)
		report("complete_failed")
	case completion.FailureReason != nil:
		w.metrics.failures.WithLabelValues(*completion.FailureReason).Inc()
		report(completion.Status)
	default:
		report(completion.Status)
	}
}

// startHeartbeat renews the lease until stopped or until the store rejects the
// renewal. On rejection it marks the loss, cancels the run, and exits. stop
// joins the goroutine and is safe to call more than once.
func (w *Worker) startHeartbeat(ctx context.Context, job store.ClaimedJob, cancelRun context.CancelFunc) (func(), <-chan struct{}) {
	hbCtx, cancel := context.WithCancel(ctx)
	lost := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)
		if w.cfg.HeartbeatInterval <= 0 {
			<-hbCtx.Done()
			return
		}
		ticker := time.NewTicker(w.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				callCtx, cancelCall := w.storeContext(hbCtx)
				err := w.store.Heartbeat(callCtx, job.ID, w.cfg.WorkerID, job.Attempts, w.cfg.LeaseTTL)
				cancelCall()
				if err != nil {
					if hbCtx.Err() != nil {
						// The heartbeat is being stopped; not a lease loss.
						return
					}
					w.log.Warn("heartbeat lost; cancelling run",
						"job_id", job.ID, "attempt", job.Attempts, "error", err)
					close(lost)
					cancelRun()
					return
				}
			}
		}
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	return stop, lost
}

// specFor maps a claimed job onto the sandbox spec. Env keys are already sorted
// by the store, so the argv environment is deterministic.
func specFor(job store.ClaimedJob) sandbox.Spec {
	env := make([]string, 0, len(job.EnvKeys))
	for _, key := range job.EnvKeys {
		env = append(env, key+"="+job.Env[key])
	}
	return sandbox.Spec{
		Image:     job.Image,
		Argv:      job.Argv,
		Env:       env,
		Stdin:     job.Stdin,
		Timeout:   time.Duration(job.TimeoutSeconds) * time.Second,
		CPUMillis: job.CPUMillis,
		MemoryMB:  job.MemoryMB,
		PIDsLimit: job.PIDsLimit,
		JobID:     job.ID,
		Attempt:   job.Attempts,
	}
}

// completionFor maps a sandbox result onto the guarded completion row. Exit
// codes are recorded only for a real process exit: succeeded and nonzero_exit.
// Timed-out, OOM-killed, and sandbox-error attempts have no meaningful code,
// and the schema requires exit_code to stay null for those failure reasons.
func completionFor(job store.ClaimedJob, WorkerID string, result sandbox.Result) store.Completion {
	completion := store.Completion{
		JobID:    job.ID,
		WorkerID: WorkerID,
		Attempt:  job.Attempts,
	}
	failure := result.FailureReason()
	if failure == nil {
		exit := result.ExitCode
		completion.Status = "succeeded"
		completion.ExitCode = &exit
		return completion
	}
	completion.Status = "failed"
	completion.FailureReason = failure
	if *failure == sandbox.FailureNonzeroExit {
		exit := result.ExitCode
		completion.ExitCode = &exit
	}
	return completion
}
