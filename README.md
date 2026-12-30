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

```
client ──HTTP──> cmd/api ──SQL──> PostgreSQL 17 (lease queue)
                                      │  SELECT ... FOR UPDATE SKIP LOCKED
                                      ▼
                                 cmd/worker ──> internal/sandbox ──> Docker + runsc
                                      │
                                      └──> S3-compatible store (logs, 4 MiB cap)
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
under gVisor: the recorded `WORKER_CONCURRENCY` 1/2/4/8 sweep saturates at 4 per node
(~0.68 jobs/s pooled on two 2-core non-KVM hosts), and the 1,000-iteration 8 rps k6 run
completed 154 iterations with `http_req_failed` 0. See
[`docs/verification.md`](docs/verification.md) for the recorded numbers.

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
