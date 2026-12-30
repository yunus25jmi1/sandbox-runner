# sandbox-runner

Sandboxed distributed job execution: Go 1.27 + PostgreSQL 17 + Docker; OCI Always Free target.

## Commands (run from repo root)
- Build: `go build ./...`
- Unit + DB tests: `docker compose up -d postgres && go test -race -count=1 ./...`
- Integration (Docker, MinIO): `docker compose up -d && go test -race -count=1 -tags=integration ./...`
- Lint: `test -z "$(gofmt -l .)" && go vet ./...`
- Migrate: `go run ./cmd/migrate` (`DATABASE_URL` required)
- Seed dev tenant: `make seed`
- API: `go run ./cmd/api`
- Worker: `go run ./cmd/worker`
- Terraform: `make tf-validate` (pinned Docker image; no local install required)
- Benchmark: `make bench` (pinned k6 image)
- Compose reset: `docker compose down -v`

## Layout
- `cmd/api` HTTP edge; `cmd/worker` queue consumer; `cmd/migrate` schema runner.
- `internal/store` owns all SQL and lease logic. `internal/sandbox` owns Docker isolation. `internal/api` owns handlers. `internal/worker` owns the loop. `internal/objstore` owns S3-compatible logs. `internal/testutil` holds test-only DB fixtures.
- `db/migrations` is embedded via `db/embed.go`; `tests/integration` holds failure-injection proofs.
- `infra/oci` Terraform; `bench/k6` load tests; `docs` spec, plan, architecture.

## Conventions
- Go stdlib + chi. pgx/v5 only; no ORM. Contexts on every DB and Docker call.
- SQL only in `internal/store`; handlers never touch pgx directly.
- Errors wrapped with `%w`; API codes are stable and documented in `docs/spec.md`.
- `log/slog` JSON to stderr. Prometheus names prefixed `sandbox_`; no tenant/job labels.
- Tests are table-driven. Integration tests use `//go:build integration`.
- One task at a time from `docs/plan.md`; record the verification output.

## Hard rules
- Never skip `-race`. Never add sleeps or raise timeouts to hide flakiness; find the race (`root-cause`).
- Never patch symptoms; fix the root cause.
- Run `blast-radius` before editing `db/migrations/001_init.sql`, any HTTP shape, or any store signature.
- No Redis/Kafka/ORM, no speculative abstractions, no unrequested features.
- Postgres is the source of truth; execution is at-least-once, never exactly-once.
- Job containers run under the gVisor runtime (`runsc`) once M3-T5b lands; the runtime is an explicit constructor argument, never a silent default. Either way: `--network=none`, read-only rootfs, cap-drop ALL, no-new-privileges, non-root, explicit CPU/memory/PIDs limits, hard timeout, no bind mounts, log driver none. A deployed worker with no registered `runsc` fails at startup; never fall back to runc.
- Never log secrets or full job payloads. Cap captured logs at 4 MiB.
- `tmpdeps/` only resolved the skeleton dependency set. Delete it in M1-T1; later tasks add a dependency with a pinned `go get` when they first import it.
