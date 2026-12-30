# sandbox-runner v1 Specification

Status: draft for review — 2026-12-02
Source of truth for: API shape, job state machine, lease semantics, isolation flags.
Related: `AGENTS.md`, `docs/plan.md`, `db/migrations/001_init.sql`,
`db/migrations/002_queued_not_started.sql`, `db/migrations/003_next_run_at.sql`.

## 1. Purpose

Run untrusted, short-lived commands in gVisor-sandboxed containers with a hard timeout
and resource limits. PostgreSQL is the only queue and source of truth. Workers lease jobs with
`SELECT ... FOR UPDATE SKIP LOCKED`, heartbeat the lease, and reclaim expired leases.

## 2. Scope

In scope for v1:

- Tenant-scoped job submission, lookup, and log retrieval.
- At-least-once execution with idempotent submission.
- gVisor (`runsc`) isolation, resource limits, hard timeout, capped logs.
- Local development on one host; OCI Always Free deployment (1 API VM, 2 worker VMs).
- Optional evaluation client (`cmd/eval`) that submits trajectories, decoupled from the core.

Out of scope: see §14.

## 3. Topology

Local (M1–M2): docker compose with PostgreSQL 17. M2 adds MinIO as the S3-compatible log
store. `cmd/api` and `cmd/worker` run on the host.

OCI (M3): 10 Mbps flexible load balancer in a public subnet; one AMD micro VM running
`cmd/api`; two ARM VMs running workers (ARM-1 also runs PostgreSQL); all VMs private;
Object Storage for state, artifacts, and logs; NSGs restrict 5432 and 8080; VCN Flow Logs
enabled. Boot volumes total ~141 GB (3 × 47 GB).

## 4. Tenancy and authentication

- Every request carries `Authorization: Bearer <api-key>`.
- Keys are stored as `sha256(raw_key)` in `api_keys.key_hash`; the tenant is derived
  server-side from the matching row. Revoked keys do not authenticate.
- Keys are 16–128 printable ASCII bytes. Key creation is ops-only in v1 (seed SQL); there is
  no tenant self-service API.
- A missing/invalid key returns `401 unauthorized`. Cross-tenant job access returns `404`
  so job existence is not leaked.

## 5. Job submission

`POST /v1/jobs` requires `Idempotency-Key: <1–128 printable ASCII>` and a JSON body.

| Field | Required | Default | Bounds |
|---|---|---|---|
| `image` | yes | — | Digest-pinned `repo@sha256:<64 hex>`; allowlisted prefix |
| `argv` | no | `[]` | ≤ 64 elements, ≤ 64 KiB total |
| `env` | no | `{}` | ≤ 64 keys, ≤ 64 KiB total; values are strings |
| `stdin` | no | null | ≤ 64 KiB |
| `timeout_seconds` | no | 300 | 1–3600 |
| `cpu_millis` | no | 500 | 100–2000 |
| `memory_mb` | no | 512 | 64–3072 |
| `pids_limit` | no | 128 | 16–512 |
| `max_attempts` | no | 2 | 1–5 |

Body limit: 128 KiB. `Content-Type: application/json` required. Duplicate keys in any
JSON object in the request body are rejected with `422 validation_failed` (field `body`);
the last occurrence never wins.

The API applies defaults, validates, and computes `payload_hash = sha256(canonical normalized
spec)`. The normalized spec is the struct after defaults; `env` is marshaled with sorted keys
(Go `encoding/json` does this). The raw request is never stored.

Idempotency is scoped to `(tenant_id, idempotency_key)`:

- Same key, same `payload_hash`: return `200` with the existing job (any status).
- Same key, different `payload_hash`: `409 idempotency_conflict`.
- New key: insert and return `201`.
- Concurrent inserts of the same key must produce exactly one row.

Images must already be digest-pinned; tag-to-digest resolution is not in v1. The image
repository must match one of `ALLOWED_IMAGE_PREFIXES` (comma-separated, default deny).

## 6. Job state machine

```
queued --claim--> leased --MarkRunning--> running --exit 0------> succeeded
                    |     (image inspect,     |
                    |      container create,  +--exit != 0-----> failed(nonzero_exit)
                    |      container start)   +--OOMKilled-----> failed(oom_killed)
                    |                          +--deadline------> failed(timed_out)
                    |                          +--Docker error--> failed(sandbox_error)
                    |
                    +--lease expiry, attempts < max_attempts--> queued
                    +--lease expiry, attempts >= max_attempts-> failed(lease_exhausted)
```

