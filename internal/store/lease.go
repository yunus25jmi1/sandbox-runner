package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"sandbox-runner/internal/ids"
)

// ReclaimResult reports one expired lease handled by ReclaimExpired. Outcome is
// "requeued" when the job still has attempts left, "exhausted" when the job
// became terminal.
type ReclaimResult struct {
	JobID   string
	Outcome string
}

// Completion is the guarded terminal write for one attempt of one job.
type Completion struct {
	JobID         string
	WorkerID      string
	Attempt       int
	Status        string
	ExitCode      *int
	FailureReason *string
	LogObjectKey  *string
	LogBytes      *int64
	LogTruncated  bool
}

// claimedColumns is jobColumns plus the raw stdin value. Both env and stdin are
// worker-only inputs and never leave ClaimedJob.
const claimedColumns = jobColumns + `, stdin`

// ClaimJobs leases up to limit queued jobs to workerID for ttl. SKIP LOCKED
// makes concurrent claims disjoint: each queued row is handed to one worker.
// Rows whose next_run_at is in the future (a requeued job in backoff) are
// skipped until they are due.
func (s *Store) ClaimJobs(ctx context.Context, workerID string, limit int, ttl time.Duration) ([]ClaimedJob, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		with picked as (
			select id as picked_id from jobs
			where status = 'queued' and attempts < max_attempts
			  and next_run_at <= now()
			order by next_run_at, created_at, id
			for update skip locked
			limit $1
		)
		update jobs j
		set status = 'leased',
		    attempts = j.attempts + 1,
		    worker_id = $2,
		    lease_expires_at = now() + make_interval(secs => $3::double precision)
		from picked
		where j.id = picked.picked_id
		returning `+claimedColumns,
		limit, workerID, ttl.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim jobs: %w", err)
	}
	defer rows.Close()

	var claimed []ClaimedJob
	for rows.Next() {
		job, err := scanClaimed(rows)
		if err != nil {
			return nil, fmt.Errorf("scan claimed job: %w", err)
		}
		claimed = append(claimed, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim jobs: %w", err)
	}
	return claimed, nil
}

// MarkRunning moves a leased attempt into running before the container starts.
func (s *Store) MarkRunning(ctx context.Context, jobID, workerID string, attempt int) error {
	tag, err := s.pool.Exec(ctx, `
		update jobs
		set status = 'running', started_at = now()
		where id = $1::uuid and worker_id = $2 and attempts = $3
		  and status = 'leased' and lease_expires_at > now()`, jobID, workerID, attempt)
	if err != nil {
		return fmt.Errorf("mark job running: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Heartbeat extends a lease only while it is still active. An expired lease can
// never be revived; the worker must abandon the attempt.
func (s *Store) Heartbeat(ctx context.Context, jobID, workerID string, attempt int, ttl time.Duration) error {
	tag, err := s.pool.Exec(ctx, `
		update jobs
		set lease_expires_at = now() + make_interval(secs => $4::double precision)
		where id = $1::uuid and worker_id = $2 and attempts = $3
		  and status in ('leased','running')
		  and lease_expires_at > now()`, jobID, workerID, attempt, ttl.Seconds())
	if err != nil {
		return fmt.Errorf("heartbeat job: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// validateCompletion rejects field combinations that cannot satisfy the jobs
// table invariants, so an invalid Completion fails clearly before SQL instead
// of surfacing as a PostgreSQL constraint violation.
func validateCompletion(c Completion) error {
	if !ids.ValidUUID(c.JobID) {
		return ErrNotFound
	}
	if c.WorkerID == "" || c.Attempt < 1 {
		return ErrNotFound
	}
	if c.LogBytes != nil && *c.LogBytes < 0 {
		return errors.New("invalid completion: log_bytes must be non-negative")
	}
	switch c.Status {
	case "succeeded":
		if c.ExitCode == nil {
			return errors.New("invalid completion: succeeded requires exit_code")
		}
		if c.FailureReason != nil {
			return errors.New("invalid completion: succeeded forbids failure_reason")
		}
	case "failed":
		if c.FailureReason == nil {
			return errors.New("invalid completion: failed requires failure_reason")
		}
		switch *c.FailureReason {
		case "lease_exhausted", "oom_killed", "timed_out", "nonzero_exit", "sandbox_error":
		default:
			return fmt.Errorf("invalid completion: unknown failure_reason %q", *c.FailureReason)
		}
		if *c.FailureReason == "nonzero_exit" {
			if c.ExitCode == nil {
				return errors.New("invalid completion: nonzero_exit requires exit_code")
			}
		} else if c.ExitCode != nil {
			return fmt.Errorf("invalid completion: %s forbids exit_code", *c.FailureReason)
		}
	default:
		return fmt.Errorf("invalid completion: status %q is not terminal", c.Status)
	}
	return nil
}

// CompleteJob writes the terminal state for one attempt. It guards on
// id+worker+attempt+status only, deliberately not on the lease clock: a worker
// that finished just as its lease lapsed may still record the result, and a
// reclaim that won the race excludes the row by status instead.
func (s *Store) CompleteJob(ctx context.Context, c Completion) error {
	if err := validateCompletion(c); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		update jobs
		set status = $4,
		    exit_code = $5,
		    failure_reason = $6,
		    log_object_key = $7,
		    log_bytes = $8,
		    log_truncated = $9,
		    finished_at = now(),
		    lease_expires_at = null
		where id = $1::uuid and worker_id = $2 and attempts = $3
		  and status in ('leased','running')`,
		c.JobID, c.WorkerID, c.Attempt, c.Status, c.ExitCode,
		c.FailureReason, c.LogObjectKey, c.LogBytes, c.LogTruncated)
	if err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ReclaimExpired handles every expired active lease in one statement. A job
