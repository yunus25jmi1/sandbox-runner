# sandbox-runner — Project Context, Architecture, and Work Status

> Snapshot date: 2026-12-21 · Branch: `main` · Last commit: `ffb77d4` (M2-T6 docs)
> Source of truth for behavior: [`docs/spec.md`](spec.md). Source of truth for work
> breakdown: [`docs/plan.md`](plan.md). Evidence log: [`docs/verification.md`](verification.md).
> M2-T6 review: [`docs/reviews/m2-production-paranoia.md`](reviews/m2-production-paranoia.md).

This document is the one-page orientation for the project: what it is, how a request
moves through it, what exists today, what has been proven, and what remains.

---

## 1. Context

**sandbox-runner** is a distributed, sandboxed job-execution service. A client submits a
containerized command (image, argv, env, stdin, resource limits, timeout) over HTTP; the
service durably queues it in PostgreSQL and a pool of workers executes it inside a
gVisor-sandboxed container with a strict isolation contract. The design target is **OCI Always Free
infrastructure**: one AMD API VM, two ARM worker VMs, a 10 Mbps load balancer, and
PostgreSQL on ARM-1.

**Status at a glance**

| Milestone | Scope | State |
| --- | --- | --- |
| M1 — API + PostgreSQL lease queue (local) | store, API, rate limit, metrics, seed | **done** — M1-T1…M1-T6 committed; gate green; post-gate audit fixes committed (`5f04514`) |
| M2 — Docker sandbox + failure proofs (local) | sandbox runner, worker loop, object storage, SIGKILL/OOM proofs, review | **done** — M2-T1…M2-T6 committed; M2-T6 gate green; review in [`docs/reviews/m2-production-paranoia.md`](reviews/m2-production-paranoia.md) (21 `pass`, 1 `fixed in 973a412`, 1 `accepted risk` deferred to M3-T4, 0 open `fail`) |
| M3 — OCI Terraform + benchmark | network, compute, LB/TLS, deploy, failover, k6, gVisor `runsc` | **in progress** — M3-T0 decisions settled and M3-T1…M3-T5 validated locally (no credentials, no apply); the self-hosted two-node cluster ran failover, `runsc` evidence, the 1,000-iteration k6 benchmark (154/1000 at 8 rps, 0.63 jobs/s) and the `WORKER_CONCURRENCY` 1/2/4/8 sweep (knee 4/node, ~0.68 jobs/s); OCI ARM apply/run remains unrun |
| M4 — Architecture doc + optional eval client | `docs/architecture.md`, `cmd/eval` | **done** — M4-T0 `BenchmarkClaimJobs` recorded in `docs/verification.md` (~5,399 claims/s single worker, ~17,618 claims/s 8 workers); M4-T1 [`docs/architecture.md`](architecture.md); M4-T2 `internal/wiro` + `cmd/eval` |

**Guiding constraints**

- Postgres is the source of truth; execution is **at-least-once**, never exactly-once.
- No Redis, Kafka, ORM, or speculative abstractions. Go 1.27 + chi + pgx/v5 + Docker
  Engine API (gVisor `runsc` runtime) + minio-go + Prometheus client.
- One task at a time, each ending at a verification gate recorded in
  `docs/verification.md`; stop after the gate.
- OCI apply is gated on explicit human approval (billable if out of free tier).

---

## 2. Architecture

### 2.1 Local topology (M1–M2, current)

```text
                         ┌─────────────────────────────────────┐
   client ──HTTP────────▶│ cmd/api (chi)                       │
                         │ metrics → RequestID → Recoverer     │
                         │ → requestLog → auth → rate limit    │
                         │ /healthz, /v1/jobs*, /v1/jobs/{id}  │
                         │ private metrics listener (:9090)    │
                         └───────┬────────────────────┬────────┘
                                 │ pgx/v5             │ PresignGet (S3)
                         ┌───────▼────────┐   ┌───────▼──────────────────┐
                         │ PostgreSQL 17  │   │ S3-compatible object     │
                         │ (compose)      │   │ store: MinIO (dev-only)  │
                         │ tenants,       │   │ bucket sandbox-logs      │
                         │ api_keys, jobs │   └───────▲──────────────────┘
                         └───────▲────────┘           │ PutLog (worker)
                                 │ claim/heartbeat/   │
                                 │ complete/reclaim   │
                         ┌───────┴────────────────────┴────────┐
                         │ cmd/worker (internal/worker)        │
                         │ poll → sweep → Run → upload →       │
                         │ CompleteJob; private metrics (:9091)│
                         └───────────────┬─────────────────────┘
                                         │ Docker Engine API
                                         │ (10s bound per call)
                         ┌───────────────▼─────────────────────┐
                         │ gVisor-sandboxed container (runsc)  │
                         │ --network=none, read-only rootfs,   │
                         │ cap-drop ALL, non-root 65534:65534… │
                         └─────────────────────────────────────┘
```

Local dependencies come from `docker-compose.yml`: PostgreSQL 17 (`postgres:17-alpine`)
and a **dev-only** MinIO (`bitnamilegacy/minio:2025.7.23-debian-12-r5`) plus a one-shot
`createbuckets` service that runs `mc mb --ignore-existing local/sandbox-logs`. Upstream
`minio/minio` and `minio/mc` images were withdrawn in September 2026; the Bitnami mirror
carries the same MinIO release and `mc` in one image. `S3_ENDPOINT` semantics are
unchanged; production M3 targets OCI Object Storage.

### 2.2 OCI topology (M3, planned)

