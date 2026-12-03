# sandbox-runner — Project Context, Architecture, and Work Status

> Snapshot date: 2026-12-03 · Branch: `main` · Last commit: `eac04ec` (M1-T4)
> Source of truth for behavior: [`docs/spec.md`](spec.md). Source of truth for work
> breakdown: [`docs/plan.md`](plan.md). Evidence log: [`docs/verification.md`](verification.md).

This document is the one-page orientation for the project: what it is, how a request
moves through it, what exists today, what has been proven, and what remains.

---

## 1. Context

**sandbox-runner** is a distributed, sandboxed job-execution service. A client submits a
containerized command (image, argv, env, stdin, resource limits, timeout) over HTTP; the
service durably queues it in PostgreSQL and a pool of workers executes it inside a
Docker sandbox with a strict isolation contract. The design target is **OCI Always Free
infrastructure**: one AMD API VM, two ARM worker VMs, a 10 Mbps load balancer, and
PostgreSQL on ARM-1.

**Status at a glance**

| Milestone | Scope | State |
| --- | --- | --- |
| M1 — API + PostgreSQL lease queue (local) | store, API, rate limit, metrics, seed | M1-T1…M1-T4 committed; **M1-T5 implemented + verified, uncommitted**; M1-T6 gate pending |
| M2 — Docker sandbox + failure proofs (local) | runner, worker loop, object storage, SIGKILL/OOM proofs, review | not started |
| M3 — OCI Terraform + benchmark | network, compute, LB/TLS, deploy, k6 | not started |
| M4 — Architecture doc + optional eval client | `docs/architecture.md`, `cmd/eval` | not started |

**Guiding constraints**

- Postgres is the source of truth; execution is **at-least-once**, never exactly-once.
- No Redis, Kafka, ORM, or speculative abstractions. Go stdlib + chi + pgx/v5.
- One task at a time, each ending at a verification gate recorded in
  `docs/verification.md`; stop after the gate.
- OCI apply is gated on explicit human approval (billable if out of free tier).

---

## 2. Architecture

### 2.1 Local topology (M1–M2)

```text
                         ┌──────────────────────────────┐
   client ──HTTP────────▶│ cmd/api (chi)                │
                         │ auth → rate limit → handler  │
                         │ /healthz  /metrics (private) │
                         └──────────────┬───────────────┘
                                        │ pgx/v5
                         ┌──────────────▼───────────────┐
                         │ PostgreSQL 17 (compose)      │
                         │ tenants, api_keys, jobs      │
                         └──────────────▲───────────────┘
                                        │ claim/heartbeat/complete
                         ┌──────────────┴───────────────┐
                         │ cmd/worker (M2, planned)     │
                         │ poll → Docker sandbox → log  │
                         └──────────────┬───────────────┘
                                        │ Docker Engine API
                         ┌──────────────▼───────────────┐
                         │ isolated container           │
                         │ --network=none, read-only…   │
                         └──────────────────────────────┘

   logs (M2+): worker → S3-compatible object store (MinIO locally) → presigned GET
```

Today only the API, migration runner, and store exist; `cmd/worker`, `internal/sandbox`,
and `internal/objstore` are M2 deliverables.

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
concurrency defaults to `1`; it is raised only in M3-T6 if the benchmark needs it.

### 2.3 Components and repository layout