// with attempts left returns to queued, clears its lease owner, and is held
// until next_run_at via a jittered exponential backoff (2^attempts seconds,
// capped at 60s, ±10%) so a poison job cannot hot-loop; a job at its attempt
// budget becomes failed/lease_exhausted and keeps its final owner.
func (s *Store) ReclaimExpired(ctx context.Context) ([]ReclaimResult, error) {
	rows, err := s.pool.Query(ctx, `
		update jobs
		set status = case when attempts >= max_attempts then 'failed' else 'queued' end,
		    failure_reason = case when attempts >= max_attempts then 'lease_exhausted' end,
		    finished_at = case when attempts >= max_attempts then now() end,
		    lease_expires_at = null,
		    worker_id = case when attempts >= max_attempts then worker_id end,
		    started_at = case when attempts >= max_attempts then started_at end,
		    log_object_key = case when attempts >= max_attempts then log_object_key end,
		    log_bytes = case when attempts >= max_attempts then log_bytes end,
		    log_truncated = case when attempts >= max_attempts then log_truncated else false end,
		    next_run_at = case when attempts >= max_attempts then next_run_at
		        else now() + make_interval(secs =>
		            least(60, power(2, attempts)) * (0.9 + random() * 0.2))
		    end
		where status in ('leased','running') and lease_expires_at < now()
		returning id::text,
		          case when attempts >= max_attempts then 'exhausted' else 'requeued' end`)
	if err != nil {
		return nil, fmt.Errorf("reclaim expired leases: %w", err)
	}
	defer rows.Close()

	var results []ReclaimResult
	for rows.Next() {
		var result ReclaimResult
		if err := rows.Scan(&result.JobID, &result.Outcome); err != nil {
			return nil, fmt.Errorf("scan reclaimed lease: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reclaim expired leases: %w", err)
	}
	return results, nil
}

func scanClaimed(row pgx.Row) (ClaimedJob, error) {
	var stdin *string
	job, env, err := scanJobWith(row, &stdin)
	if err != nil {
		return ClaimedJob{}, err
	}
	var stdinBytes []byte
	if stdin != nil {
		stdinBytes = []byte(*stdin)
	}
	return ClaimedJob{Job: job, Env: env, Stdin: stdinBytes}, nil
}