```text
                    Internet
                       │ 80/443
             ┌─────────▼──────────┐
             │ Flexible LB 10 Mbps│  public subnet 10.0.1.0/24
             │ TLS, /healthz      │
             └─────────┬──────────┘
                       │ 8080
             ┌─────────▼──────────┐   private subnet 10.0.2.0/24
             │ API VM (AMD micro) │
             └─────────┬──────────┘
                       │ 5432
   ┌───────────────────▼────────────────────┐
   │ ARM-1: PostgreSQL 17 + worker          │
   │ ARM-2: worker                          │
   └────────────────────────────────────────┘
        Object Storage (logs, artifacts, state) via Service Gateway
        OCI Bastion (STANDARD) for operator SSH; no public IPs on private nodes
```

Boot volumes: 47 GB per VM, **141 GB total**, under the 200 GB Always Free cap. Worker
concurrency defaults to `1`; the recorded sweep on the self-hosted two-node cluster puts
the knee at `WORKER_CONCURRENCY=4` per node (~0.68 jobs/s pooled on 2-core non-KVM
hosts) and recommends keeping 4 (`docs/verification.md`).

### 2.3 Components and repository layout

| Path | Responsibility | State |
| --- | --- | --- |
| `cmd/api` | HTTP edge; dual listeners (API + private metrics), graceful shutdown | done |
| `cmd/migrate` | applies embedded migrations; uses `config.DatabaseURL()` only, JSON `slog` | done |
| `cmd/worker` | claim → sweep → run → heartbeat → upload → complete loop; private metrics listener | done (M2-T2) |
| `internal/api` | routing, auth, validation, idempotency, rate limit, metrics, error envelope, presigned log redirect | done (M1-T4/T5, M2-T3) |
| `internal/store` | **all SQL**; pool, tenants/API keys, submit/get, claim/heartbeat/mark-running/complete/reclaim | done |
| `internal/sandbox` | gVisor/Docker isolation config, runner, log capture/demux, `Sweep` | done (M2-T1, deadlines M2-T6); `runsc` runtime in M3-T5b |
| `internal/worker` | claim loop, execution, heartbeat, reclaim, three sweep modes, worker metrics | done (M2-T2) |
| `internal/objstore` | S3-compatible `PutLog` / `PresignGet` (minio-go, path-style) | done (M2-T3) |
| `internal/config` | env loading; `Load()` (API), `LoadWorker()`, `DatabaseURL()`, shared S3 config | done |
| `internal/ids` | single canonical lowercase UUID validator shared by API and store | done (M1 fixes) |
| `internal/testutil` | test-only DB fixtures: `NewDB`, `ScratchDatabase`, `SeedTenant`, `SeedJobs`, `RevokeAPIKey` | done |
| `db/migrations` | embedded schema (`db/embed.go`): `001_init.sql`, `002_queued_not_started.sql` | done |
| `db/validation/001_lifecycle.sql` | re-runnable lifecycle proof (`make db-check`) | done |
| `db/seed_dev.sql` | idempotent dev tenant (`00000000-0000-0000-0000-000000000001`) and key (`dev-key-change-me`) | done |
| `tests/integration` | build-tagged failure-injection proofs (SIGKILL, OOM, fork bomb, concurrent healthy job) | done (M2-T4/T5) |
| `docker-compose.yml` | PostgreSQL 17 + dev-only MinIO + `createbuckets` | done (M2-T3) |
| `Makefile` | `up`, `down`, `reset`, `migrate`, `seed`, `db-check`, `build`, `test`, `lint`, `integration`, `tf-validate`, `bench` | done through M2 |
| `infra/oci` | Terraform | M3 |
| `bench/k6` | load test | M3-T6 |
| `scripts/` | `deploy.sh`, `failover.sh`, `seed.sh` | M3-T4/T6 |
| `docs/architecture.md`, `cmd/eval` | architecture doc, optional Wiro eval client | M4-T1/T2 |

### 2.4 Data model (`db/migrations/001_init.sql` + `002_queued_not_started.sql`)

| Table | Purpose | Key constraints / indexes |
| --- | --- | --- |
| `tenants` | tenant identity | name length 1–64 |
| `api_keys` | bearer-token hashes → tenant | `key_hash` is the 32-byte primary key; `label` is optional metadata; partial index on `tenant_id WHERE revoked_at IS NULL`; key material itself is never stored |
| `jobs` | durable queue + lifecycle record | digest-pinned image check; bounds on argv/env/stdin/timeout/cpu/memory/pids/attempts; status ∈ `queued,leased,running,succeeded,failed`; lease columns set iff active; worker set iff non-queued; terminal rows finished; failure_reason iff failed; success requires exit+started; `leased` and `queued` have `started_at IS NULL`; `running` requires `started_at IS NOT NULL`; `log_bytes >= 0` |
| `schema_migrations` | applied migration ledger | migration runner writes it under an advisory lock, one transaction per migration |

Indexes that carry the design:

- `jobs_claim_idx` — `(created_at, id) WHERE status = 'queued'`; supports the
  `FOR UPDATE SKIP LOCKED` claim ordering.
- `jobs_lease_expiry_idx` — `(lease_expires_at) WHERE status IN ('leased','running')`;
  supports reclaim of expired leases.
- `jobs_idempotency_unique` — `UNIQUE (tenant_id, idempotency_key)`; idempotency is scoped
  per tenant and the stored `payload_hash` distinguishes a replay from a conflicting body.
- `api_keys_active_tenant_idx` — partial index for active key lookup.

Migration `002_queued_not_started.sql` adds
`jobs_queued_not_started CHECK (status <> 'queued' OR started_at IS NULL)` after the M1
gate; `001_init.sql` was not edited post-gate. `001_init.sql` already carries
`jobs_leased_not_started`, `jobs_running_started`, and `jobs_success_started`.

The database is the arbiter: every state transition is a guarded `UPDATE`/CTE, so a
crashed or partitioned worker cannot silently double-complete a job.

---

## 3. Application flow

### 3.1 Request pipeline