| Path | Responsibility | State |
| --- | --- | --- |
| `cmd/api` | HTTP edge; dual listeners (API + private metrics), graceful shutdown | done |
| `cmd/migrate` | applies embedded migrations; `DATABASE_URL` required | done |
| `cmd/worker` | claim → run → heartbeat → complete loop | M2-T2 |
| `internal/api` | routing, auth, validation, idempotency, rate limit, metrics, errors | done through M1-T5 |
| `internal/store` | **all SQL**; pool, tenants/API keys, submit/get, lease claim/heartbeat/complete/reclaim | done through M1-T3 |
| `internal/sandbox` | Docker isolation, capture, sweep | M2-T1 |
| `internal/worker` | loop, reclaim, sweep, worker metrics | M2-T2 |
| `internal/objstore` | S3-compatible `PutLog` / `PresignGet` | M2-T3 |
| `internal/config` | env loading | done (extended in M2/M3) |
| `internal/testutil` | test-only DB fixtures | done |
| `db/migrations` | embedded schema (`db/embed.go`) | done (M1) |
| `db/validation` | re-runnable lifecycle proof (`make db-check`) | done |
| `db/seed_dev.sql` | idempotent dev tenant/key seed (M1-T5) | done |
| `tests/integration` | failure-injection proofs | M2-T4, M2-T5 |
| `infra/oci` | Terraform | M3 |
| `bench/k6` | load test | M3-T6 |
| `docs` | spec, plan, verification, this file | living |

### 2.4 Data model (`db/migrations/001_init.sql`)

| Table | Purpose | Key constraints / indexes |
| --- | --- | --- |
| `tenants` | tenant identity | name length 1–64 |
| `api_keys` | bearer-token hashes → tenant | `key_hash` is the 32-byte primary key; `label` is optional metadata; partial index on `tenant_id WHERE revoked_at IS NULL`; key material itself is never stored |
| `jobs` | durable queue + lifecycle record | digest-pinned image check; bounds on argv/env/stdin/timeout/cpu/memory/pids/attempts; status ∈ `queued,leased,running,succeeded,failed`; lease columns set iff active; worker set iff non-queued; terminal rows finished; failure_reason iff failed; success requires exit+started |
| `schema_migrations` | applied migration ledger | migration runner writes it |

Indexes that carry the design:

- `jobs_claim_idx` — supports the `FOR UPDATE SKIP LOCKED` claim ordering.
- `jobs_lease_expiry_idx` — supports reclaim of expired leases.
- Idempotency is scoped `(tenant_id, idempotency_key)`; the stored `payload_hash`
  distinguishes a replay from a conflicting body.

The database is the arbiter: every state transition is a guarded `UPDATE`/CTE, so a
crashed or partitioned worker cannot silently double-complete a job.

---

## 3. Application flow

### 3.1 Request pipeline

```text
request
  → metrics middleware (records method, chi route pattern, status; deferred)
  → RequestID → Recoverer → request log
  → /healthz and (private listener) /metrics
  → group: requireAuth (bearer key → sha256 → api_keys lookup → tenant in context)
      → POST /v1/jobs: rateLimit (per-tenant token bucket) → submitJob
      → GET  /v1/jobs/{id}: getJob
      → GET  /v1/jobs/{id}/logs: getJobLogs (M1 stub: 409 logs_not_ready)
```

Middleware order matters: the limiter runs **after** auth so the tenant is known, and
only on `POST /v1/jobs`; GETs and `/healthz` are never limited. Metrics are registered
globally so even 401/404/429 responses are counted.

The public router never exposes `/metrics`; it is served only on `METRICS_ADDR`
(default `:9090`). Each `Server` owns a private Prometheus registry, so tests and
multiple instances cannot see each other's counters.

### 3.2 Submission (`POST /v1/jobs`)

| Step | Behavior |
| --- | --- |
| 1 | Require `Authorization: Bearer <key>` and `Idempotency-Key`. |
| 2 | Enforce `Content-Type: application/json` (else 415) and a 128 KiB body cap (else 413). |
| 3 | Decode strictly; unknown fields and malformed bodies → 422. |
| 4 | Validate: image must be digest-pinned and match `ALLOWED_IMAGE_PREFIXES`; argv ≤ 64 items / 64 KiB; env ≤ 64 entries / 64 KiB; stdin ≤ 64 KiB; timeout 1–3600 (default 300); cpu 100–2000 (default 500); memory 64–3072 (default 512); pids 16–512 (default 128); `max_attempts` 1–5 (default 2). |
| 5 | Canonicalize the effective payload and hash it (`payload_hash`). |
| 6 | Insert with `ON CONFLICT (tenant_id, idempotency_key)`; same hash → **200 replay**, different hash → **409 conflict**, new → **201 created**. |
| 7 | Increment `sandbox_jobs_submitted_total{result=created|replayed|conflict|rejected}`. |

