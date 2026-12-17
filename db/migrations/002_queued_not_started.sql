-- Keep queued jobs from carrying a stale started_at after a requeue.
ALTER TABLE jobs
    ADD CONSTRAINT jobs_queued_not_started CHECK (status <> 'queued' OR started_at IS NULL);