```text
request
  → metricsMiddleware (records method, chi route pattern, status; deferred)
  → RequestID → Recoverer → requestLog (method, route, status, duration_ms, request_id)
  → GET /healthz (no auth; 2s Ping → 200 {"status":"ok"} or 503 {"status":"unavailable"})
  → group: requireAuth (Bearer key → sha256 → api_keys lookup → tenant in context)
      → POST /v1/jobs: rateLimit (per-tenant token bucket) → submitJob
      → GET  /v1/jobs/{id}: getJob
      → GET  /v1/jobs/{id}/logs: getJobLogs (302 presigned Location, or 409 logs_not_ready)
```

Middleware order matters: the limiter runs **after** auth so the tenant is known, and
only on `POST /v1/jobs`; GETs and `/healthz` are never limited. Metrics are registered
globally so even 401/404/429 responses are counted.

The public router never exposes `/metrics`; it is served only on `METRICS_ADDR`
(default `127.0.0.1:9090`). The worker exposes its own registry on `WORKER_METRICS_ADDR`
(default `127.0.0.1:9091`). Each `Server` / `Worker` owns a private Prometheus registry, so tests
and multiple instances cannot see each other's counters. Both metrics listeners default
to loopback (`127.0.0.1:9090`, `127.0.0.1:9091`).

### 3.2 Submission (`POST /v1/jobs`)

| Step | Behavior |
| --- | --- |
| 1 | Require `Authorization: Bearer <key>` and `Idempotency-Key` (1–128 printable ASCII, else 422). |
| 2 | Enforce `Content-Type: application/json` (else 415) and a 128 KiB body cap (else 413). |
| 3 | Decode strictly: unknown fields, wrong types, multiple JSON objects, malformed bodies → 422; JSON `null` is rejected for `argv`, `env`, and every non-nullable numeric field (`stdin: null` is valid). |
| 4 | Validate: image must be digest-pinned `repo@sha256:<64 lowercase hex>` with a valid registry host and repository path components (no `.`/`..`/empty segments); allowlist matches whole path segments (a trailing `:tag` on the repository is stripped before matching); empty allowlist denies all. `argv` ≤ 64 items / 64 KiB; `env` ≤ 64 entries / 64 KiB; `stdin` ≤ 64 KiB; `timeout_seconds` 1–3600 (default 300); `cpu_millis` 100–2000 (default 500); `memory_mb` 64–3072 (default 512); `pids_limit` 16–512 (default 128); `max_attempts` 1–5 (default 2). |
| 5 | Canonicalize the effective payload after defaults (`env` keys sorted by `encoding/json`) and hash it (`payload_hash`). |
| 6 | Insert with `ON CONFLICT (tenant_id, idempotency_key) DO NOTHING`; the conflict path loads `payload_hash` and the existing row in one statement. Same hash → **200 replay**, different hash → **409 conflict**, new → **201 created**. |
| 7 | Increment `sandbox_jobs_submitted_total{result=created|replayed|conflict|rejected}`; `rejected` covers 413/415/422/429, and 500 paths are not counted. |

Responses are built from an explicit `JobResponse` DTO (the exact 20-key contract in
spec §8), never by marshalling the store struct — secret-adjacent fields such as
`tenant_id`, raw `env`, `stdin`, `worker_id`, `payload_hash`, `idempotency_key`, and
`log_object_key` never leave the server.

**Error envelope**

```json
{"error":{"code":"validation_failed","message":"…","details":[{"field":"timeout_seconds","issue":"out of range"}]}}
```

Stable codes: `unauthorized` (401), `rate_limited` (429, with `Retry-After: 1`),
`not_found` (404, including malformed or uppercase UUID paths — never `22P02`/500),
`request_too_large` (413), `unsupported_media_type` (415), `validation_failed` (422),
`idempotency_conflict` (409), `logs_not_ready` (409), `internal` (500). There is no 400
in v1. Router-level 404/405/panic responses are not yet in this envelope — see §5.

### 3.3 Job lifecycle

```text
                 submit (POST /v1/jobs)
                       │
                       ▼
                 ┌─────────┐   started_at NULL, worker_id NULL
                 │ queued  │
                 └────┬────┘
                      │ ClaimJobs (FOR UPDATE SKIP LOCKED)
                      │ attempts += 1, worker_id, lease_expires_at = now() + LEASE_TTL
                      ▼
                 ┌─────────┐   started_at NULL
                 │ leased  │
                 └────┬────┘
                      │ MarkRunning (guarded: id + worker + attempt + status='leased')
                      │ status = 'running', started_at = now()
                      ▼
                 ┌─────────┐
                 │ running │
                 └────┬────┘
                      │ CompleteJob (guarded: id + worker + attempt + active status)
        ┌─────────────┼───────────────┬──────────────┬────────────────┐
        ▼             ▼               ▼              ▼                ▼
    succeeded    failed:         failed:         failed:          failed:
    exit_code=0  nonzero_exit    oom_killed      timed_out        sandbox_error

Lease expiry on leased/running rows (ReclaimExpired):
  attempts <  max_attempts → queued (worker/lease/started_at/log fields cleared)
  attempts >= max_attempts → failed(lease_exhausted), finished_at set
```

- States: `queued → leased → running → succeeded | failed`.
- Failure reasons: `lease_exhausted`, `oom_killed`, `timed_out`, `nonzero_exit`,
  `sandbox_error`.
- `MarkRunning` runs before image inspect, container create, and container start; its
  timestamp is therefore worker-marked-running time, not container-start time (see §5).
- Result precedence in `sandbox.Result.FailureReason`: timeout → `timed_out`; else
  `OOMKilled` → `oom_killed`; else non-zero exit → `nonzero_exit`; else Docker error →
  `sandbox_error`; clean exit → nil. `exit_code` is recorded only for `succeeded` and
  `nonzero_exit`.
- All transitions are guarded on `id + worker_id + attempts + expected status`, so a
  stale worker cannot overwrite a newer attempt's result.

