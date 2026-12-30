-- 001_lifecycle.sql — re-runnable proof of the job lifecycle against the real schema.
--
-- Everything happens inside one transaction that ends with ROLLBACK, so running this
-- against the dev database leaves no tenants, keys, or jobs behind. Run it with
-- ON_ERROR_STOP=1; the first failed assertion aborts psql and the open transaction is
-- rolled back when the connection closes.
--
-- Run: make db-check

\set ON_ERROR_STOP on

BEGIN;

-- Throwaway tenant and key. The fixed UUID is safe because the transaction rolls back.
INSERT INTO tenants (id, name)
VALUES ('00000000-0000-0000-0000-0000000000aa', 'm0-validation');

INSERT INTO api_keys (key_hash, tenant_id, label)
VALUES (decode(repeat('ab', 32), 'hex'),
        '00000000-0000-0000-0000-0000000000aa', 'm0-validation');

-- Job 1: claim -> running -> succeeded.
INSERT INTO jobs (tenant_id, idempotency_key, payload_hash, image_ref, argv)
VALUES ('00000000-0000-0000-0000-0000000000aa', 'job-1',
        sha256(convert_to('{"n":1}', 'UTF8')),
        'alpine@sha256:' || repeat('a', 64), ARRAY['sh','-c','true']);

WITH picked AS (
    SELECT id FROM jobs
    WHERE status = 'queued' AND attempts < max_attempts
      AND next_run_at <= now()
    ORDER BY next_run_at, created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE jobs j
SET status = 'leased', attempts = j.attempts + 1, worker_id = 'w1',
    lease_expires_at = now() + interval '60 seconds', updated_at = now()
FROM picked
WHERE j.id = picked.id;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-1'
          AND status = 'leased' AND attempts = 1 AND worker_id = 'w1'
          AND lease_expires_at IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'claim did not produce a leased attempt-1 job';
    END IF;
END $$;

UPDATE jobs
SET status = 'running', started_at = now(),
    lease_expires_at = now() + interval '60 seconds'
WHERE idempotency_key = 'job-1' AND status = 'leased' AND worker_id = 'w1' AND attempts = 1;

UPDATE jobs
SET status = 'succeeded', exit_code = 0, finished_at = now(),
    lease_expires_at = NULL,
    log_object_key = 'logs/00000000-0000-0000-0000-0000000000aa/job-1.log',
    log_bytes = 0
WHERE idempotency_key = 'job-1' AND status = 'running' AND worker_id = 'w1' AND attempts = 1;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-1'
          AND status = 'succeeded' AND exit_code = 0 AND lease_expires_at IS NULL
          AND finished_at IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'completion did not produce a terminal success';
    END IF;
END $$;

-- Replaying a completion must affect zero rows (stale-leader guard).
DO $$
DECLARE n integer;
BEGIN
    UPDATE jobs SET status = 'failed', failure_reason = 'sandbox_error', finished_at = now()
    WHERE status IN ('leased','running') AND worker_id = 'w1' AND attempts = 1;
    GET DIAGNOSTICS n = ROW_COUNT;
    IF n <> 0 THEN RAISE EXCEPTION 'stale completion guard failed: % rows updated', n; END IF;
END $$;

-- Job 2: claim -> running -> expire -> requeue -> claim -> expire -> lease_exhausted.
INSERT INTO jobs (tenant_id, idempotency_key, payload_hash, image_ref, max_attempts)
VALUES ('00000000-0000-0000-0000-0000000000aa', 'job-2',
        sha256(convert_to('{"n":2}', 'UTF8')),
        'alpine@sha256:' || repeat('b', 64), 2);

WITH picked AS (
    SELECT id FROM jobs
    WHERE status = 'queued' AND attempts < max_attempts
      AND next_run_at <= now()
    ORDER BY next_run_at, created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE jobs j
SET status = 'leased', attempts = j.attempts + 1, worker_id = 'w1',
    lease_expires_at = now() + interval '60 seconds', updated_at = now()
FROM picked
WHERE j.id = picked.id;

UPDATE jobs SET status = 'running', started_at = now()
WHERE idempotency_key = 'job-2' AND status = 'leased' AND worker_id = 'w1' AND attempts = 1;

UPDATE jobs SET lease_expires_at = now() - interval '1 second'
WHERE idempotency_key = 'job-2';

UPDATE jobs
SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
    failure_reason = CASE WHEN attempts >= max_attempts THEN 'lease_exhausted' END,
    finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
    lease_expires_at = NULL,
    worker_id = CASE WHEN attempts >= max_attempts THEN worker_id END,
    started_at = CASE WHEN attempts >= max_attempts THEN started_at END,
    next_run_at = CASE WHEN attempts >= max_attempts THEN next_run_at
        ELSE now() + make_interval(secs =>
            least(60, power(2, attempts)) * (0.9 + random() * 0.2))
    END,
    updated_at = now()
WHERE idempotency_key = 'job-2'
  AND status IN ('leased','running') AND lease_expires_at < now();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-2'
          AND status = 'queued' AND attempts = 1 AND worker_id IS NULL
          AND started_at IS NULL AND lease_expires_at IS NULL
          AND failure_reason IS NULL AND finished_at IS NULL
    ) THEN
        RAISE EXCEPTION 'first expiry did not requeue an attempt-1 job';
    END IF;
END $$;

-- The requeued job is in backoff: its next_run_at is in the future.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-2' AND next_run_at > now()
    ) THEN
        RAISE EXCEPTION 'requeued job was not given a future next_run_at';
    END IF;
