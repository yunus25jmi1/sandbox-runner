# sandbox-runner

[![CI](https://github.com/yunus25jmi1/sandbox-runner/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/yunus25jmi1/sandbox-runner/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Sandboxed distributed job execution: submit a short-lived, untrusted command over HTTP, and
a worker runs it in a locked-down gVisor (`runsc`) container with a hard timeout and explicit
resource limits. PostgreSQL 17 is the only queue and source of truth — there is no Redis,
Kafka, or ORM in the stack.

Built with Go 1.27, PostgreSQL 17 (pgx/v5), Docker with the gVisor runtime, and an
S3-compatible object store for job logs.

The deployment target is a self-hosted two-node cluster: **node-1** runs PostgreSQL 17,
the API, and a worker; **node-2** runs a second worker pointed at node-1's PostgreSQL over
the LAN. The OCI Terraform under `infra/oci` is optional/legacy and not on the critical
path; see [`docs/self-hosted-runbook.md`](docs/self-hosted-runbook.md).

## Architecture

**System topology (self-hosted two-node layout).**

```mermaid
flowchart LR
  client["client<br/>curl or k6"]
  subgraph node1["node-1"]
    api["cmd/api<br/>chi · bearer auth · rate limit<br/>presigned log redirects"]
    pg[("PostgreSQL 17<br/>lease queue<br/>FOR UPDATE SKIP LOCKED")]
    w1["cmd/worker<br/>heartbeat · reclaim · reaper"]
    sb1["internal/sandbox<br/>Docker + gVisor runsc<br/>network=none"]
    prom["Prometheus / Grafana<br/>optional, private METRICS_ADDR"]
    api -->|"SQL, pgx/v5"| pg
    w1 -->|"claim · heartbeat · complete"| pg
    w1 --> sb1
    prom -.->|"scrape"| api
  end
  subgraph node2["node-2"]
    w2["cmd/worker"]
    sb2["internal/sandbox<br/>Docker + gVisor runsc<br/>network=none"]
    w2 --> sb2
  end
  s3[("S3-compatible object store<br/>logs, 4 MiB cap")]
  client -->|"HTTP POST /v1/jobs, GET /v1/jobs/:id"| api
  client -.->|"302 to presigned URL"| s3
  w2 -->|"SQL over LAN"| pg
  w1 -->|"log upload"| s3
  w2 -->|"log upload"| s3
  legacy["infra/oci Terraform<br/>optional / legacy"] -.-> node1
```

node-1 runs PostgreSQL 17, the API, and a worker; node-2 runs only a worker pointed at
node-1's PostgreSQL over the LAN. The OCI Terraform under `infra/oci` is optional/legacy
and not on the critical path.

**Job lifecycle and lease protocol.** Execution is at-least-once; submission is
idempotent per `(tenant_id, idempotency_key)`.

```mermaid
sequenceDiagram
  autonumber
  participant C as Client
  participant A as cmd/api
  participant P as PostgreSQL 17
  participant W as cmd/worker
  participant S as internal/sandbox (runsc)
  participant O as S3-compatible store

  C->>A: POST /v1/jobs with Idempotency-Key
  A->>P: INSERT ... ON CONFLICT DO NOTHING on payload_hash
  P-->>A: new row (201) or existing row (200) or hash mismatch (409)
  A-->>C: 201 queued
  W->>P: claim: UPDATE ... WHERE status = queued FOR UPDATE SKIP LOCKED
  P-->>W: leased, attempts incremented, lease_expires_at set
  W->>P: MarkRunning, sets started_at
  Note over W,P: heartbeat extends the lease while the sandbox runs
  W->>S: run job with timeout_seconds and resource limits
  S-->>W: exit code and captured logs (4 MiB cap)
  W->>O: upload logs
  W->>P: CompleteJob, guarded by worker_id and attempts
  P-->>W: succeeded or failed
  C->>A: GET /v1/jobs/:id
  A->>P: read job row
  A-->>C: status, exit_code, attempts
  C->>A: GET /v1/jobs/:id/logs
  A-->>C: 302 presigned URL, or 409 logs_not_ready
  Note over P,W: Lease expiry path: worker SIGKILL, rejected heartbeat, or partition
  P-->>W: lease_expires_at passes
  W->>P: reclaim sets status = queued, next_run_at = jittered backoff
  W->>P: next claim increments attempts and runs the job again (at-least-once)
```

**Sandbox isolation boundaries.**

```mermaid
flowchart LR
  subgraph container["job container: Docker + gVisor runsc"]
    proc["job process<br/>uid 65534:65534<br/>cap-drop ALL<br/>no-new-privileges"]
    tmp["/tmp tmpfs<br/>rw, noexec, nosuid, 64m"]
    proc --> tmp
  end
  bounds["CPU · memory (no swap) · PIDs caps<br/>timeout_seconds then SIGKILL"] -.->|"enforced by worker"| container
  net["no network interface<br/>network=none"] -.->|"blocked"| container
  ro["read-only rootfs<br/>no writes outside /tmp"] -.->|"blocked"| container
  host["host filesystem, devices,<br/>bind mounts, Docker socket"] -.->|"not attached"| container
```

Components:

- **`cmd/api`** — HTTP edge (chi). Bearer API-key auth (keys stored as SHA-256 hashes,
  tenant derived server-side), job submission with `Idempotency-Key` deduplication,
  job lookup, presigned log redirects, `/healthz`, and a separate private Prometheus
  listener on `METRICS_ADDR`. Per-tenant token bucket on `POST /v1/jobs`.
- **`cmd/worker`** — claims jobs with `SELECT ... FOR UPDATE SKIP LOCKED`, heartbeats the
  lease, reclaims expired leases, runs each attempt in the sandbox, and uploads captured
  logs. `go run ./cmd/worker reap` is a one-shot deadline reaper for containers whose
  worker died mid-job.
- **PostgreSQL 17** — queue, job state machine, and invariants (`db/migrations`, embedded
  in the binaries). Execution is at-least-once; submission is idempotent per
  `(tenant_id, idempotency_key)`.
- **`internal/sandbox`** — Docker isolation: `--network=none`, read-only rootfs,
  `cap-drop ALL`, `no-new-privileges`, non-root user, explicit CPU/memory/PID limits,
  hard timeout, no bind mounts, log driver `none`, and the `runsc` runtime. A deployed
  worker with no registered `runsc` fails at startup; it never falls back to `runc`.
- **`internal/objstore`** — S3-compatible log store (MinIO locally, OCI Object Storage in
  production). Captured logs are capped at 4 MiB.
- **`cmd/migrate`** — schema migration runner (`DATABASE_URL` required).
- **`cmd/eval`** — optional client that turns a trajectory file into a dry-run preview or
  a submitted job.

## Quickstart

Prerequisites: Go 1.27+, Docker (with Compose). For execution, a worker also needs Docker's
`runsc` runtime registered.

```bash
# 1. Postgres and MinIO (the dev log store)
docker compose up -d postgres minio
docker compose up createbuckets

# 2. Local configuration (.env.example is not auto-loaded)
cp .env.example .env
set -a && . ./.env && set +a

# 3. Schema and the dev tenant/API key (key: dev-key-change-me)
make migrate
make seed

# 4. API
go run ./cmd/api

# 5. In a second shell, the worker (requires the gVisor runsc runtime)
set -a && . ./.env && set +a
go run ./cmd/worker
```

Submit a job. Images must be digest-pinned and match `ALLOWED_IMAGE_PREFIXES` (default in
`.env.example`: `alpine`):

```bash
DIGEST=$(docker buildx imagetools inspect alpine:3.20 --format '{{json .Manifest.Digest}}' | tr -d '"')
BODY="{\"image\":\"alpine@${DIGEST}\",\"argv\":[\"sh\",\"-c\",\"echo hello from the sandbox\"],\"timeout_seconds\":30}"

curl -sS -H 'Authorization: Bearer dev-key-change-me' \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-1' \
  -d "$BODY" http://localhost:8080/v1/jobs
```

Poll the job with `GET /v1/jobs/{id}` and fetch its logs with
`GET /v1/jobs/{id}/logs` (returns `302` to a presigned URL; `409 logs_not_ready` until the
job has uploaded logs):

```bash
JOB_ID=... # from the submission response
curl -H 'Authorization: Bearer dev-key-change-me' "http://localhost:8080/v1/jobs/$JOB_ID"
curl -L -H 'Authorization: Bearer dev-key-change-me' "http://localhost:8080/v1/jobs/$JOB_ID/logs"
```

The API can be exercised without a worker; jobs simply stay `queued` and `/logs` returns
`409`. Without `runsc` the worker refuses to start — that is intentional.

On the self-hosted two-node cluster, throughput is bounded by container lifecycle CPU
under gVisor; see [Measured results](#measured-results) for the recorded numbers.

## Measured results

Every number below is copied from [`docs/verification.md`](docs/verification.md) (and
summarized in [`docs/architecture.md`](docs/architecture.md) §4). Nothing is rounded
beyond what those sections state, and the optional OCI/ARM cloud path has not been run,
so no OCI, load-balancer, or ARM numbers are claimed.

| Measurement | Observed | Conditions | Source in `docs/verification.md` |
| --- | --- | --- | --- |
| Claim throughput, 1 worker | ~5,399 claims/s (4870, 5722, 5605) | 10,000-job queue per op, batch 100, 60s lease TTL, Docker `postgres:17-alpine` on a macOS laptop | "M4-T0 — Claim-throughput benchmark" |
| Claim throughput, 8 workers | ~17,618 claims/s (16932, 16464, 19458; ~3.1x single worker) | same benchmark, 8 concurrent workers with distinct IDs | "M4-T0 — Claim-throughput benchmark" |
| k6 two-node run | 154 / 1000 iterations at 8 rps (0.63 jobs/s), 847 dropped, exit 99 | two 2-core hosts, no `/dev/kvm`, gVisor `runsc` systrap, `WORKER_CONCURRENCY=4` per node, 1,000 iterations at 8 rps | "M3-T6/M3-T7 — self-hosted 2-node cluster" |
| Failed HTTP requests | `http_req_failed` 0.00% (0 of 131,938) | same k6 run | same section |
| `POST /v1/jobs` latency | p50 239.36 ms, p99 648.25 ms | same k6 run | same section |
| `GET /v1/jobs/{id}` latency | p50 8.3 ms, p99 66.81 ms | same k6 run | same section |
| `queue_to_marked_running` | p50 45.69 s, p99 1m45s (max 1m46s) | same k6 run; queue wait plus claim and `MarkRunning`, not container create/start | same section |
| Concurrency sweep, pooled throughput | 0.444 / 0.607 / 0.680 / 0.653 jobs/s at `WORKER_CONCURRENCY` 1 / 2 / 4 / 8 per node | 20-job bursts, two rounds per setting, same two 2-core nodes | "Worker concurrency sweep — WORKER_CONCURRENCY 1/2/4/8 with per-stage timings" |
| Throughput knee | `WORKER_CONCURRENCY=4` per node (8 cluster slots), ~0.68 jobs/s pooled | same sweep | same section |
| Per-job `sandbox_run` p50 | 3.4 s at c=1, 18.5 s at c=8 | same sweep; one `Runner.Run` including inspect, create, start, wait, remove | same section |

Fixed limits: log capture is capped at 4 MiB per job ([`docs/spec.md`](docs/spec.md) §10),
request bodies at 128 KiB (§5), and the only writable path inside a job container is a
64 MiB tmpfs at `/tmp` ([`docs/spec.md`](docs/spec.md) §9).

## Development

```bash
# build
go build ./...

# format + vet (as CI runs it)
test -z "$(gofmt -l .)" && go vet ./...

# unit + DB tests (needs Postgres: docker compose up -d postgres)
go test -race -count=1 ./...

# integration proofs (Docker + MinIO; runc instead of runsc via build tag)
docker compose up -d postgres minio && docker compose up createbuckets
go test -race -count=1 -tags=integration ./...
```

DB-backed unit tests use `TEST_DATABASE_URL` if set, otherwise the compose DSN
(`postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable`), apply migrations
themselves, and skip when Postgres is unreachable. `make` targets mirror the commands
above (`make build`, `make test`, `make lint`, `make integration`, `make migrate`,
`make seed`, `make db-check`, `make tf-validate`, `make bench`).

## Docs

- [`docs/spec.md`](docs/spec.md) — API contract, job state machine, lease protocol, and
  isolation requirements.
- [`docs/architecture.md`](docs/architecture.md) — queue choice, at-least-once semantics,
  measured numbers, and bottlenecks.
- [`docs/plan.md`](docs/plan.md) — milestone plan and verification gates.
- [`docs/verification.md`](docs/verification.md) — recorded verification output.
- [`docs/self-hosted-runbook.md`](docs/self-hosted-runbook.md) — clean-host steps for the
  self-hosted two-node cluster.
- [`AGENTS.md`](AGENTS.md) — repository hard rules and conventions.

## Repository layout

```
cmd/api        HTTP edge (chi handlers, auth, metrics listener)
cmd/worker     Queue consumer and sandbox execution loop (+ one-shot reaper)
cmd/migrate    Schema migration runner
cmd/eval       Trajectory evaluation client
internal/api   Handlers, auth, rate limiting, errors, metrics
internal/store All SQL, leases, job state (pgx/v5)
internal/worker Worker loop, heartbeat, reclaim, sweep, metrics
internal/sandbox Docker isolation, container lifecycle, log capture
internal/objstore S3-compatible presigner and log sink
internal/config  Environment configuration
internal/testutil Postgres test fixtures
db/            Embedded migrations, seed SQL, validation SQL
tests/integration Failure-injection proofs (build tag: integration)
infra/oci      Terraform for the optional/legacy OCI Always Free deployment
scripts/       Host setup, seed, deploy, and failover helpers
systemd/       Service units for the deployed VMs
bench/k6       Load test
docs/          Spec, architecture, plan, verification
```

## License

[MIT](LICENSE)