### 3.4 Lease protocol

| Parameter | Default | Meaning |
| --- | --- | --- |
| `LEASE_TTL` | 60 s | `lease_expires_at = now() + TTL` on claim and heartbeat |
| `HEARTBEAT_INTERVAL` | 15 s | extends the lease while the job runs |
| `RECLAIM_INTERVAL` | 20 s | any worker can requeue/fail expired leases |
| `SWEEP_INTERVAL` | 60 s | periodic container sweep; a startup sweep always runs |
| `WORKER_POLL_INTERVAL` | 1 s | idle poll when no claims return |
| `WORKER_CONCURRENCY` | 1 | in-flight jobs per worker process |
| `LOG_UPLOAD_TIMEOUT` | 10 s | bound on one log upload |

- **Claim** (`ClaimJobs`): one atomic CTE selecting oldest `queued` rows where
  `attempts < max_attempts` with `FOR UPDATE SKIP LOCKED`, then updating to `leased`,
  `attempts = attempts + 1`, `worker_id`, and `lease_expires_at`. Two workers can race
  and neither double-claims.
- **Mark running** (`MarkRunning`): guarded update from `leased` to `running` with
  `started_at = now()`; zero rows → `ErrNotFound`, and the worker abandons the claim
  without running it.
- **Heartbeat** (`Heartbeat`): extends `lease_expires_at` only when `id`, `worker_id`,
  `attempts`, and `status IN ('leased','running')` match and the lease has not already
  expired. An expired lease can never be revived; zero rows → `ErrNotFound`, the
  heartbeat goroutine cancels the run, and the worker discards the result.
- **Complete** (`CompleteJob`): guarded by `id + worker_id + attempts + status IN
  ('leased','running')` (deliberately not the lease clock). Terminal field combinations
  are validated before SQL. Zero rows → `ErrNotFound` (no-op; the reclaim path owns the
  row).
- **Reclaim** (`ReclaimExpired`): one `UPDATE` over `status IN ('leased','running') AND
  lease_expires_at < now()`. Attempts left → `queued` with worker, lease, `started_at`,
  `failure_reason`, `finished_at`, and log fields cleared (`log_truncated=false`).
  Budget spent → `failed(lease_exhausted)` with `finished_at` set and owner/log fields
  kept. Returns `requeued` / `exhausted` outcomes. Running it twice returns zero rows.

### 3.5 Logs

- Key shape: `logs/{tenant_id}/{job_id}.log`.
- Capture is capped at **4 MiB total including the truncation marker**:
  `head = 2 MiB`, `marker = "\n[truncated]\n"`, `tail = 4 MiB - head - len(marker)`;
  a truncated log is exactly 4 MiB. The marker appears only when bytes were dropped.
  stdout and stderr are demuxed from the attach stream into one capture.
- The worker uploads the captured bytes through the optional `LogSink` (`objstore.Client`)
  with a `LOG_UPLOAD_TIMEOUT` context **while the heartbeat is still running**, and only
  then calls `CompleteJob`; the heartbeat stops after `CompleteJob` returns. Upload
  failure logs a warning and completes the job with a null log key. Heartbeat loss during
  upload discards the result and records nothing.
- `GET /v1/jobs/{id}/logs`: `404` for unknown/foreign/malformed IDs; `409 logs_not_ready`
  when `log_object_key` is null or no presigner is configured (`S3_ENDPOINT` empty);
  `302` with `Location` set to a presigned GET URL (default 5 minutes, `LOG_PRESIGN_TTL`);
  `500` on presign error. Logs are tenant-visible and not scrubbed.
- Object storage: `S3_ENDPOINT` empty disables storage; when set, `S3_ACCESS_KEY` and
  `S3_SECRET_KEY` are required, `S3_BUCKET` defaults to `sandbox-logs`, `S3_REGION` to
  `us-east-1`, `S3_USE_SSL` to `false`. The endpoint accepts bare `host:port` or
  `http(s)://` URL; an explicit scheme wins. M3 adds a 30-day lifecycle rule on
  OCI Object Storage.

### 3.6 Rate limiting and observability

- Per-tenant `golang.org/x/time/rate` token bucket, kept in a mutex-guarded map bounded
  by the tenant set.
- `RATE_LIMIT_RPS` / `RATE_LIMIT_BURST` are parsed in `internal/api` with
  `os.LookupEnv`, so an explicit `0` stays zero (a zero-burst limiter never admits);
  unset/empty uses defaults (10 / 20); malformed or negative values warn and fall back.
- Rejection is `429 rate_limited` with `Retry-After: 1`, counted as `rejected` in the
  submitted metric.
- API metrics (prefix `sandbox_`, never tenant/job labels):
  - `sandbox_http_requests_total{method,route,status}`
  - `sandbox_http_request_duration_seconds{method,route}`
  - `sandbox_jobs_submitted_total{result}`
  Route labels come from `chi.RouteContext(...).RoutePattern()` after the handler runs;
  unmatched paths use the fixed label `unmatched`; methods collapse to
  `GET|POST|HEAD|OTHER`; a missing status is recorded as 500.
- Worker metrics (private registry on `WORKER_METRICS_ADDR`):
  - `sandbox_jobs_claimed_total`
  - `sandbox_job_duration_seconds`
  - `sandbox_job_failures_total{failure_reason}`
  - `sandbox_leases_reclaimed_total{outcome="requeued|exhausted"}`
- Logging: `log/slog` JSON to stderr; request logs use method, route pattern, status,
  duration, request ID; secrets and full job payloads are never logged.

### 3.7 Worker loop

