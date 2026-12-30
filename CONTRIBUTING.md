# Contributing

Thanks for helping improve sandbox-runner. Please open an issue or a focused pull request;
small, well-verified changes are the easiest to review.

## Build, lint, and test

Run these from the repository root. They match CI and [`AGENTS.md`](AGENTS.md).

```bash
# Start Postgres for the DB-backed tests
docker compose up -d postgres

# Build
go build ./...

# Format and vet
test -z "$(gofmt -l .)" && go vet ./...

# Unit + DB tests (always -race)
go test -race -count=1 ./...

# Integration proofs (Docker + MinIO, runc via build tag)
docker compose up -d postgres minio
docker compose up createbuckets
go test -race -count=1 -tags=integration ./...
```

DB tests read `TEST_DATABASE_URL` and fall back to
`postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable`. They apply migrations
once per process and skip when the database is unreachable, so start Postgres first if you
want the store tests to actually run. `make test`, `make lint`, and `make integration` wrap
the same commands.

## Rules every PR must respect

From `AGENTS.md`:

- **Always `-race`.** Never run or add tests without it.
- **Never add sleeps or raise timeouts to hide flakiness.** Find and fix the race.
- **Fix root causes, not symptoms.**
- **PostgreSQL is the source of truth.** Execution is at-least-once, never exactly-once.
- **No Redis, Kafka, or ORM.** Go stdlib + chi, pgx/v5 only. SQL lives in `internal/store`.
- Job containers stay hardened: `--network=none`, read-only rootfs, `cap-drop ALL`,
  `no-new-privileges`, non-root, explicit CPU/memory/PIDs limits, hard timeout, no bind
  mounts, log driver `none`, `runsc` runtime with no silent fallback to `runc`.
- Never log secrets or full job payloads. Captured logs are capped at 4 MiB.
- API error codes are stable and documented in `docs/spec.md`.
- Run `blast-radius` before changing `db/migrations/001_init.sql`, any HTTP response
  shape, or any store signature.

## Pull requests and commits

- Keep each PR focused on one change; avoid unrelated refactors.
- Write commit subjects in the imperative mood with a short conventional prefix, for
  example `fix: reclaim expired leases before claim` or `docs: add quickstart`.
- Format checks, `go vet`, and tests must pass. Paste the command output of what you ran
  in the PR description.
- Update `docs/spec.md` (or the relevant doc) when you change an API shape, error code, or
  behaviour.
- Do not commit secrets, `.env`, `terraform.tfvars`, `backend.hcl`, or state files.

## Reporting bugs and vulnerabilities

Open a GitHub issue for bugs and feature requests using the templates. Do not report
security vulnerabilities in a public issue — follow [`SECURITY.md`](SECURITY.md).
