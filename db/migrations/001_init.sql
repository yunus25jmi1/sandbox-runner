-- 001_init.sql — initial schema for sandbox-runner.
-- The migration runner applies each file inside exactly one transaction.
-- Do not add BEGIN/COMMIT here.
-- Manual apply: psql -1 -v ON_ERROR_STOP=1 -f db/migrations/001_init.sql

CREATE TABLE tenants (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name       text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT tenants_name_len CHECK (char_length(name) BETWEEN 1 AND 64)
);

CREATE TABLE api_keys (
    key_hash   bytea PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    label      text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    CONSTRAINT api_keys_hash_len CHECK (octet_length(key_hash) = 32)
);

CREATE INDEX api_keys_active_tenant_idx
    ON api_keys (tenant_id)
    WHERE revoked_at IS NULL;

CREATE TABLE jobs (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    idempotency_key  text NOT NULL,
    payload_hash     bytea NOT NULL,
    status           text NOT NULL DEFAULT 'queued',
    image_ref        text NOT NULL,
    argv             text[] NOT NULL DEFAULT '{}',
    env              jsonb NOT NULL DEFAULT '{}'::jsonb,
    stdin            text,
    timeout_seconds  integer NOT NULL DEFAULT 300,
    cpu_millis       integer NOT NULL DEFAULT 500,
    memory_mb        integer NOT NULL DEFAULT 512,
    pids_limit       integer NOT NULL DEFAULT 128,
    attempts         smallint NOT NULL DEFAULT 0,
    max_attempts     smallint NOT NULL DEFAULT 2,
    worker_id        text,
    lease_expires_at timestamptz,
    exit_code        integer,
    failure_reason   text,
    log_object_key   text,
    log_bytes        bigint,
    log_truncated    boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    finished_at      timestamptz,

    CONSTRAINT jobs_idempotency_unique UNIQUE (tenant_id, idempotency_key),

    CONSTRAINT jobs_idempotency_key_len CHECK (char_length(idempotency_key) BETWEEN 1 AND 128),
    CONSTRAINT jobs_payload_hash_len CHECK (octet_length(payload_hash) = 32),
    CONSTRAINT jobs_status_valid CHECK (status IN ('queued','leased','running','succeeded','failed')),
    CONSTRAINT jobs_image_digest CHECK (image_ref ~ '^[^[:space:]@]+@sha256:[0-9a-f]{64}$'),
    CONSTRAINT jobs_argv_len CHECK (cardinality(argv) <= 64),
    CONSTRAINT jobs_env_object CHECK (jsonb_typeof(env) = 'object'),
    CONSTRAINT jobs_stdin_len CHECK (stdin IS NULL OR octet_length(stdin) <= 65536),
    CONSTRAINT jobs_timeout_bounds CHECK (timeout_seconds BETWEEN 1 AND 3600),
    CONSTRAINT jobs_cpu_bounds CHECK (cpu_millis BETWEEN 100 AND 2000),
    CONSTRAINT jobs_memory_bounds CHECK (memory_mb BETWEEN 64 AND 3072),
    CONSTRAINT jobs_pids_bounds CHECK (pids_limit BETWEEN 16 AND 512),
    CONSTRAINT jobs_attempts_bounds CHECK (
        attempts BETWEEN 0 AND 5
        AND max_attempts BETWEEN 1 AND 5
        AND attempts <= max_attempts
    ),
    CONSTRAINT jobs_queued_has_attempts CHECK (status <> 'queued' OR attempts < max_attempts),
    CONSTRAINT jobs_lease_iff_active CHECK (
        (status IN ('leased','running')) = (lease_expires_at IS NOT NULL)
    ),
    CONSTRAINT jobs_worker_claimed CHECK ((status = 'queued') = (worker_id IS NULL)),
    CONSTRAINT jobs_terminal_finished CHECK (
        (status IN ('succeeded','failed')) = (finished_at IS NOT NULL)
    ),
    CONSTRAINT jobs_success_exit CHECK (status <> 'succeeded' OR exit_code IS NOT NULL),
    CONSTRAINT jobs_success_started CHECK (status <> 'succeeded' OR started_at IS NOT NULL),
    CONSTRAINT jobs_exit_terminal CHECK (status IN ('succeeded','failed') OR exit_code IS NULL),
    CONSTRAINT jobs_running_started CHECK (status <> 'running' OR started_at IS NOT NULL),
    CONSTRAINT jobs_leased_not_started CHECK (status <> 'leased' OR started_at IS NULL),
    CONSTRAINT jobs_failed_reason CHECK ((status = 'failed') = (failure_reason IS NOT NULL)),
    CONSTRAINT jobs_failure_reason_valid CHECK (
        failure_reason IS NULL
        OR failure_reason IN ('lease_exhausted','oom_killed','timed_out','nonzero_exit','sandbox_error')
    ),
    CONSTRAINT jobs_log_bytes_nonneg CHECK (log_bytes IS NULL OR log_bytes >= 0)
);

-- Queue order: oldest first. Only queued rows are indexed.
CREATE INDEX jobs_claim_idx
    ON jobs (created_at, id)
    WHERE status = 'queued';

-- Reclaim scan.
CREATE INDEX jobs_lease_expiry_idx
    ON jobs (lease_expires_at)
    WHERE status IN ('leased','running');

CREATE FUNCTION jobs_set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;

CREATE TRIGGER jobs_set_updated_at_trg
    BEFORE UPDATE ON jobs
    FOR EACH ROW
    EXECUTE FUNCTION jobs_set_updated_at();