```text
Worker.Run(ctx)
  ├─ startup sweepOnce(ctx)               (always runs; logs a warning on failure)
  ├─ reclaimLoop goroutine                (every RECLAIM_INTERVAL, if > 0)
  ├─ sweepLoop goroutine                  (every SWEEP_INTERVAL, if > 0)
  └─ claim loop until ctx cancelled:
        while inflight < WORKER_CONCURRENCY:
            ClaimJobs(workerID, remaining, LeaseTTL)
        wait for a job to finish or WORKER_POLL_INTERVAL
     on cancel: stop claiming, drain every inflight job, wait for helper goroutines

Worker.execute(parent, job)              workCtx = context.WithoutCancel(parent)
  1. claim-path Sweep: keep ref.JobID != job.ID || ref.Attempt == job.Attempts
  2. MarkRunning → status=running, started_at=now()
  3. startHeartbeat (every HEARTBEAT_INTERVAL; on error: cancel run, mark lost)
  4. sandbox.Run(runCtx, spec): ImageInspect → create → attach → start → wait
       → SIGKILL on timeout/cancel/error → inspect (OOMKilled, exit) → drain logs → remove
  5. heartbeat lost? → stopHeartbeat, discard result, return
  6. LogSink.PutLog (bounded LOG_UPLOAD_TIMEOUT) while heartbeat runs
  7. heartbeat lost? → stopHeartbeat, discard result, return
  8. CompleteJob (guarded terminal write)
  9. stopHeartbeat (only after CompleteJob)
```

- A job's `workCtx` is detached from the shutdown signal so `SIGTERM` cannot abandon a
  claimed attempt mid-run; `cmd/worker` waits for `Run` to drain before shutting down the
  metrics listener (10 s shutdown context). `Run` returns only after helper goroutines
  and job goroutines have exited.
- **Reaping is split by outcome** (`sandbox.Sweep(ctx, keep)` is the only primitive; a
  keep/remove error stops the sweep so the next tick retries):
  1. **Claim-path sweep** in `execute`: keeps every other job's containers and only the
     claimed job's current attempt; removes that job's stale attempts before running.
  2. **Reclaim-exhausted sweep** in `reclaimLoop`: only when `outcome == "exhausted"`,
     keeps every container whose `JobID != exhaustedJobID`. Requeued jobs are reaped by
     the next claimant's claim-path sweep.
  3. **Startup/periodic sweep** (`sweepOnce` / `sweepLoop`): looks up each container's
     job row by ID; removes containers whose job is missing, terminal
     (`succeeded`/`failed`), or whose `ref.Attempt != job.Attempts`; keeps non-terminal
     jobs at the current attempt. (Current code still treats `queued` as live; the
     corrected model is in §5.)
- Sandbox details: images are pre-pulled and inspected; `Run` never pulls (missing image
  → `sandbox_error`). Container creation uses `AutoRemove=false` so the worker can inspect
  `OOMKilled` and remove explicitly; a deferred cleanup removes the container on every
  path after create. Cleanup calls (`kill`, settling `wait`, `inspect`, `remove`) use
  `context.WithoutCancel` with a 10 s bound; each `ImageInspect` and sweep
  list/remove call is bounded to 10 s; the run context is `spec.Timeout` (1 h fallback
  only for a non-positive spec). Attach stream and stdin writer drains are bounded at 5 s.
- `cmd/worker` builds `WORKER_ID` from `WORKER_ID` env or `hostname:pid`; `config.LoadWorker`
  rejects `WORKER_CONCURRENCY < 1` and unparseable durations/ints; a non-positive interval
  disables that ticker (tests use this to drive the loop deterministically).

### 3.8 API shutdown

`cmd/api` runs two `http.Server` instances (API on `LISTEN_ADDR`, metrics on
`METRICS_ADDR`) with 5 s header, 15 s read, 30 s write, and 60 s idle timeouts. On
SIGINT/SIGTERM it shuts both down with a fresh 10 s context and exits 0; a failure on
either listener triggers shutdown of both. The public router never mounts `/metrics`.

---

## 4. Work completed

### 4.1 Committed milestones

**Milestone 1**

| Task | Commit | Delivered | Verification summary |
| --- | --- | --- | --- |
| M1-T1 | `f589923` | Go module, compose Postgres 17, migration runner, embedded schema, config, lifecycle validation | migration applied on a clean DB; `make db-check` lifecycle proof re-runs |
| M1-T2 | `967660a` | store API-key auth, tenant lookup, submit with idempotency, get job, handler-level validation | unit + DB tests, including idempotent replay/conflict and malformed-UUID → 404 |
| M1-T3 | `789f563` | atomic claim, heartbeat, completion, lease reclaim with attempt accounting | concurrent-claim tests under `-race`; zero double-claims; reclaim paths exercised |
| M1-T4 | `eac04ec` | chi router, auth middleware, submit/get/logs handlers, `JobResponse` 20-key DTO, error envelope, `/healthz`, graceful shutdown | 62 PASS / 0 SKIP / 0 FAIL; residue `0|0|0|1`; SIGTERM proof `exit=0` |
| M1-T5 | `8b30cd0` | per-tenant rate limit, Prometheus metrics, idempotent dev seed, dual listeners | 68 PASS API; seed idempotent `1|1`; dual-listener proof `exit=0`, public `/metrics` 404 |
| M1-T6 | `b4d54a1` | milestone 1 gate | 26 top-level / 89 incl. subtests PASS, 0 SKIP/FAIL; `-count=10` concurrency; digest `sha256:d9e853e8…`; smoke `201 200 409 200 404 409`; zero containers |
| M1 audit fixes | `5f04514` | 10 audit gaps fixed + delivery metrics (`metrics.md`): canonical dev tenant UUID, `Load`/`LoadWorker` split, repository path validation, migration `002_queued_not_started`, shared `internal/ids`, single server lifecycle owner, nil-logger guard, single-snapshot conflict select, JSON `null` rejection, pre-SQL completion validation + reclaim log clearing | migration 002 applied; 201 PASS entries, 0 FAIL/SKIP; `-count=10` and `-count=5` passes; scratch-DB isolation race fixed at root cause |