Responses are built from an explicit `JobResponse` DTO (the exact 20-key contract in
spec §8), never by marshalling the store struct — secret-adjacent fields such as
`tenant_id`, raw `env`, and `stdin` never leave the server.

**Error envelope**

```json
{"error":{"code":"validation_failed","message":"…","details":[{"field":"timeout_seconds","issue":"out of range"}]}}
```

Stable codes: `unauthorized` (401), `rate_limited` (429, with `Retry-After: 1`),
`not_found` (404, including malformed UUID paths — never `22P02`/500),
`request_too_large` (413), `unsupported_media_type` (415), `validation_failed` (422),
`idempotency_conflict` (409), `logs_not_ready` (409), `internal` (500). There is no 400
in v1.

### 3.3 Job lifecycle

```text
            submit
              │
              ▼
           ┌──────┐   claim (SKIP LOCKED)   ┌────────┐   container start   ┌─────────┐
           │queued├──────────────────────────▶│ leased ├────────────────────▶│ running │
           └──▲───┘                            └───┬────┘                     └────┬────┘
              │                                    │ heartbeat extends           │
              │ lease expires, attempts<max        │ lease_expires_at            │
              └────────────────────────────────────┘                             │
                                                                                 │ exit
                                        ┌────────────────────────────────────────┤
                                        ▼                                        ▼
                                   ┌─────────┐                             ┌──────────┐
                                   │ failed  │◀── lease exhausted ─────────│succeeded │
                                   │(reason) │                             │ / failed │
                                   └─────────┘                             └──────────┘
```

- States: `queued → leased → running → succeeded | failed`.
- Failure reasons: `lease_exhausted`, `oom_killed`, `timed_out`, `nonzero_exit`,
  `sandbox_error`.
- Reclaim: expired lease with `attempts < max_attempts` returns the job to `queued`;
  otherwise it becomes terminal `failed(lease_exhausted)`.
- All transitions are guarded on `id + worker_id + attempts + expected status`, so a
  stale worker cannot overwrite a newer attempt's result.

### 3.4 Lease protocol

| Parameter | Default | Meaning |
| --- | --- | --- |
| lease TTL | 60 s | `lease_expires_at = now() + TTL` on claim |
| heartbeat | 15 s | extends the lease while the job runs |
| reclaim | 20 s | any worker can requeue/fail expired leases |

Claim is one atomic statement: a CTE selecting eligible `queued` rows ordered by
`created_at` with `FOR UPDATE SKIP LOCKED`, then updating them to `leased` and setting
the worker/attempt/lease fields. Two workers can race and neither double-claims.

### 3.5 Logs

Key shape: `logs/{tenant_id}/{job_id}.log`. Capture is capped at **4 MiB total including
the truncation marker** (`len(head) + len(marker) + len(tail) ≤ 4 MiB`). In M1,
`GET /v1/jobs/{id}/logs` returns `409 logs_not_ready`; in M2 the worker uploads captured
logs to S3-compatible storage and the API returns a 5-minute presigned GET (302). In M3
the store is OCI Object Storage with a 30-day lifecycle rule.

### 3.6 Rate limiting and observability

- Per-tenant `golang.org/x/time/rate` token bucket, kept in a mutex-guarded map.
- `RATE_LIMIT_RPS` / `RATE_LIMIT_BURST` are parsed with `os.LookupEnv`, so an explicit
  `0` stays zero (a zero-burst limiter never admits); malformed or negative values warn
  and fall back to defaults (10 / 20).
- Rejection is `429 rate_limited` with `Retry-After: 1`, counted as
  `rejected` in the submitted metric.