END $$;

-- Simulate the backoff elapsing so the second attempt is due.
UPDATE jobs SET next_run_at = now() - interval '1 second'
WHERE idempotency_key = 'job-2';

WITH picked AS (
    SELECT id FROM jobs
    WHERE status = 'queued' AND attempts < max_attempts
      AND next_run_at <= now()
    ORDER BY next_run_at, created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE jobs j
SET status = 'leased', attempts = j.attempts + 1, worker_id = 'w2',
    lease_expires_at = now() + interval '60 seconds', updated_at = now()
FROM picked
WHERE j.id = picked.id;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-2'
          AND status = 'leased' AND attempts = 2 AND worker_id = 'w2'
    ) THEN
        RAISE EXCEPTION 'second claim did not produce an attempt-2 lease';
    END IF;
END $$;

UPDATE jobs SET status = 'running', started_at = now()
WHERE idempotency_key = 'job-2' AND status = 'leased' AND worker_id = 'w2' AND attempts = 2;

UPDATE jobs SET lease_expires_at = now() - interval '1 second'
WHERE idempotency_key = 'job-2';

UPDATE jobs
SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END,
    failure_reason = CASE WHEN attempts >= max_attempts THEN 'lease_exhausted' END,
    finished_at = CASE WHEN attempts >= max_attempts THEN now() END,
    lease_expires_at = NULL,
    worker_id = CASE WHEN attempts >= max_attempts THEN worker_id END,
    started_at = CASE WHEN attempts >= max_attempts THEN started_at END,
    next_run_at = CASE WHEN attempts >= max_attempts THEN next_run_at
        ELSE now() + make_interval(secs =>
            least(60, power(2, attempts)) * (0.9 + random() * 0.2))
    END,
    updated_at = now()
WHERE idempotency_key = 'job-2'
  AND status IN ('leased','running') AND lease_expires_at < now();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM jobs
        WHERE idempotency_key = 'job-2'
          AND status = 'failed' AND attempts = 2
          AND failure_reason = 'lease_exhausted'
          AND finished_at IS NOT NULL AND lease_expires_at IS NULL
    ) THEN
        RAISE EXCEPTION 'second expiry did not exhaust the lease';
    END IF;
END $$;

-- Idempotent replay is representable without violating constraints.
DO $$
DECLARE n integer;
BEGIN
    INSERT INTO jobs (tenant_id, idempotency_key, payload_hash, image_ref)
    VALUES ('00000000-0000-0000-0000-0000000000aa', 'job-1',
            sha256(convert_to('{"n":1}', 'UTF8')), 'alpine@sha256:' || repeat('a', 64))
    ON CONFLICT (tenant_id, idempotency_key) DO NOTHING;
    GET DIAGNOSTICS n = ROW_COUNT;
    IF n <> 0 THEN RAISE EXCEPTION 'idempotent replay inserted a duplicate'; END IF;
END $$;

SELECT idempotency_key, status, attempts, worker_id, failure_reason, exit_code,
       (lease_expires_at IS NULL) AS lease_cleared
FROM jobs ORDER BY created_at;

ROLLBACK;