`MarkRunning` moves the attempt from `leased` to `running`; image inspect, container
create, and container start happen within the running/execution step. A job that fails
during image inspect or container create (no container ever started) still carries
`started_at` and ends as `failed(sandbox_error)`.

`succeeded` and `failed` are terminal. `queued` and `leased`/`running` are not.

Invariants enforced in SQL (`001_init.sql`, `002_queued_not_started.sql`, and
`003_next_run_at.sql`):

- `attempts <= max_attempts`.
- `lease_expires_at IS NOT NULL` iff status is `leased` or `running`.
- `worker_id IS NULL` iff status is `queued`.
- `finished_at IS NOT NULL` iff status is `succeeded` or `failed`.
- `failure_reason IS NOT NULL` iff status is `failed`.
- A succeeded job has an `exit_code`.
- A failed job's `failure_reason` is one of `lease_exhausted`, `oom_killed`, `timed_out`,
  `nonzero_exit`, `sandbox_error`.
- `started_at` is the `MarkRunning` timestamp: set when the worker marks the attempt
  `running`, before image inspect, container create, and container start; it is not the
  container-start time. `queued` and `leased` have `started_at = NULL` (`queued` enforced
  by `002_queued_not_started.sql`, `leased` by `001_init.sql`).

## 7. Lease protocol

Defaults (environment-configurable): lease TTL 60s, heartbeat 15s, reclaim scan 20s.
Validation: all intervals must be positive; `HEARTBEAT_INTERVAL < LEASE_TTL`, and
`WORKER_POLL_INTERVAL > 0` (zero is rejected, never treated as "disabled").

Claim (one atomic statement, using a CTE with `FOR UPDATE SKIP LOCKED`):

- Pick due oldest `queued` rows where `attempts < max_attempts` and
  `next_run_at <= now()`, ordered by `next_run_at, created_at, id`.
- Set `status='leased'`, `attempts=attempts+1`, `worker_id`, and
  `lease_expires_at = now() + lease_ttl`.
- Return the claimed rows. No row may be returned to two workers.

Running and heartbeat:

- Worker sets `status='running'`, `started_at=now()` via `MarkRunning` before sandbox
  create (the worker begins executing the attempt); this timestamp is when the attempt is
  marked running, preceding image inspect, container create, and container start, so a
  failure before container start still carries `started_at` and ends as
  `failed(sandbox_error)`. Set only while it owns the job.
- Heartbeat extends `lease_expires_at` only when `id`, `worker_id`, `attempts`, and
  `status IN ('leased','running')` still match and the lease has not already expired.
- A failed heartbeat cancels the container; the worker discards the result.

Completion:

- Guarded by `id AND worker_id AND attempts AND status IN ('leased','running')`.
- If the guard matches zero rows, the lease was lost; the worker kills/removes the container
  and discards the result. The job is already requeued or terminal.

Reclaim (every 20s, safe to run from every worker):

- Rows with `status IN ('leased','running') AND lease_expires_at < now()`:
  - `attempts < max_attempts` → `queued`, clear worker/lease/failure/started fields, and
    set `next_run_at = now() + jittered backoff`, where backoff is
    `min(60, 2^attempts)` seconds with ±10% multiplicative jitter. A requeued job is
    not claimable until `next_run_at`, so a poison job backs off instead of hot-looping.
  - `attempts >= max_attempts` → `failed`, `failure_reason='lease_exhausted'`, `finished_at=now()`.

Stale containers:

- Every container is labeled `app=sandbox-runner`, `sandbox.job_id=<id>`,
  `sandbox.attempt=<n>`, and `sandbox.deadline=<unix epoch>` (creation + effective
  timeout + 30 s grace).
- A `queued` job owns no container: it has no worker and no lease, and any container
  labeled with its `job_id` is an orphan. Terminal jobs likewise own no container.