- Metrics (prefix `sandbox_`, never tenant/job labels):
  `sandbox_http_requests_total{method,route,status}`,
  `sandbox_http_request_duration_seconds{method,route}`,
  `sandbox_jobs_submitted_total{result}`.
  Route labels come from `chi.RouteContext(...).RoutePattern()` after the handler runs;
  unmatched paths use the fixed label `unmatched`; methods collapse to
  `GET|POST|HEAD|OTHER`.
- Worker metrics (M2): claimed, duration, failures by reason, leases reclaimed by
  outcome.
- Logging: `log/slog` JSON to stderr; secrets and full job payloads are never logged.

### 3.7 Shutdown

`cmd/api` runs two `http.Server` instances (API and metrics). On SIGINT/SIGTERM it
shuts both down with a 10 s context and exits 0; a failure on either listener triggers
shutdown of both.

---

## 4. Work completed

### 4.1 Committed milestones

| Task | Commit | Delivered | Verification summary |
| --- | --- | --- | --- |
| M1-T1 | `f589923` | Go module, compose Postgres 17, migration runner, embedded schema, config, lifecycle validation | migration applied on a clean DB; `make db-check` lifecycle proof re-runs |
| M1-T2 | `967660a` | store API-key auth, tenant lookup, submit with idempotency, get job, handler-level validation | unit + DB tests, including idempotent replay/conflict and malformed-UUID → 404 |
| M1-T3 | `789f563` | atomic claim, heartbeat, completion, lease reclaim with attempt accounting | concurrent-claim tests under `-race`; zero double-claims; reclaim paths all exercised |
| M1-T4 | `eac04ec` | chi router, auth middleware, submit/get/logs handlers, `JobResponse` 20-key DTO, error envelope, `/healthz`, graceful shutdown | 62 PASS / 0 SKIP / 0 FAIL; residue `0|0|0|1`; SIGTERM proof `exit=0` with the binary's own PID |

Every test runs with `-race -count=1`; integration tests are build-tagged.

### 4.2 M1-T5 — implemented and verified, **not committed**

Scope: per-tenant rate limit, Prometheus metrics, idempotent dev seed, dual listeners.

Working-tree changes:

```text
 M .env.example                     M internal/api/router.go
 M Makefile                         M internal/api/server.go
 M cmd/api/main.go                  M internal/api/api_test.go
 M docs/verification.md             M internal/api/jobs.go
 M go.mod / go.sum
?? db/seed_dev.sql
?? internal/api/metrics.go          ?? internal/api/ratelimit.go
?? internal/api/metrics_test.go     ?? internal/api/ratelimit_test.go
```

Evidence recorded in `docs/verification.md` (§ M1-T5):

- Seed idempotency: first run `INSERT 0 1` twice, rerun `INSERT 0 0` twice; final
  `tenants|api_keys` count `1|1`.
- `go test -race`: `ok api 3.351s`, `ok store 2.225s`; verbose API suite
  **68 PASS / 0 SKIP / 0 FAIL**.
- `BUILD_OK`; no redaction markers found in responses.
- Dual-listener proof: API healthy on its port, public `/metrics` returns 404, metrics
  listener serves the expected series, graceful shutdown `exit=0`, zero ERROR lines,
  ports released.
- Watchpoints pinned by tests:
  - route label read after `next.ServeHTTP`, `unmatched` fallback, closed method set;
  - limiter mounted only on `POST /v1/jobs` after auth;
  - explicit `RATE_LIMIT_RPS=0`/`BURST=0` preserved (3× 429 + `Retry-After: 1`);
  - `sandbox_jobs_submitted_total` increments on created/replayed/conflict/rejected,
    including 413/415/422/429;
  - metrics listener isolated from the public router; one registry per server;
  - `db/seed_dev.sql` targets `api_keys.label` (not `name`) and is idempotent.

Deviations accepted during M1-T5 (all recorded): seed runs through a `psql` pipe in the
Makefile instead of `scripts/seed.sh` (that script belongs to M3-T6); rate-limit env
parsing lives in `internal/api` to keep `api.New` unchanged; each server owns a private
registry; tests parse the Prometheus text format locally; the dev key
`dev-key-change-me` is public by design and local-only.

