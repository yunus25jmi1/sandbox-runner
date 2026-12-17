# Metrics — Engineered Solutions Delivered

This file records the numerical results and the engineering changes delivered in this
repository from the Milestone 1 audit follow-up onward. All figures are measured from the
working tree and verification commands; no latency or throughput benchmark has been run
for this entry.

## Entry 1 — 2026-12-17: Milestone 1 audit gap fixes

### Summary

| Metric | Result |
|---|---:|
| Milestone 1 audit gaps fixed | 10 / 10 |
| Files changed or added | 22 |
| New files added | 5 |
| New test functions | 7 |
| New edge/negative test cases | 32 |
| Full test suite PASS entries | 201 (53 top-level, 148 subtest) |
| Failing tests | 0 |
| Skipped tests | 0 |
| Packages with passing tests | 6 / 6 |
| Repeated package runs (`-count=5`, `-race`) | 5 / 5 passed |
| Concurrency test runs (`-count=10`, `-race`) | 10 / 10 passed |
| Database migrations applied | 2 (`001_init`, `002_queued_not_started`) |
| Idempotent second migration run | 0 migrations applied |
| Schema constraints added after M1 gate | 1 (`jobs_queued_not_started`) |
| Lines added (tracked + new files) | 803 |
| Lines removed | 226 |
| Net lines added | 577 |

### Gap-by-gap results

| # | Gap found in audit | Engineering solution | Numerical outcome |
|---:|---|---|---|
| 1 | Dev seed tenant UUID differed from plan | Seeded `00000000-0000-0000-0000-000000000001` in `db/seed_dev.sql` | 1 / 1 canonical tenant ID; second seed run inserted 0 tenant and 0 key rows |
| 2 | `cmd/migrate` loaded worker env and logged text | Split `config.Load()` / `config.LoadWorker()` / `config.DatabaseURL()`; migrate uses JSON `slog` | 0 worker-only env vars parsed by migrate; invalid `WORKER_CONCURRENCY=0` and `LEASE_TTL=not-a-duration` migration exit 0 with JSON output |
| 3 | Image allowlist accepted path traversal refs | Validate registry host and every repository path component | 5 / 5 malformed path cases rejected (`..`, `.`, `...`, `//`, trailing `/`); 9 / 9 image allowlist cases pass |
| 4 | Schema did not enforce `started_at IS NULL` for queued jobs | Added forward migration `002_queued_not_started.sql` | 1 / 1 invalid queued `started_at` update rejected by `jobs_queued_not_started` |
| 5 | UUID check accepted uppercase and was duplicated in 2 packages | Created single `internal/ids.ValidUUID` predicate | 2 call sites reduced to 1 implementation; uppercase UUID path returns `404 not_found`; 9 / 9 UUID cases pass |
| 6 | Unused `Server.Serve` duplicated `cmd/api` server lifecycle | Removed unused method; `cmd/api` owns both listeners and shutdown | 42 duplicate server-lifecycle lines removed; 1 lifecycle owner |
| 7 | `requireAuth` used raw logger field and could panic with nil logger | Log through `s.logger()` fallback | 1 nil-logger DB-error path now returns `500` without panic |
| 8 | `SubmitJob` conflict path used 2 separate queries without one snapshot | Load `payload_hash` and existing job columns in 1 statement | 2 queries reduced to 1; `EXPLAIN ANALYZE` uses `jobs_idempotency_unique` index scan |
| 9 | JSON `null` silently became empty strings or numeric defaults | Strict raw JSON decoding plus `optionalInt`; reject `null` for non-nullable fields, allow `stdin: null` | 9 / 9 new `null` validation cases return `422 validation_failed`; canonical `stdin: null` replay remains valid |
| 10 | `CompleteJob` deferred field validation to PostgreSQL; reclaim kept stale log metadata | Pre-SQL terminal completion validation; clear 3 log fields (`log_object_key`, `log_bytes`, `log_truncated`) on requeue | 8 / 8 invalid completion combinations rejected before SQL; 3 / 3 log fields cleared after requeue |

### Additional engineering delivery

- **Test isolation race fixed at root cause:** parallel `internal/store` and `internal/api`
  packages shared one database, allowing global `ClaimJobs` / `ReclaimExpired` calls to
  pick up another package's fixtures. Extracted `testutil.ScratchDatabase` and added
  package-local scratch databases for `internal/store` and `internal/worker`.
  - Result: 0 sleeps added, 0 timeouts raised, full `go test ./...` green across repeated
    `-race` runs.
- **Contract change handled safely:** `001_init.sql` was not edited after the M1 gate;
  the queued-`started_at` invariant was added as migration 002. No HTTP response shape or
  exported store function signature changed.
- **Verification evidence:** full commands, observed output, contract-change protocol
  output, and the discovered test-isolation fix are recorded in `docs/verification.md`.

### Verification snapshot

```text
go run ./cmd/migrate
  applied: ["001_init","002_queued_not_started"]
  second run: no migrations applied
make seed && make seed
  first run:  INSERT 0 1 / INSERT 0 1
  second run: INSERT 0 0 / INSERT 0 0
make db-check
  exit 0
go test -race -count=1 ./...
  ok internal/api, internal/config, internal/ids, internal/sandbox, internal/store, internal/worker
  201 PASS entries, 0 FAIL, 0 SKIP
go test -race -count=10 ./internal/store/ -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'
  ok sandbox-runner/internal/store 5.115s
go test -race -count=5 ./internal/store/ ./internal/api/ ./internal/worker/
  all passed
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
  exit 0
```

### File footprint

- **Modified tracked files:** 17
- **New files:** 5
  - `db/migrations/002_queued_not_started.sql`
  - `internal/config/config_test.go`
  - `internal/ids/uuid.go`
  - `internal/ids/uuid_test.go`
  - `internal/store/main_test.go`
- **Test files touched:** 7
- **Documentation updated:** `docs/spec.md`, `docs/verification.md`, `metrics.md`
