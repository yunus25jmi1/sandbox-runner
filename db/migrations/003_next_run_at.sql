-- Retry backoff: a queued job becomes claimable at next_run_at. Reclaimed jobs
-- set it to now() plus a jittered exponential backoff; new submissions default
-- to now() so first attempts are unaffected.
ALTER TABLE jobs
    ADD COLUMN next_run_at timestamptz NOT NULL DEFAULT now();

DROP INDEX jobs_claim_idx;

-- Queue order: due jobs first, then oldest. Only queued rows are indexed.
CREATE INDEX jobs_claim_idx
    ON jobs (next_run_at, created_at, id)
    WHERE status = 'queued';
