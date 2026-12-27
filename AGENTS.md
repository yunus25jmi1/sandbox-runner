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

## graphify

This project has a knowledge graph at graphify-out/ with god nodes, community structure, and cross-file relationships.

Rules:
- When graphify-out/graph.json exists, use the graph before your first grep, search or source-file read for a codebase question, and put this rule in every subagent prompt that explores code. For a precise structural lookup, run a terse `file:line` command — `graphify def NAME`, `graphify callers NAME` / `graphify callees NAME` (add `--depth 3` for callers of callers), `graphify chain FROM TO`, `graphify importers FILE`, `graphify tests NAME`, or `graphify outline FILE`; `callers` already cross-checks with rg, so do not grep again to confirm. Use `graphify query "<question>"` for a broad question about how a feature spans files. Read raw files only for the lines these commands point to. Use `graphify path "<A>" "<B>"` for relationships and `graphify explain "<concept>"` for focused concepts. When the answer is under a Markdown heading, `graphify section "<heading>"` prints that section's text, so the .md need not be opened. These return a scoped subgraph, usually much smaller than GRAPH_REPORT.md or raw grep output.
- If graphify-out/wiki/index.md exists, use it for broad navigation instead of raw source browsing.
- Read graphify-out/GRAPH_REPORT.md only for broad architecture review or when query/path/explain do not surface enough context.
- After modifying code, run `graphify update .` to keep the graph current (AST-only, no API cost).
- A committed graphify-out/graph.json is rewritten whole on every build, so a large diff to it in a pull request is expected. Do not flag it as churn or suggest skipping the graph rebuild or its hooks.