### 4.3 Verification gates still open for M1

`M1-T6` is the milestone gate and has **not** been run. It must: consolidate M1 entries
in `docs/verification.md`; run the full `-race` suite; run the concurrency stress
(`-count=10` on claim + idempotency tests); gofmt/vet; pin the multi-arch `alpine:3.20`
manifest-list digest; and execute the manual smoke expecting exactly
`201 200 409 200 404 409`, with no `22P02`, no tenant/env/stdin leakage, and no leftover
containers.

---

## 5. Work pending

### 5.1 M1-T6 — Milestone 1 gate (immediate next task)

- Re-run every M1 verification command and record the output.
- Resolve a multi-arch digest with
  `docker buildx imagetools inspect alpine:3.20 --format '{{json .Manifest.Digest}}'`.
- Smoke: submit → replay → conflict → get → logs stub → malformed UUID, asserting the
  exact status sequence and clean responses.
- **Stop for review after the gate.** M1-T5 is not committed until approval.

### 5.2 Milestone 2 — Docker sandbox + failure proofs (local)

| Task | Deliverable | Proof |
| --- | --- | --- |
| M2-T1 | `internal/sandbox`: pure config builder, runner, container lifecycle, log capture/demux, `Sweep` | unit tests; every isolation flag present; logs capped at 4 MiB including marker |
| M2-T2 | `internal/worker` loop + `cmd/worker`: poll, heartbeat, complete, three sweep modes, metrics, config | heartbeat outlives upload, stops after `CompleteJob`; claim-path sweep keeps other jobs |
| M2-T3 | `internal/objstore` S3 client, MinIO compose, presigned log GET | upload/presign tests; API 302 when key exists, else 409 |
| M2-T4 | SIGKILL failover integration test with two workers | worker 1 killed mid-job → attempt 2 succeeds on worker 2; zero orphan containers |
| M2-T5 | OOM / fork-bomb isolation integration test | memory bomb → `oom_killed`; pids-bomb → `timed_out`; healthy concurrent job unaffected |
| M2-T6 | production-paranoia review + gate | `docs/reviews/m2-production-paranoia.md`; full `-race` + integration suites; **stop** |

### 5.3 Milestone 3 — OCI Always Free Terraform + benchmark

| Task | Deliverable |
| --- | --- |
| M3-T0 | settled decisions: OCI Bastion, operator TLS, secrets in state/cloud-init (accepted), replaceable API/ARM-2, concurrency 1 |
| M3-T1 | Terraform scaffold, S3-compatible remote state, bootstrap IAM/state bucket, make targets |
| M3-T2 | VCN, public/private subnets, NAT + Service Gateway, NSGs, flow logs, Bastion |
| M3-T3 | 3 private VMs (AMD API, ARM-1 Postgres+worker, ARM-2 worker), cloud-init |
| M3-T4 | release build, systemd units, `deploy.sh` (PARs in mode-600 `dist/pars.env`, never echoed), `failover.sh` |
| M3-T5 | 10 Mbps LB, TLS, 80→443 redirect, bucket lifecycle rules |
| M3-T6 | approved `apply`, seed, cross-VM SIGKILL failover, k6 1,000 submissions |
| M3-T7 | milestone gate: zero drift, numbers recorded, **stop** |

M3-T6 requires explicit approval because `apply` can create billable resources.

### 5.4 Milestone 4 — Architecture doc + optional eval client

| Task | Deliverable |
| --- | --- |
| M4-T1 | `docs/architecture.md`: why `SKIP LOCKED` over Redis/Kafka, at-least-once + idempotency, isolation flags and residual kernel risk, measured k6 numbers, ranked 10× bottlenecks, reaping/heartbeat semantics |
| M4-T2 | optional `internal/wiro` client + `cmd/eval` dry-run tool, fully decoupled from core packages |

### 5.5 Suggested order

