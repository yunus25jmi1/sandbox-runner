package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"
)

// SubmitParams is the normalized job spec after API validation and defaulting.
type SubmitParams struct {
	TenantID       string
	IdempotencyKey string
	PayloadHash    [32]byte
	Image          string
	Argv           []string
	Env            map[string]string
	Stdin          []byte
	TimeoutSeconds int
	CPUMillis      int
	MemoryMB       int
	PIDsLimit      int
	MaxAttempts    int
}

// jobColumns is shared by insert-returning and select so both scan identically.
const jobColumns = `
	id::text, tenant_id::text, status, image_ref, argv, env::text,
	stdin is not null, timeout_seconds, cpu_millis, memory_mb, pids_limit,
	attempts, max_attempts, exit_code, failure_reason, log_object_key,
	log_bytes, log_truncated, created_at, started_at, finished_at, lease_expires_at`

// SubmitJob inserts a queued job, or returns the existing job when the tenant
// reuses an idempotency key with the same payload hash. The unique constraint
// on (tenant_id, idempotency_key) decides concurrent identical inserts.
func (s *Store) SubmitJob(ctx context.Context, p SubmitParams) (Job, bool, error) {
	env := p.Env
	if env == nil {
		env = map[string]string{}
	}
	envJSON, err := json.Marshal(env)
	if err != nil {
		return Job{}, false, fmt.Errorf("encode job env: %w", err)
	}
	argv := p.Argv
	if argv == nil {
		argv = []string{}
	}
	var stdin *string
	if p.Stdin != nil {
		value := string(p.Stdin)
		stdin = &value
	}

	job, err := scanJob(s.pool.QueryRow(ctx, `
		insert into jobs (tenant_id, idempotency_key, payload_hash, image_ref, argv,
		                  env, stdin, timeout_seconds, cpu_millis, memory_mb,
		                  pids_limit, max_attempts)
		values ($1::uuid, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11, $12)
		on conflict (tenant_id, idempotency_key) do nothing
		returning `+jobColumns,
		p.TenantID, p.IdempotencyKey, p.PayloadHash[:], p.Image, argv,
		string(envJSON), stdin, p.TimeoutSeconds, p.CPUMillis, p.MemoryMB,
		p.PIDsLimit, p.MaxAttempts))
	if err == nil {
		return job, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, fmt.Errorf("insert job: %w", err)
	}

	// The conflict was with an existing row; payload_hash is immutable, so a
	// mismatch is a client error and a match replays the original job.
	var existingHash []byte
	err = s.pool.QueryRow(ctx, `
		select payload_hash from jobs
		where tenant_id = $1::uuid and idempotency_key = $2`,
		p.TenantID, p.IdempotencyKey).Scan(&existingHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, fmt.Errorf("insert job: conflicting row not found")
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("load conflicting job: %w", err)
	}
	if !bytes.Equal(existingHash, p.PayloadHash[:]) {
		return Job{}, false, ErrIdempotencyConflict
	}

	job, err = scanJob(s.pool.QueryRow(ctx, `
		select `+jobColumns+`
		from jobs
		where tenant_id = $1::uuid and idempotency_key = $2`,
		p.TenantID, p.IdempotencyKey))
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, ErrNotFound
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("load idempotent job: %w", err)
	}
	return job, false, nil
}

// GetJob returns a job scoped to its tenant. Malformed IDs are rejected before
// any SQL runs so they can never reach a uuid cast.
func (s *Store) GetJob(ctx context.Context, tenantID, jobID string) (Job, error) {
	if !validUUID(tenantID) || !validUUID(jobID) {
		return Job{}, ErrNotFound
	}
	job, err := scanJob(s.pool.QueryRow(ctx, `
		select `+jobColumns+`
		from jobs
		where tenant_id = $1::uuid and id = $2::uuid`, tenantID, jobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("select job: %w", err)
	}
	return job, nil
}

// GetJobByID returns a job by ID without tenant scoping. It exists for the
// worker's container sweep, which only has the job ID from a container label.
// Malformed IDs are rejected before any SQL runs so they can never reach a uuid
// cast.
func (s *Store) GetJobByID(ctx context.Context, jobID string) (Job, error) {
	if !validUUID(jobID) {
		return Job{}, ErrNotFound
	}
	job, err := scanJob(s.pool.QueryRow(ctx, `
		select `+jobColumns+`
		from jobs
		where id = $1::uuid`, jobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, fmt.Errorf("select job by id: %w", err)
	}
	return job, nil
}

func scanJob(row pgx.Row) (Job, error) {
	job, _, err := scanJobWith(row)
	return job, err
}

// scanJobWith scans jobColumns and returns the decoded env values as well; the
// extra destinations are appended after the shared column list.
func scanJobWith(row pgx.Row, extra ...any) (Job, map[string]string, error) {
	var (
		job     Job
		envJSON string
	)
	dest := []any{
		&job.ID, &job.TenantID, &job.Status, &job.Image, &job.Argv,
		&envJSON, &job.HasStdin, &job.TimeoutSeconds, &job.CPUMillis,
		&job.MemoryMB, &job.PIDsLimit, &job.Attempts, &job.MaxAttempts,
		&job.ExitCode, &job.FailureReason, &job.LogObjectKey, &job.LogBytes,
		&job.LogTruncated, &job.CreatedAt, &job.StartedAt, &job.FinishedAt,
		&job.LeaseExpiresAt,
	}
	dest = append(dest, extra...)
	if err := row.Scan(dest...); err != nil {
		return Job{}, nil, err
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(envJSON), &env); err != nil {
		return Job{}, nil, fmt.Errorf("decode job env: %w", err)
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	job.EnvKeys = keys
	return job, env, nil
}

// validUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID.
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}