- The startup and periodic sweep removes every container whose job is missing, terminal,
  or `queued`, and every container whose `sandbox.attempt` differs from the job's current
  `attempts` (a stale attempt). A container is kept only when the job exists, its status
  is `leased` or `running`, and the attempt matches. This closes the crash window after a
  job completes or is reclaimed to `queued` (including a requeued job, whose container is
  removed by this sweep as well as by the next claimant's claim-path sweep).
- Before running a reclaimed job, the claiming worker's claim-path sweep removes
  containers for the same `job_id` with a different attempt. This prevents an orphaned
  container from a SIGKILLed worker from running forever.
- The host-side deadline reaper closes the dead-worker case. Each worker VM runs
  `worker reap` from `sandbox-reaper.timer` every 30 s, independent of the worker
  process. It lists `app=sandbox-runner` containers on the local Docker daemon only and
  force-removes any whose `sandbox.deadline` is at or before now. Containers with a
  missing or invalid deadline label are ignored; Docker NotFound on remove is success.

At-least-once: a job may execute twice if a worker loses its lease while the container keeps
running. Idempotency applies to submission, not execution.

## 8. API contract

All error responses use:

```json
{"error":{"code":"validation_failed","message":"human readable","details":[{"field":"image","issue":"not digest-pinned"}]}}
```

This envelope is required for every error response, including router-level errors:
unmatched routes return `404` with code `not_found`, disallowed methods return `405`
with code `method_not_allowed`, and recovered handler panics return `500` with code
`internal`. A recovered panic is logged with the request context; the response body
never includes stack traces or panic values. `details` is always present as an array
(empty `[]` when there is nothing to list).

| Code | HTTP | Meaning |
|---|---|---|
| `unauthorized` | 401 | Missing, malformed, or revoked key |
| `rate_limited` | 429 | Tenant write bucket exhausted; `Retry-After` set |
| `not_found` | 404 | Job absent, owned by another tenant, malformed path ID, or unmatched route |
| `method_not_allowed` | 405 | Route exists but does not allow the request method |
| `request_too_large` | 413 | Body exceeds 128 KiB |
| `unsupported_media_type` | 415 | `Content-Type` is not `application/json` |
| `validation_failed` | 422 | Invalid body, header, or limit |
| `idempotency_conflict` | 409 | Same key, different payload hash |
| `logs_not_ready` | 409 | No log object exists or log storage is not configured |
| `internal` | 500 | Unexpected server/storage failure or recovered panic |

### POST /v1/jobs

- `201` created, `200` idempotent replay, `409`, `422`, `401`, `429`.
- Response: the job object below.

### GET /v1/jobs/{id}

- `200` job object; `404`; `401`.
- Tenant-scoped: another tenant's job is `404`.

### GET /v1/jobs/{id}/logs

- `404` if the job does not exist for this tenant.
- `409 logs_not_ready` if `log_object_key` is null or no log presigner is configured.
- `302` with `Location` set to a presigned GET URL (default 5-minute expiry,
  `LOG_PRESIGN_TTL`).
- Logs are tenant-visible and are not scrubbed. Jobs must not print secrets.

### GET /healthz

- No auth. `200 {"status":"ok"}` when `SELECT 1` succeeds; `503` otherwise.

### GET /metrics

- Prometheus text on `METRICS_ADDR` (default `127.0.0.1:9090`), separate from the API listener.
- No auth; in OCI it is not forwarded by the load balancer.

Job object:

```json
{
  "id": "uuid",
  "status": "queued",
  "image": "alpine@sha256:...",
  "argv": ["sh", "-c", "echo hi"],
  "env_keys": ["FOO"],
  "has_stdin": false,
  "timeout_seconds": 300,
  "cpu_millis": 500,
  "memory_mb": 512,
  "pids_limit": 128,
  "attempts": 0,
  "max_attempts": 2,
  "exit_code": null,
  "failure_reason": null,
  "log_bytes": null,
  "log_truncated": false,
  "created_at": "...",
  "started_at": null,
  "finished_at": null,
  "lease_expires_at": null
}
```

`env` values, `stdin`, `tenant_id`, `worker_id`, `payload_hash`, and `idempotency_key`
are not returned.

## 9. Sandbox isolation contract

Every container:

| Control | Value |
|---|---|
| Runtime | gVisor `runsc`; the worker refuses to start when it is not registered |
| Network | `none` |
| Root filesystem | read-only |
| Capabilities | drop `ALL` |
| Privilege escalation | `no-new-privileges` |
| User | non-root (`65534:65534`) |
| Memory | `memory_mb`; swap disabled (`memory == memory_swap`) |
| CPU | `NanoCPUs = cpu_millis * 1_000_000` |
| PIDs | `pids_limit` |
| Writable scratch | tmpfs `/tmp`, `rw,noexec,nosuid,size=64m` |
| Init | enabled (`--init`) |
| Mounts | none; no bind mounts |
| Devices | none; not privileged |
| Auto-remove | disabled (inspect `OOMKilled`; worker removes explicitly) |
| Log driver | `none`; stdout/stderr captured over attach |
| Timeout | `context.WithTimeout(timeout_seconds)`, then SIGKILL |

The runtime is gVisor (`runsc`), not `runc`: job syscalls are served by a userspace
kernel instead of the host kernel, so a kernel-surface escape in one container cannot
reach the node or another tenant. The remaining host-surface risk is the still-shared
cgroup/daemon boundary, not the Linux syscall ABI. Firecracker and Kata are rejected:
both require KVM, which OCI VM shapes do not expose.

Result mapping precedence: timeout → `timed_out`; else `OOMKilled` → `oom_killed`; else
exit code 0 → `succeeded`; else non-zero → `failed`/`nonzero_exit`; Docker/API failure →
`failed`/`sandbox_error`. The worker always inspects and removes the container before
completing the job.

## 10. Logs

- Capture at most 4 MiB total. Keep the first `head` bytes and the last `tail` bytes with
  a truncation marker between them, where `len(head) + len(marker) + len(tail) <= 4 MiB`
  and `tail = 4 MiB - len(head) - len(marker)`. The marker counts inside the budget.
- `log_bytes` is the stored byte count; `log_truncated` records whether anything was dropped.
- Object key: `logs/{tenant_id}/{job_id}/attempt-{n}.log`, where `n` is the job's `attempts` value for the attempt that uploaded it (attempt-fenced so a stale attempt cannot overwrite the live attempt's log).
- Store: MinIO locally (M2), OCI Object Storage in production (M3). S3-compatible API.
- Presigned GET expiry: 5 minutes. Lifecycle: 30 days (M3).
- A job that never ran (e.g. `lease_exhausted`) has no log and returns `logs_not_ready`.