**Milestone 2**

| Task | Commit | Delivered | Verification summary |
| --- | --- | --- | --- |
| M2-T1 | `9884c59` | `internal/sandbox`: pure isolation config, runner lifecycle, attach demux, 4 MiB bounded log capture, `Sweep` | 58 PASS / 0 SKIP / 0 FAIL in `internal/sandbox`; isolation flags, log cap incl. marker, cleanup context |
| M2-T2 | `dd469f1` | `internal/worker` + `cmd/worker`: claim loop, heartbeat, completion, reclaim, three sweep modes, worker metrics, config; `store.GetJobByID` | all 9 worker tests PASS (completion, lease loss, heartbeat loss, three sweeps, shutdown drain, no goroutine leak); 3 repeat runs |
| M2-T3 | `6e36e3c` | `internal/objstore` S3 client, MinIO compose + `createbuckets`, presigned 302 logs endpoint, worker log upload with timeout/failure handling, `make integration` | objstore integration tests; API/worker upload tests incl. heartbeat-alive-during-upload; 219 PASS with integration tag |
| M2-T4 | `6e36e3c` | SIGKILL failover integration proof with two workers | `TestWorkerSIGKILLLeaseFailover` passed 3 consecutive runs (~31–33 s); attempt-1 destroy before attempt-2 create; zero orphan containers |
| M2-T5 | `973a412` | OOM, fork-bomb, and concurrent healthy-job isolation proofs | `TestOOMKilled` → `oom_killed`; `TestForkBombIsolated` → `timed_out`; `TestConcurrentJobUnaffected` healthy job `succeeded`; worker alive, zero containers |
| M2-T6 | `973a412` (+ docs `ffb77d4`) | production-paranoia review + milestone gate; fixed Docker call deadlines in `internal/sandbox` | review 23 rows: 21 `pass`, 1 `fixed in 973a412`, 1 `accepted risk` (deploy.sh deferred to M3-T4), 0 open `fail`; full unit + tagged integration suites green; gofmt/vet clean; zero containers |

Every test runs with `-race -count=1`; integration tests are build-tagged `integration`.

### 4.2 M2-T6 production-paranoia review

The M2-T6 review is recorded in
[`docs/reviews/m2-production-paranoia.md`](reviews/m2-production-paranoia.md). It covers
23 checklist rows across completion guards, stale-worker safety, reclaim idempotency,
Docker call deadlines, SIGTERM drain, container cleanup, goroutine leaks, isolation
flags, log redaction, 4 MiB log cap, image validation, claim/reclaim index plans
(`EXPLAIN` evidence), metric label bounds, `/metrics` isolation, malformed UUIDs,
reaping modes, heartbeat-vs-upload ordering, pre-pulled images, multi-arch digests, and
`deploy.sh` secrecy.

- **Fixed in `973a412`:** Docker calls without deadlines. `Runner.Run` inspected images
  with the caller context before creating a timeout, and `Runner.Sweep` forwarded the
  caller context to `ContainerList`/`ContainerRemove`. Fixed with
  `dockerCallContext` (10 s) for inspect/list/remove and an always-deadlined `runCtx`;
  regression tests `TestRunImageInspectHasDeadline` and
  `TestSweepDockerCallsHaveDeadline` failed pre-fix and pass post-fix.
- **Accepted risk:** `deploy.sh` does not exist in M2 (M3-T4); it must be re-verified in
  M3-T4 to ensure PAR URLs are written only to mode-600 `dist/pars.env` and never printed.
- **Gate evidence:** `docs/verification.md` § M2-T6 — unit suite, tagged integration suite
  (including `tests/integration` 91.289 s), `gofmt -l .` empty, `go vet ./...` clean,
  `docker ps -a --filter label=app=sandbox-runner` shows zero container rows.

---

## 5. Known post-M2-T6 follow-ups / spec-alignment items

Docs/spec aligned on 2026-12-21; **code changes are still open** (not yet implemented in
the repository) unless a row says otherwise.

| Item | Current code state | Agreed behavior (now in spec/plan) |
| --- | --- | --- |
| **Sweep model** | `internal/worker/sweep.go` keeps a container when the job exists, is non-terminal (`succeeded`/`failed` excluded), and `ref.Attempt == job.Attempts` — so a `queued` job is still treated as live. | A `queued` job owns no container. The startup/periodic sweep must keep a container only when the job exists, status is `leased` or `running`, and `ref.Attempt == job.Attempts`. `docs/spec.md` §7 and `docs/plan.md` M2-T2/M2-T6 are updated; code fix pending. |
| **`started_at` semantics** | `store.MarkRunning` sets `status='running'` and `started_at=now()` before image inspect, container create, and container start. | `started_at` is the time the worker marks the attempt `running`, not container-start time. `docs/spec.md` §6/§7 and `docs/plan.md` are now aligned; the M3-T6 k6 trend is `queue_to_marked_running` (`started_at - created_at`). |
| **Claim throughput measurement** | M4-T0 `BenchmarkClaimJobs` (10,000-job queue, batch 100) is recorded in `docs/verification.md`: ~5,399 claims/s with one worker and ~17,618 claims/s with 8 workers, and is cited in `docs/architecture.md` §1. | Measured; no longer open. |
| **Router-level error envelope** | Unmatched routes (404), method-not-allowed (405), and panic recovery use chi defaults, not the stable JSON error envelope. | Router-level 404/405/panic responses must emit `{"error":{"code":…,"message":…,"details":[]}}` with `method_not_allowed` for 405. `docs/spec.md` §8 and `docs/plan.md` M1-T4/M2-T6 are updated; code fix pending. |
| **DB context bounds** | Only Docker calls are bounded (10 s per call, 10 s cleanup, run timeout). Store calls use the request or worker context without a per-call deadline. | Every store/DB call must have a bounded context/deadline. `docs/plan.md` M2-T2/M2-T6 and `docs/reviews/m2-production-paranoia.md` (rows 24–25) track them; code fix pending. |