1. Get approval and commit M1-T5.
2. Run M1-T6, record evidence, stop for review.
3. Proceed to M2-T1 → M2-T6 one task at a time.

---

## 6. Constraints, risk posture, and non-goals

### 6.1 Hard rules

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

### 6.2 Isolation contract (M2)

Docker jobs run with: `--network=none`, read-only root filesystem, `cap-drop ALL`,
`no-new-privileges`, non-root `65534:65534`, explicit CPU/memory/PIDs limits, a hard
timeout, tmpfs `/tmp` (64 MiB, `noexec,nosuid`), no bind mounts or devices, log driver
`none` (attach-capture instead), and mandatory labels `app=sandbox-runner`,
`sandbox.job_id`, `sandbox.attempt`. Residual risk: the shared host kernel; no gVisor or
Firecracker in v1.

### 6.3 Security decisions

- API keys are stored only as SHA-256 hashes; the plaintext key is shown once.
- The seeded dev key (`dev-key-change-me`) is public by design and local-only.
- Log access uses short-lived presigned URLs (5 min); object keys are namespaced by
  tenant.
- `deploy.sh` writes PAR URLs to a mode-600, gitignored `dist/pars.env` and prints only
  the path — PAR URLs are capability secrets.
- `scripts/seed.sh` (M3) never generates or prints an API key; the operator supplies it.
- Secrets in Terraform state and cloud-init are an explicitly accepted v1 risk;
  hardening path is OCI Vault or Instance Principals, not a self-hosted Vault.
- Private VMs have no public IPs; operator access is via OCI Bastion; Postgres accepts
  only API/worker NSG sources; the metrics listener binds to loopback in production.

### 6.4 Explicit non-goals for v1

Redis/Kafka or any external broker; ORM; exactly-once execution; cancellation;
priorities or scheduling; live log streaming; job listing; private registry
credentials; tag resolution; gVisor/Firecracker; multi-region; HA; backups; web UI;
retention/partitioning beyond the 30-day object lifecycle.

### 6.5 Known accepted limitations

- A crash after side effects but before completion can run a job twice — clients must
  be idempotent.
- Single Postgres node; no HA or failover.
- No state locking in the S3-compatible Terraform backend: one operator applies at a
  time.
- Worker reaping is local to each Docker daemon; a peer VM cannot remove another VM's
  containers. Startup/periodic sweeps on the owning daemon close the crash window.

---

## 7. How to run and verify

```bash
# Local dependencies
docker compose up -d postgres

# Schema + dev tenant (dev key: dev-key-change-me)
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export TEST_DATABASE_URL="$DATABASE_URL"
go run ./cmd/migrate
make seed

# API (metrics on :9090, not routed publicly)
export ALLOWED_IMAGE_PREFIXES=alpine
go run ./cmd/api

# Tests and lint
go test -race -count=1 ./...
test -z "$(gofmt -l .)" && go vet ./...

# Concurrency stress (M1-T6)
go test -race -count=10 ./internal/store/ \
  -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'

# Integration (M2+, Docker + MinIO)
docker compose up -d
go test -race -count=1 -tags=integration ./...
```

Expected smoke sequence with the seeded key:

```text
POST /v1/jobs            201
POST /v1/jobs (same key) 200
POST /v1/jobs (changed)  409
GET  /v1/jobs/{id}       200
GET  /v1/jobs/{bad}      404   (no 22P02, no 500)
GET  /v1/jobs/{id}/logs  409   (logs_not_ready until M2)
```

---

## 8. Related documents

| Document | Contents |
| --- | --- |
| [`docs/spec.md`](spec.md) | authoritative contract: API, state machine, lease protocol, isolation, logs, observability, failure reasons |
| [`docs/plan.md`](plan.md) | task-by-task plan with exact files and verification commands for all four milestones |
| [`docs/verification.md`](verification.md) | recorded evidence for every completed gate, including M1-T5 |
| `AGENTS.md` / `CLAUDE.md` | execution rules and hard constraints |