## 11. Observability

Prometheus, prefix `sandbox_`, no tenant or job labels:

- `sandbox_http_requests_total{method,route,status}`
- `sandbox_http_request_duration_seconds{method,route}`
- `sandbox_jobs_submitted_total{result="created|replayed|conflict|rejected"}`
- `sandbox_jobs_claimed_total`
- `sandbox_job_duration_seconds` (worker)
- `sandbox_job_stage_duration_seconds{stage}` (worker; claim_sweep, mark_running,
  sandbox_run, sandbox_* runner stages, log_upload, complete)
- `sandbox_job_failures_total{failure_reason}`
- `sandbox_leases_reclaimed_total{outcome="requeued|exhausted"}`

Structured logs via `log/slog` JSON to stderr. Never log API keys, env values, stdin, or full
payloads.

## 12. Rate limiting

Per-tenant token bucket, applied only to `POST /v1/jobs`; reads are unlimited. Defaults:
10 requests/second, burst 20 (`RATE_LIMIT_RPS`, `RATE_LIMIT_BURST`). Exhaustion returns
`429 rate_limited` with `Retry-After: 1`.

## 13. Failure reasons

`lease_exhausted`, `oom_killed`, `timed_out`, `nonzero_exit`, `sandbox_error`.

## 14. Non-goals (v1)

- Redis, Kafka, any external broker; ORM.
- Exactly-once execution; cancellation API; job priorities; scheduled jobs.
- Live log streaming/SSE, log search, or log download other than presigned GET.
- Listing/filtering jobs (`GET /v1/jobs`), pagination.
- Private registry credentials; tag-to-digest resolution; building images per job.
- Firecracker/Kata microVMs (they need KVM, which the OCI VM shapes do not expose);
  multi-region; HA control plane; Postgres backups/failover.
- Web UI, dashboards, alerts, tenant self-service keys.
- Output artifacts beyond stdout/stderr; per-job network egress.
- Idempotency-key expiry; job retention/partitioning.

## 15. Review decisions

These were chosen for v1 and are called out for explicit review:

1. Image refs must be digest-pinned; tags are rejected. No registry client in v1.
2. `GET /v1/jobs/{id}` does not return `env` values or `stdin`; it returns `env_keys` and
   `has_stdin`.
3. The logs endpoint returns `409 logs_not_ready` when no log exists and `302` to a
   presigned URL after the worker upload exists.
4. The token bucket limits only `POST /v1/jobs`.
5. `/metrics` uses a separate `METRICS_ADDR` listener and is never exposed through the LB.
6. MinIO is a dev-only S3 stand-in in M2; production uses OCI Object Storage in M3.
7. `cmd/migrate` is a separate binary; the API never runs DDL on startup.
8. TLS at the OCI load balancer uses an operator-supplied certificate; HTTP redirects to
   HTTPS. This is finalized in M3.
9. Job containers run under gVisor (`runsc`), not `runc`, with the isolation flags in §9
   unchanged. A worker that cannot find the runtime fails at startup. Implemented in
   M3-T5b; M3-T6 records the runtime evidence and any `OOMKilled` difference.