---

## 6. Work pending

### 6.1 Milestone 3 — OCI Always Free Terraform + benchmark (pending)

M3-T0 decisions are settled in `docs/plan.md`: OCI Bastion (STANDARD) for operator SSH;
operator-supplied TLS certificate; secrets accepted in Terraform state and cloud-init for
v1 (hardening via OCI Vault or Instance Principals, never self-hosted Vault); API and
ARM-2 are stateless and replaceable while ARM-1 holds Postgres and updates in place;
`WORKER_CONCURRENCY` default `1`.

| Task | Deliverable |
| --- | --- |
| M3-T1 | Terraform scaffold, S3-compatible remote state (no locking; one operator applies), `bootstrap/` IAM/state bucket, make targets |
| M3-T2 | VCN `10.0.0.0/16`, public `10.0.1.0/24` / private `10.0.2.0/24` subnets, IGW/NAT/Service Gateway, NSGs, flow logs, Bastion |
| M3-T3 | 3 private VMs (AMD API, ARM-1 Postgres+worker, ARM-2 worker), 47 GB boot volumes (141 GB), cloud-init; API unit with `METRICS_ADDR=127.0.0.1:9090` |
| M3-T4 | release build (linux amd64 API, arm64 worker/migrate), `scripts/deploy.sh` (PARs in mode-600 `dist/pars.env`, never echoed), `scripts/failover.sh`, systemd units |
| M3-T5 | 10 Mbps flexible LB, TLS, 80→443 redirect, 30-day lifecycle rules on logs/flow-log buckets |
| M3-T6 | approved `apply`, seed, cross-VM SIGKILL failover (ARM-2 masked until ARM-1 completes attempt 2), k6 1,000 submissions (~8 rps) recording POST/GET p50/p99 and `queue_to_marked_running` (`started_at - created_at`) |
| M3-T7 | milestone gate: zero drift, numbers recorded, **stop** |

M3 production targets to be wired in M3-T3/T4/T6:

- Production metrics listeners bind **loopback only**: `METRICS_ADDR=127.0.0.1:9090` and
  `WORKER_METRICS_ADDR=127.0.0.1:9091` (the built-in defaults are the same loopback
  addresses).
- `/etc/sandbox/env` (systemd `EnvironmentFile`) is mode **0600 root:root**; it holds the
  DSN and S3 credentials.
- Worker config validation will require `WORKER_POLL_INTERVAL > 0` and
  `0 < HEARTBEAT_INTERVAL < LEASE_TTL` (current `config.LoadWorker` only validates
  `WORKER_CONCURRENCY >= 1` and parses durations; non-positive tickers disable in the
  worker loop).
- `scripts/deploy.sh` never prints secrets or PAR URLs (re-verification of the M2-T6
  accepted-risk row).
- `scripts/seed.sh` never generates or prints an API key; the operator supplies it, and
  the script asserts `schema_migrations` contains every embedded migration (at minimum
  `001_init` and `002_queued_not_started`) before seeding.

M3-T6 requires explicit human approval because `apply` can create billable resources.

### 6.2 Milestone 4 — Architecture doc + optional eval client (pending)

| Task | Deliverable |
| --- | --- |
| M4-T0 (defined in plan) | benchmark raw `ClaimJobs` throughput so M4-T1 can cite a measured value |
| M4-T1 | `docs/architecture.md`: why `SKIP LOCKED` over Redis/Kafka, at-least-once + idempotency, isolation flags and residual kernel risk, measured k6 numbers, ranked 10× bottlenecks, reaping/heartbeat semantics |
| M4-T2 | optional `internal/wiro` client + `cmd/eval` dry-run tool, fully decoupled from core packages |

### 6.3 Suggested order

1. Land the §5 follow-ups (sweep model, router error envelope, DB deadlines, spec
   alignment for `started_at`) as tracked tasks.
2. M3-T1 → M3-T7 one task at a time, stopping at the gate.
3. M4-T0 → M4-T1 → M4-T2.

---

## 7. Constraints, risk posture, and non-goals

### 7.1 Hard rules

- Never skip `-race`; never add sleeps or raise timeouts to hide flakiness — find the
  root cause.
- Fix root causes, never symptoms.
- Run `blast-radius` before editing `db/migrations/001_init.sql`, any HTTP shape, or any
  store signature.
- One task at a time; record verification output before moving on.
- SQL only in `internal/store`; handlers never touch pgx.
- Contexts on every DB and Docker call; errors wrapped with `%w`; stable API codes.
- Prometheus names prefixed `sandbox_`; no tenant/job labels.
- Never log secrets or full job payloads; cap captured logs at 4 MiB; never log
  `DATABASE_URL`.

### 7.2 Isolation contract (implemented in `internal/sandbox/spec.go`)

Job containers run under the **gVisor runtime (`runsc`)** with: `--network=none`,
read-only root filesystem, `cap-drop ALL`, `no-new-privileges`, non-root `65534:65534`,
explicit CPU/memory/PIDs limits (`Memory == MemorySwap` so swap is disabled),
`Init=true`, a hard timeout with SIGKILL, tmpfs `/tmp`
(`rw,noexec,nosuid,size=64m`), no bind mounts, devices, ports, or privileged mode,
`AutoRemove=false`, log driver `none` (attach-capture instead), and mandatory labels
`app=sandbox-runner`, `sandbox.job_id`, `sandbox.attempt`.

gVisor interposes a userspace kernel between the workload and the host, so the Linux
syscall surface a job can reach is not the node's kernel. A worker that cannot find a
registered `runsc` runtime fails at startup; it never falls back to `runc`. Residual
risk: the shared Docker daemon and cgroup boundary, not the syscall ABI.
Firecracker and Kata Containers are rejected because both require KVM, which OCI VM
shapes do not expose. The decision and its sources are recorded in `docs/plan.md`
M3-T5b.

### 7.3 Security decisions

- API keys are stored only as SHA-256 hashes; the plaintext key is shown once.
- The seeded dev key (`dev-key-change-me`) is public by design and local-only.
- Log access uses short-lived presigned URLs (5 min); object keys are namespaced by
  tenant. Logs are tenant-visible and not scrubbed.
- `deploy.sh` (M3) writes PAR URLs to a mode-600, gitignored `dist/pars.env` and prints
  only the path — PAR URLs are capability secrets.
- `scripts/seed.sh` (M3) never generates or prints an API key; the operator supplies it.
- Secrets in Terraform state and cloud-init are an explicitly accepted v1 risk;
  hardening path is OCI Vault or Instance Principals, not a self-hosted Vault.
- Private VMs have no public IPs; operator access is via OCI Bastion; Postgres accepts
  only API/worker NSG sources; metrics listeners bind loopback in production.

### 7.4 Explicit non-goals for v1

Redis/Kafka or any external broker; ORM; exactly-once execution; cancellation;
priorities or scheduling; live log streaming; job listing; private registry
credentials; tag resolution; gVisor/Firecracker; multi-region; HA; backups; web UI;
retention/partitioning beyond the 30-day object lifecycle.

### 7.5 Known accepted limitations

- A crash after side effects but before completion can run a job twice — clients must
  be idempotent.
- Single Postgres node; no HA or failover.
- No state locking in the S3-compatible Terraform backend: one operator applies at a
  time.
- Worker reaping is local to each Docker daemon; a peer VM cannot remove another VM's
  containers. Startup/periodic sweeps on the owning daemon close the crash window.

---

## 8. How to run and verify

```bash
# Local dependencies
docker compose up -d postgres          # Postgres only
docker compose up -d                   # Postgres + dev-only MinIO + createbuckets

# Schema + dev tenant (dev key: dev-key-change-me, tenant ...0001)
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export TEST_DATABASE_URL="$DATABASE_URL"
go run ./cmd/migrate                   # applies 001_init, 002_queued_not_started
make seed                              # idempotent
make db-check                          # re-runnable lifecycle proof

# API (public :8080, metrics :9090, never routed publicly)
export ALLOWED_IMAGE_PREFIXES=alpine
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go run ./cmd/api

# Worker (metrics on :9091; WORKER_ID defaults to hostname:pid)
go run ./cmd/worker

# Tests and lint
go test -race -count=1 ./...
test -z "$(gofmt -l .)" && go vet ./...

# Concurrency stress (M1 gate)
go test -race -count=10 ./internal/store/ \
  -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'

# Integration (Docker + MinIO + Postgres; build tag integration)
make integration
# equivalently:
docker compose up -d --wait postgres minio && docker compose up createbuckets
go test -race -count=1 -tags=integration ./...
```

Environment defaults (see `.env.example`):

| Variable | Default | Notes |
| --- | --- | --- |
| `DATABASE_URL` | required | never logged |
| `LISTEN_ADDR` | `:8080` | API |
| `METRICS_ADDR` | `127.0.0.1:9090` | API metrics listener (loopback by default) |
| `ALLOWED_IMAGE_PREFIXES` | empty (deny all) | comma-separated, whole path segments |
| `RATE_LIMIT_RPS` / `RATE_LIMIT_BURST` | `10` / `20` | explicit `0` honored |
| `S3_ENDPOINT` | empty (disabled) | `S3_ACCESS_KEY`/`S3_SECRET_KEY` required when set |
| `S3_BUCKET` / `S3_REGION` / `S3_USE_SSL` | `sandbox-logs` / `us-east-1` / `false` | shared by API and worker |
| `LOG_PRESIGN_TTL` | `5m` | API |
| `WORKER_METRICS_ADDR` | `127.0.0.1:9091` | worker metrics listener (loopback by default) |
| `LEASE_TTL` / `HEARTBEAT_INTERVAL` / `RECLAIM_INTERVAL` | `60s` / `15s` / `20s` | worker |
| `SWEEP_INTERVAL` / `WORKER_POLL_INTERVAL` | `60s` / `1s` | worker; non-positive disables ticker |
| `LOG_UPLOAD_TIMEOUT` / `WORKER_CONCURRENCY` | `10s` / `1` | worker |
| `WORKER_ID` | `hostname:pid` | worker lease identity |

Expected smoke sequence with the seeded key:

```text
POST /v1/jobs            201
POST /v1/jobs (same key) 200
POST /v1/jobs (changed)  409
GET  /v1/jobs/{id}       200
GET  /v1/jobs/{bad}      404   (no 22P02, no 500)
GET  /v1/jobs/{id}/logs  409   (logs_not_ready until a log object exists and S3 is configured)
```

With a worker running and object storage configured, `GET /v1/jobs/{id}/logs` for a
completed job with logs returns `302` with a presigned `Location` (default 5 min).

---

## 9. Related documents

| Document | Contents |
| --- | --- |
| [`docs/spec.md`](spec.md) | authoritative contract: API, state machine, lease protocol, isolation, logs, observability, failure reasons |
| [`docs/plan.md`](plan.md) | task-by-task plan with exact files and verification commands for all four milestones |
| [`docs/verification.md`](verification.md) | recorded evidence for every completed gate, M0 through M2-T6 |
| [`docs/reviews/m2-production-paranoia.md`](reviews/m2-production-paranoia.md) | M2-T6 production-paranoia review: 23 checklist rows, fixed findings, gate result |
| [`metrics.md`](../metrics.md) | delivery metrics from the M1 audit follow-up onward |
| `AGENTS.md` / `CLAUDE.md` | execution rules and hard constraints |
