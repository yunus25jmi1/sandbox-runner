# Implementation Plan — sandbox-runner

**Status**: approved — 2026-12-03 (revision 3); revised 2026-12-28 (revision 4: gVisor
runtime, M3-T5b); revised 2026-12-30 (revision 5: OCI dropped, self-hosted 2-node
deployment target). Implementation proceeds one task at a time; stop at the end of every
milestone for review.
**Inputs**: `AGENTS.md`, `docs/spec.md`, `db/migrations/` (`001_init.sql` was already
applied and lifecycle-verified against PostgreSQL 17; the proof is committed in
`db/validation/001_lifecycle.sql`; `002_queued_not_started.sql` was added after the M1
gate).
**Rules**: one task at a time, in order. Every task ends with its exact Verify command
pasted into `docs/verification.md`. Stop at the end of every milestone for review.

Revision 3 folds in a 24-finding review plus two follow-up audits: three corrections,
six blind spots, and four settled decisions. §5.5 maps every item to the task that fixes
it. Nothing below is implemented yet; M1-T1 starts implementation.

> Tooling note: the named skills (`superpowers/writing-plans`, `karpathy-guidelines`,
> `blast-radius`, `root-cause`, `production-paranoia`) are not installed in this
> environment. Their intent is encoded concretely below as §0.3 (blast radius) and §0.4
> (root cause), and as the M2-T6 review checklist, so the rules stay executable rather
> than aspirational.

---

## 0. Execution model

### 0.1 Per-task loop

1. Read the task's **Files** and **Scope**. Touch nothing else.
2. If the task changes any `db/migrations/*.sql`, an HTTP shape, or a store signature,
   run the **contract-change protocol** (§0.3) first and paste its output into
   `docs/verification.md` under the task heading.
3. Write the smallest implementation that satisfies Scope, plus table-driven tests.
4. Run the task's **Verify** command verbatim.
5. On failure, run the **failure protocol** (§0.4). Never add a sleep and never raise a
   timeout to make a test pass.
6. Append to `docs/verification.md`: date, task id, command, exit status, and the
   relevant output lines (pass counts, key assertions). Then commit nothing (the user
   commits) and stop if the task closed a milestone.

### 0.2 Definition of done (every task)

- Every file in **Files** exists and compiles; no file outside the list is modified.
- The exact **Verify** command exits 0 on a clean checkout of the task's state.
- Go tasks additionally pass `test -z "$(gofmt -l .)" && go vet ./...`.
- Only the pinned `go get` named in the task, if any. No other new dependency.
- No secret, raw API key, full job payload, or env value is logged.
- Nothing from a later task is implemented "while we're here".

### 0.3 Contract-change protocol (blast-radius substitute)

Run before touching any `db/migrations/*.sql`, any request/response JSON shape, or any
exported `internal/store` signature.

```bash
# 1. Who breaks? Every caller of the symbol / every reader of the field.
rg -n '<symbol-or-field>' --glob '!docs/plan.md'
# 2. Schema impact (if SQL): constraints, indexes, query plans.
docker compose exec -T postgres psql -U sandbox -d sandbox -c '\d+ jobs'
docker compose exec -T postgres psql -U sandbox -d sandbox -c \
  "EXPLAIN (ANALYZE, BUFFERS) <the affected statement>;"
# 3. Contract docs and fixtures updated in the same task.
rg -n '<field>' docs/spec.md bench/k6 tests || true
```

Rules:

- Before the M1 gate, schema edits are allowed but require `docker compose down -v` and a
  re-migrate so no one keeps a stale schema.
- After the M1 gate, never edit `001_init.sql`; add `db/migrations/002_<name>.sql` (the
  first is `002_queued_not_started.sql`).
- An HTTP shape change updates `docs/spec.md` and `bench/k6` in the same task.
- Any store signature change updates every caller and its tests in the same task, then
  runs the relevant test file at `-count=10` to catch ordering bugs.
- A malformed path UUID maps to `404 not_found` and a malformed body maps to
  `422 validation_failed`. Never let a malformed UUID reach Postgres (`22P02` → `500`),
  and v1 has no `400` path.
- One env name per concept: `ALLOWED_IMAGE_PREFIXES` in code, `.env.example`, Terraform,
  and the spec. No `IMAGE_ALLOWLIST` alias.

### 0.4 Failure protocol (root-cause substitute)

On any failing test, flaky test, or leaked container:

1. Capture the full output. Do not re-run to "see if it passes".
2. Database state: `select * from jobs order by created_at desc limit 5;`,
   `select * from pg_locks join pg_stat_activity using (pid) where not granted;`,
   `select pid, state, wait_event_type, wait_event, query from pg_stat_activity;`.
3. Container state: `docker ps -a --filter label=app=sandbox-runner`,
   `docker inspect <id>`, `docker logs <id>`, `docker events --since 5m`.
4. Reproduce: `go test -race -count=20 -run '<test name>' ./<pkg>/`.
5. If it hangs or races, send SIGQUIT to the test binary for a goroutine dump.
6. Identify the ordering, guard, context, or isolation bug. Fix that. Add a regression
   test that fails before the fix.
7. Record root cause and fix in `docs/verification.md`.

Banned: `time.Sleep` in a test to await state, raising `-timeout`, `t.Skip` on a
flaky test, retrying a container run.

### 0.5 Locked decisions

These were settled during design; a task that needs to change one must say so explicitly
and justify it in the task's verification entry.

| # | Decision | Reason |
|---|---|---|
| 1 | Job and tenant IDs are `string` UUIDs; SQL binds `$1::uuid`. | No `google/uuid` dependency; handlers never import pgx. |
| 2 | `store.Migrate(ctx context.Context, conn *pgx.Conn, fsys fs.FS) ([]string, error)`. | A dedicated `*pgx.Conn` (not a pooled conn) so the session advisory lock cannot leak into the pool. |
| 3 | `schema_migrations(version text primary key, applied_at timestamptz not null)`. | Duplicate `001_init` must be a no-op, as proven in M0 validation. |
| 4 | Advisory lock `pg_advisory_lock(hashtext('sandbox_runner_migrations'))` per run. | Two concurrent `cmd/migrate` or test processes must not race. |
| 5 | One transaction per migration file, `pgx.QueryExecModeSimpleProtocol`. | Multi-statement files cannot run through the extended protocol. |
| 6 | Store tests live in `package store_test`. | Forces the exported API to be sufficient; no test-only back doors. |
| 7 | `internal/testutil` opens a real database, migrates once per process, seeds, and exposes `ForceExpire`. | `go test -race ./...` has no separate migrate step. |
| 8 | Worker depends on concrete `*store.Store` plus a two-method `Runner` interface (`Run`, `Sweep`). | Testable without a queue abstraction; reaping is an explicit operation, not a side effect. |
| 9 | API owns validation, defaults, and the canonical payload hash; store owns persistence and uniqueness only. | One place decides what a valid job is. |
| 10 | M1 `GET /v1/jobs/{id}/logs` returns `409 logs_not_ready`; M2 swaps it for a `302` behind a one-method `LogPresigner`. | Spec-compliant early, no dead endpoint. |
| 11 | Body >128 KiB → `413 request_too_large`; `Content-Type` not JSON → `415 unsupported_media_type`. | Bounded parsing; already in `docs/spec.md`. |
| 12 | Docker log demux is a local ~40-line reader for the 8-byte header format, unit-tested. | Avoids depending on `stdcopy`'s import path. |
| 13 | `Heartbeat` requires an active (`lease_expires_at > now()`) lease; `CompleteJob` guards on id+worker+attempt+status only. | A late completion from an expired-but-unreclaimed lease is harmless; a re-claim bumps `attempts` and invalidates the old worker. |
| 14 | Terminal failures carry `failure_reason`; `exit_code` stays null except for `nonzero_exit`. | Matches `jobs_exit_terminal` and `jobs_failed_reason` constraints. |
| 15 | `ALLOWED_IMAGE_PREFIXES`, matched on path-segment boundaries (so `alpine` allows `alpine` and `alpine/x`, never `alpine-evil`). | Raw string-prefix matching is a bypass; one env name everywhere stops drift. |
| 16 | `Job` carries `LogObjectKey *string`; the claim path returns `ClaimedJob{Job; Env map[string]string; Stdin []byte}`. | The worker needs env/stdin values that the API must never serialize. |
| 17 | Malformed path UUID → `404 not_found`; malformed or unknown-field body → `422 validation_failed`. | A raw `$1::uuid` bind would surface as a 500; v1 has no 400. |
| 18 | `sandbox.Sweep(ctx, keep func(ContainerRef) (bool, error)) error` is the only reaping primitive. | Three callers (claim, reclaim-exhausted, startup/periodic) need different keep rules, not three APIs. |
| 19 | `Runner.Run` inspects and removes its container before returning `Result`. | No container may outlive the report of its outcome; no remove-after-`CompleteJob` race. |
| 20 | The heartbeat stays alive through the log upload (bounded 10s) and stops after `CompleteJob`. | A slow upload must not let the lease expire mid-completion. |
| 21 | Images are pre-pulled; `ImageInspect` before create; missing image → `sandbox_error`. | No pull in the run path; no unbounded network work while holding a lease. |
| 22 | Log cap is `head + marker + tail <= 4 MiB`; the marker counts against the budget. | "2 MiB head + 2 MiB tail + marker" is over 4 MiB. |
| 23 | Metric `method` is normalized to the closed set `GET|POST|HEAD|OTHER`. | A raw method label is unbounded cardinality. |
| 24 | M0 lifecycle proof is committed as `db/validation/001_lifecycle.sql` (wrapped in `BEGIN`/`ROLLBACK`) and run by `make db-check`. | A proof in `/tmp` is not reproducible; rollback keeps it re-runnable. |
| 25 | `WORKER_CONCURRENCY` is configurable per node, default `1`. | M3-T6 may raise it only with recorded before/after numbers. |
| 26 | Job images are pinned to multi-arch manifest-list digests. | A per-arch digest breaks the ARM worker with `exec format error`. |
| 27 | Job containers run under gVisor (`runsc`); a worker with no registered `runsc` fails at startup and never falls back to `runc`. | Docker shares the host kernel; gVisor serves job syscalls in a userspace kernel, supports arm64, and needs no KVM. Firecracker and Kata need KVM, which OCI VM shapes do not expose (M3-T5b). |

### 0.6 Environment and tooling

`terraform`, `k6`, `psql`, and `shellcheck` are not installed on this host. All are run
through pinned Docker images; no local install is part of any task.

- Postgres: compose service `postgres` (`postgres:17-alpine`), user/password/db `sandbox`.
- Terraform: `hashicorp/terraform:1.9.8`, invoked with
  `--user "$(id -u):$(id -g)" -e HOME=/tmp` and a repo bind mount; `init -backend=false`
  for validation, `validate`, `fmt -check -recursive`.
- k6: `grafana/k6:0.54.0` with `--network host` against a local API.
- shellcheck: `koalaman/shellcheck:v0.10.0`.
- MinIO client: pinned `minio/mc` release tag.
- psql: `docker compose exec -T postgres psql -U sandbox -d sandbox`.
- `make` targets wrap all of the above so the commands below stay short.

---

## Milestone 1 — API + PostgreSQL Lease Queue (Local)

Goal: a job can be submitted over HTTP, deduplicated by idempotency key, claimed exactly
once by concurrent claimers, heartbeated, and reclaimed after lease expiry. No Docker
execution yet.

**Gate**: `go test -race -count=1 ./...` passes, including idempotency collisions and a
concurrent-claim test with zero double-claims.

### M1-T1 — Bootstrap, compose, and the migration runner

**Files**

- Create `docker-compose.yml` — `postgres` service only (MinIO arrives in M2-T3):
  `postgres:17-alpine`, `POSTGRES_USER/PASSWORD/DB=sandbox`, port `5432:5432`, named
  volume `pgdata`, `healthcheck: pg_isready -U sandbox -d sandbox`.
- Create `Makefile` — `up`, `down`, `reset`, `migrate`, `seed`, `db-check`, `build`,
  `test`, `lint`, `tf-validate`, `bench`. Each target is one command, no shell pipelines
  with hidden state. `db-check` runs `psql -v ON_ERROR_STOP=1 -f
  db/validation/001_lifecycle.sql` (no `-1`; the file owns its transaction).
- Create `.env.example` — `DATABASE_URL`, `LISTEN_ADDR`, `METRICS_ADDR`,
  `ALLOWED_IMAGE_PREFIXES=alpine` (ships with the dev default; deny-by-default for
  anything not listed).
- Create `.gitignore` — `.env`, `dist/`, `bin/`, `*.tfstate*`, `.terraform/`,
  `backend.hcl`, `terraform.tfvars`.
- Create `db/validation/001_lifecycle.sql` — the M0 proof, committed and re-runnable:
  wrapped in `BEGIN`/`ROLLBACK`, seeds a throwaway tenant, and asserts claim, the
  stale-completion zero-row guard, double-expiry `lease_exhausted`, and idempotent
  replay. The rollback is what makes it safe to run against the dev database twice.
- Create `docs/verification.md` — heading plus the M0 validation record, naming the
  committed proof and the command that runs it.
- Create `db/embed.go` — `//go:embed migrations/*.sql` into `var Migrations embed.FS`.
- Create `cmd/migrate/main.go` — reads `DATABASE_URL` (fails fast if unset), opens one
  `pgx.Connect`, calls `store.Migrate`, logs applied versions at `slog.Info`, exits 1 on
  error.
- Create `internal/config/config.go` — `Load() (Config, error)` with `Getenv` and
  explicit defaults; `DatabaseURL` is required and never logged.
- Create `internal/store/migrate.go` — `Migrate(ctx, *pgx.Conn, fs.FS) ([]string, error)`:
  advisory lock, `create table if not exists schema_migrations`, read sorted
  `migrations/*.sql` via `fs.Glob`, skip applied versions, apply each unapplied file in
  one transaction with `pgx.QueryExecModeSimpleProtocol`, insert the version row in that
  same transaction, release the lock. It returns the versions applied by this call so
  `cmd/migrate` can log them (the earlier `error`-only shape could not satisfy that).
- Delete `tmpdeps/` and run `go mod tidy`.

**Scope**

Bootstrap only. No HTTP, no pool, no job SQL. The migration runner is the only logic.
A file whose name is already in `schema_migrations` is skipped, never re-run.

**Verify**

```bash
docker compose up -d --wait postgres   # --wait avoids racing the migrate binary (no sleep)
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go run ./cmd/migrate
make db-check                   # committed M0 proof; must exit 0 and leave no rows
go run ./cmd/migrate            # must apply nothing
docker compose exec -T postgres psql -U sandbox -d sandbox -Atc \
  'select version from schema_migrations order by version'
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

Pass: second run logs zero applied versions; the query prints exactly `001_init` and
`002_queued_not_started` (002 was added after the M1 gate, so the current embedded set
prints both); `make db-check` exits 0 and leaves no tenants, keys, or jobs behind; build,
vet, and gofmt are clean.

**Done when** the migration is idempotent, `tmpdeps/` is gone, and `go build ./...`
succeeds after `go mod tidy`.

---

### M1-T2 — Store: pool, auth, submit, get

**Files**

- Create `internal/store/store.go` — `type Store struct { pool *pgxpool.Pool }`,
  `Open(ctx, dsn string) (*Store, error)` (`MaxConns: 10`), `Close()`, `Ping(ctx)`.
- Create `internal/store/models.go` — `Tenant{ID, Name string}`,
  `Job{ID, TenantID, Status, Image, Argv []string, EnvKeys []string, HasStdin bool,
  TimeoutSeconds, CPUMillis, MemoryMB, PIDsLimit int, Attempts, MaxAttempts int,
  ExitCode *int, FailureReason *string, LogObjectKey *string, LogBytes *int64,
  LogTruncated bool, CreatedAt, StartedAt, FinishedAt, LeaseExpiresAt *time.Time}`.
  `EnvKeys`/`HasStdin` are the API view; the worker-only
  `ClaimedJob{Job; Env map[string]string; Stdin []byte}` also lives here and is never
  serialized to a response.
- Create `internal/store/errors.go` — `ErrNotFound`, `ErrIdempotencyConflict`,
  `ErrUnauthorized` (wrapped with `%w`, matched with `errors.Is`).
- Create `internal/store/tenants.go` — `Authenticate(ctx, rawKey string) (Tenant, error)`:
  `sha256` the raw key, select on `api_keys.key_hash` joined to `tenants`, reject
  `revoked_at is not null`.
- Create `internal/store/jobs.go` — `SubmitParams` (tenant, idempotency key, payload
  hash `[32]byte`, image, argv, env, stdin, limits, max attempts);
  `SubmitJob(ctx, SubmitParams) (Job, bool, error)` returning `(job, created, err)`.
  Implementation: `insert ... on conflict (tenant_id, idempotency_key) do nothing
  returning *`; on zero rows select the existing row and compare `payload_hash` — equal
  → `(job, false, nil)`, different → `ErrIdempotencyConflict`.
  `GetJob(ctx, tenantID, jobID string) (Job, error)` — validate both IDs as canonical
  UUIDs with a local `validUUID` helper (no new dependency) and return `ErrNotFound`
  *before* any SQL, so a malformed path ID can never reach a `$1::uuid` cast (`22P02`).
  Otherwise `$1::uuid` casts and tenant-scoped `where`, mapping no rows to `ErrNotFound`.
- Create `internal/testutil/db.go` — `NewDB(t *testing.T) *store.Store` (skips unless
  `TEST_DATABASE_URL` is set, defaulting to the compose DSN), `MigrateOnce` guarded by
  `sync.Once`, `SeedTenant`, `SeedAPIKey`, `ForceExpire(t, jobID)` which sets
  `lease_expires_at = now() - interval '1 second'`. External `testutil_test` is not used;
  the package is test-only support.
- Create `internal/store/tenants_test.go`, `internal/store/jobs_test.go` in
  `package store_test`.

**Scope**

Four methods and their SQL. No lease logic. `SubmitJob` must be safe under concurrent
identical inserts (the unique constraint decides the winner, the loser re-reads).

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/store/ -run 'TestAuthenticate|TestSubmitJob|TestGetJob'
go test -race -count=10 ./internal/store/ -run 'TestSubmitJobConcurrentIdempotency'
```

Pass: identical-key replay returns `created=false` and the same ID in all 10 runs;
different-hash replay returns `ErrIdempotencyConflict`; a foreign tenant's job returns
`ErrNotFound`; a malformed ID (`not-a-uuid`) returns `ErrNotFound` without a database
error; a revoked key returns `ErrUnauthorized`.

**Done when** all four assertions hold at `-count=10` with `-race`.

---

### M1-T3 — Store: lease claim, heartbeat, completion, reclaim

**Files**

- Create `internal/store/lease.go` — the only file allowed to contain lease SQL:
  - `ClaimJobs(ctx, workerID string, limit int, ttl time.Duration) ([]ClaimedJob, error)`
    — the validated CTE (`for update skip locked`, `status='queued' and attempts <
    max_attempts`, `order by created_at, id`, `status='leased'`, `attempts = attempts +
    1`, `lease_expires_at = now() + ttl`) returning the full row including decoded `env`
    and `stdin`; those two values live only inside `ClaimedJob` and are never serialized.
  - `MarkRunning(ctx, jobID, workerID string, attempt int) error`.
  - `Heartbeat(ctx, jobID, workerID string, attempt int, ttl time.Duration) error` —
    updates only when `lease_expires_at > now()`; zero rows → `ErrNotFound`.
  - `Completion{JobID, WorkerID string; Attempt int; Status string; ExitCode *int;
    FailureReason *string; LogObjectKey *string; LogBytes *int64; LogTruncated bool}` and
    `CompleteJob(ctx, Completion) error` — guard `id + worker_id + attempts + status in
    ('leased','running')`; zero rows → `ErrNotFound`.
  - `ReclaimExpired(ctx context.Context) ([]ReclaimResult, error)` — single statement,
    `requeued` when `attempts < max_attempts` (clears worker/lease/started_at), else
    terminal `failed` with `lease_exhausted`, `finished_at = now()`.
- Create `internal/store/lease_test.go` — `package store_test`.
- Extend `internal/testutil/db.go` — `SeedJobs(t, n int)`.

**Scope**

Lease SQL only, exactly as validated in M0. No background goroutine, no ticker — the
worker loop in M2 owns scheduling.

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/store/
go test -race -count=10 ./internal/store/ -run 'TestClaimConcurrent|TestReclaim'
```

Required cases:

- 16 goroutines × 5 claims over 200 queued jobs: every job claimed exactly once, zero
  duplicates, zero missed.
- Claiming past `max_attempts` never returns the row.
- `CompleteJob` with a stale worker or stale attempt affects zero rows.
- `ClaimJobs` returns the job's `Env` and `Stdin` values (worker input), not `EnvKeys`.
- `Heartbeat` after `ForceExpire` returns `ErrNotFound`.
- Reclaim with budget left → `queued`, `worker_id`/`lease_expires_at`/`started_at` null.
- Reclaim at budget → `failed`, `lease_exhausted`, `finished_at` set.

**Done when** the concurrency test passes 10 consecutive `-race` runs.

---

### M1-T4 — API core: submit, get, logs stub, health

**Files**

- Create `internal/api/server.go` — `Server` struct holding `*store.Store` and
  `*slog.Logger`; `New(...)`, `Handler() http.Handler`, `http.Server` with
  `ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 30s`, `IdleTimeout: 60s`;
  graceful shutdown on `SIGINT`/`SIGTERM`. (T5 adds metrics; M2-T3 adds the presigner —
  both are additive fields, not placeholders now.)
- Create `internal/api/router.go` — chi router: `Use(RequestID, recoverer,
  slogRequestLog)` (a panic-recovery middleware that writes the `500 internal`
  envelope and logs the request with its request ID — either the recoverer runs inside
  the request logger, or a custom recover middleware logs the request itself; never
  chi's default plain-text `Recoverer`); routes `POST /v1/jobs`, `GET /v1/jobs/{id}`,
  `GET /v1/jobs/{id}/logs`, `GET /healthz`; custom `NotFound` and `MethodNotAllowed`
  handlers that call `writeError` (`404 not_found` and `405 method_not_allowed`) so
  every router-level error uses the spec envelope.
- Create `internal/api/errors.go` — `writeError(w, status, code, message, details)` with
  the spec envelope; code constants including `not_found`, `method_not_allowed`,
  `internal`, and the remaining spec §8 codes.
- Create `internal/api/params.go` — `jobIDParam(r) (string, bool)`: extracts the path ID,
  validates it as a canonical UUID, and writes `404 not_found` (returning false) when it
  is malformed. `jobs.go` and `logs.go` both use it; a malformed ID never reaches the
  store or Postgres.
- Create `internal/api/auth.go` — bearer middleware; `Authenticate`; 401 `unauthorized`;
  tenant placed in request context.
- Create `internal/api/jobs.go` — decode with `http.MaxBytesReader(128<<10)`; 415 unless
  `Content-Type` is `application/json`; strict `json.Decoder` (`DisallowUnknownFields`);
  413 on `*http.MaxBytesError`; validate `Idempotency-Key` (1–128 printable ASCII),
  `image` against the digest regex + `ALLOWED_IMAGE_PREFIXES` matched on path-segment
  boundaries of the repo part before `@` (so `alpine` allows `alpine` and `alpine/x`,
  never `alpine-evil`), and every bound from `docs/spec.md` §5 in the handler itself —
  `argv` ≤ 64 elements and ≤ 64 KiB, `env` ≤ 64 keys and ≤ 64 KiB, `stdin` ≤ 64 KiB,
  plus the numeric ranges — so oversized input gets `422 validation_failed`, never a DB
  constraint error; apply defaults;
  canonicalize (sorted env keys, nil-vs-empty `argv`/`env` normalized) and `sha256` the
  canonical bytes; `SubmitJob`; 201 on created, 200 on replay, 409
  `idempotency_conflict` on hash mismatch. Responses are built from an explicit
  `JobResponse` DTO — `store.Job` is never marshaled directly (it carries `tenant_id`
  and `log_object_key`). `GET /v1/jobs/{id}` uses `jobIDParam`, so `not-a-uuid` is a
  404.
- Create `internal/api/logs.go` — M1 stub: `409 logs_not_ready` when
  `log_object_key is null`; 404 for unknown/foreign job and for a malformed path UUID.
  No presigning in M1; M2-T3 replaces the body of this one handler.
- Create `internal/api/health.go` — `Ping` with a 2s context; 200 `{"status":"ok"}` or
  503 `{"status":"unavailable"}`.
- Create `cmd/api/main.go` — config, `store.Open`, `api.New`, listen, shutdown.
- Create `internal/api/api_test.go` — `httptest` against the real store and test DB.
- `go get github.com/go-chi/chi/v5@v5.5.0`.

**Scope**

No rate limit, no metrics, no job listing. API never migrates and never owns SQL.
`GET /v1/jobs/{id}` returns the spec's job object (`env_keys`, `has_stdin`; no values).

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/api/
go build ./cmd/api && go vet ./... && test -z "$(gofmt -l .)"
```

Required cases: 201 create; 200 identical replay (same body); 409 different hash;
422 per validation rule (bad digest, non-allowlisted image, out-of-range timeout, bad
key header, malformed JSON, unknown field, `argv` 65 elements or > 64 KiB, `env` 65 keys
or > 64 KiB, `stdin` > 64 KiB — v1 has no 400); 401 missing/unknown/revoked key; 413
oversized body; 415 wrong content type; 404 unknown job, cross-tenant job, and
`not-a-uuid` on both `GET /v1/jobs/{id}` and `/logs` (assert the body code is
`not_found`, never a 500); 404 envelope for an unknown route; 405 `method_not_allowed`
envelope for a wrong method on an existing route; 500 `internal` envelope for a panicking
handler plus a request log entry for that request; 409 logs for a job with no log; 200
healthz. Every job
response is unmarshaled into `map[string]json.RawMessage` and its key set is asserted
equal to the exact 20 keys in `docs/spec.md` §8 — no `tenant_id`, `log_object_key`,
`payload_hash`, `idempotency_key`, `env` values, or `stdin`, and no missing key.

**Done when** all cases pass at `-race` and the binary starts, serves, and shuts down on
SIGTERM.

---

### M1-T5 — Rate limit, metrics, seed

**Files**

- Create `internal/api/ratelimit.go` — per-tenant `rate.Limiter` in a mutex-guarded map
  keyed by tenant ID; applied to `POST /v1/jobs` only; 429 `rate_limited` with
  `Retry-After: 1`; defaults 10 rps / burst 20, overridable by env for the deterministic
  test.
- Create `internal/api/metrics.go` — a private `prometheus.Registry`; counters/histograms
  from `docs/spec.md` (`sandbox_http_requests_total{method,route,status}`,
  `sandbox_http_request_duration_seconds`, `sandbox_jobs_submitted_total{result}`);
  route label uses the chi pattern, never the raw path; `method` is normalized to the
  closed set `GET|POST|HEAD|OTHER`; no tenant or job labels. Middleware records status
  and duration.
- Update `internal/api/router.go` — install `metricsMiddleware` globally and the
  per-tenant limiter on `POST /v1/jobs` only; `/healthz` and all GETs stay unlimited.
- Update `internal/api/server.go` — expose the registry's metrics handler so
  `cmd/api/main.go` can serve `/metrics` on the separate listener.
- Create `internal/api/ratelimit_test.go`, `internal/api/metrics_test.go`.
- Create `db/seed_dev.sql` — idempotent: tenant
  `00000000-0000-0000-0000-000000000001` name `dev`; api key
  `sha256('dev-key-change-me')` = `57c8139db7290a9064aa57837c951138a32df40cca3aca526319f55651368823`.
- Update `Makefile` — `seed` target pipes the file through
  `docker compose exec -T postgres psql -U sandbox -d sandbox -v ON_ERROR_STOP=1`.
- Update `cmd/api/main.go` — start `/metrics` on a **separate** listener
  (`METRICS_ADDR`, default `:9090`), never on the public listener.
- Update `.env.example` — `METRICS_ADDR`, `RATE_LIMIT_RPS`, `RATE_LIMIT_BURST`.
- `go get golang.org/x/time@v0.16.0 github.com/prometheus/client_golang@v1.25.0`.

**Scope**

Limit POST only. Metrics are process-local. The seed is dev-only and must be safe to run
twice (`on conflict do nothing`).

**Verify**

```bash
docker compose up -d postgres
make seed && make seed
docker compose exec -T postgres psql -U sandbox -d sandbox -Atc \
  "select count(*) from tenants where name='dev';
   select count(*) from api_keys k join tenants t on t.id = k.tenant_id
    where t.name='dev';"
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/api/ ./internal/store/
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

Pass: seed twice → `1` and `1`; a test configured with `RATE_LIMIT_RPS=0` and
`RATE_LIMIT_BURST=0` gets 429 on every `POST /v1/jobs` immediately (a zero-burst limiter
never admits, so this is deterministic without sleeping); `GET /v1/jobs/{id}` is not rate
limited; `/metrics` serves the `sandbox_http_requests_total` series with a route-pattern
label and a `method` label in `GET|POST|HEAD|OTHER`.

**Done when** seeded dev key authenticates, 429s are deterministic, and metric labels
contain no tenant or job ID.

---

### M1-T6 — Milestone 1 gate

**Files**

- Update `docs/verification.md` (all M1 entries, full gate output).
- Fix only defects the gate exposes; record each with §0.4.

**Scope**

Run the whole gate and a manual smoke test. Do not begin M2 work.

**Verify**

```bash
docker compose up -d postgres
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export TEST_DATABASE_URL="$DATABASE_URL"
export ALLOWED_IMAGE_PREFIXES='alpine'          # path-segment match: alpine, alpine/x
export LISTEN_ADDR='127.0.0.1:8080' METRICS_ADDR='127.0.0.1:9090'
go run ./cmd/migrate
make seed
go test -race -count=1 ./...
go test -race -count=10 ./internal/store/ -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'
test -z "$(gofmt -l .)" && go vet ./...

# Resolve the multi-arch manifest-list digest; never invent one.
DIGEST=$(docker buildx imagetools inspect alpine:3.20 --format '{{json .Manifest.Digest}}' | tr -d '"')
test -n "$DIGEST"

# Manual smoke against the seeded dev key. Readiness is a bounded poll, not a blind sleep.
go build -o /tmp/sandbox-api ./cmd/api
/tmp/sandbox-api & API_PID=$!
trap 'kill "$API_PID" 2>/dev/null || true' EXIT
for _ in $(seq 1 100); do
  curl -fsS -o /dev/null localhost:8080/healthz && break
  sleep 0.1
done
KEY='dev-key-change-me'
BODY="{\"image\":\"alpine@$DIGEST\",\"argv\":[\"sh\",\"-c\",\"true\"],\"timeout_seconds\":30}"
BODY2="{\"image\":\"alpine@$DIGEST\",\"argv\":[\"sh\",\"-c\",\"true\"],\"timeout_seconds\":60}"
post() { curl -sS -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -H "Idempotency-Key: $1" -d "$2" localhost:8080/v1/jobs; }
get() { curl -sS -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $KEY" "localhost:8080$1"; }
resp=$(curl -sS -w '\n%{http_code}' -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: smoke-1' -d "$BODY" localhost:8080/v1/jobs)
JOB_ID=$(printf '%s' "$resp" | head -1 | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
printf '%s\n' "$resp" | tail -1                     # 201
post smoke-1 "$BODY"                                # 200
post smoke-1 "$BODY2"                               # 409
get "/v1/jobs/$JOB_ID"                              # 200
get "/v1/jobs/not-a-uuid"                           # 404 not_found, never 500
get "/v1/jobs/$JOB_ID/logs"                         # 409
docker ps -a --filter label=app=sandbox-runner      # must be empty
```

Pass: every command exits 0; the smoke prints exactly `201 200 409 200 404 409`; the
`not-a-uuid` body is `{"error":{"code":"not_found",...}}` and the API logs no `22P02`; no
response body contains `tenant_id`, `env`, or `stdin`; no containers exist.

**Done when** the gate is green, `docs/verification.md` is complete, and the milestone is
reported for review. **Stop here.**

## Milestone 2 — Docker Sandbox + Failure-Injection Proofs (Local)

Goal: a worker executes claimed jobs in a locked-down container and the system survives a
worker being SIGKILLed mid-job. Proofs are automated and deterministic.

**Gate**: `go test -race` integration tests prove (1) SIGKILL of Worker 1 mid-job → lease
expiry → clean completion by Worker 2, and (2) a memory bomb and a fork bomb are killed by
cgroups while a concurrent healthy job still succeeds. Then the production-paranoia review
in M2-T6 is signed off.

Determinism rule for this milestone: tests never sleep to wait for state. They poll with a
bounded deadline (`require.Eventually`-style helper with a 30s ceiling) and they force
lease expiry through `testutil.ForceExpire` or a 2s TTL, never by waiting out a 60s lease.

### M2-T1 — Sandbox runner (Docker, no worker yet)

**Files**

- Create `internal/sandbox/spec.go` — `Spec{Image string; Argv []string; Env []string;
  Stdin []byte; Timeout time.Duration; CPUMillis int; MemoryMB int; PIDsLimit int;
  JobID string; Attempt int}` and a pure `config(spec) (container.Config,
  container.HostConfig)` builder that sets every isolation flag **and the three labels
  `app=sandbox-runner`, `sandbox.job_id=<job id>`, `sandbox.attempt=<n>`** — the labels
  `Sweep` lists by. Pure function → unit testable without Docker.
- Create `internal/sandbox/runner.go` — `Runner` with `Run(ctx, Spec) (Result, error)`:
  `ImageInspect` first (missing image → `Result` with `sandbox_error`, **never pull**),
  create, attach before start, start, wait, enforce deadline, force-kill on deadline,
  inspect for `OOMKilled`, **remove the container before returning on every path**.
- Create `internal/sandbox/container.go` — `client` construction from `DOCKER_HOST` with
  API version negotiation; `ContainerRef{ID, JobID string; Attempt int}` and
  `Sweep(ctx, keep func(ContainerRef) (bool, error)) error` — list by label
  `app=sandbox-runner`, read `sandbox.job_id`/`sandbox.attempt`, call `keep`, remove every
  rejected container. `Sweep` is the sole reaping primitive; there is no
  `RemoveStale`.
- Create `internal/sandbox/logs.go` — bounded capture with
  `len(head)+len(marker)+len(tail) <= 4 MiB`, where `tail = 4 MiB - len(head) -
  len(marker)`; the truncation marker counts inside the budget;
  `LogResult{Bytes []byte; Truncated bool; Total int64}`.
- Create `internal/sandbox/demux.go` — `demux(r io.Reader, stdout, stderr io.Writer)`
  parsing the 8-byte frame header (stream byte + big-endian uint32 length).
- Create `internal/sandbox/result.go` — `Result{ExitCode int; OOMKilled bool;
  TimedOut bool; Log LogResult}` plus `FailureReason() *string` implementing the spec's
  precedence: timeout > OOMKilled > exit 0 → nil > nonzero → `nonzero_exit` > Docker
  error → `sandbox_error`.
- Create `internal/sandbox/runner_test.go`, `demux_test.go`, `logs_test.go`,
  `container_test.go` (fake lister for `Sweep`).
- Update `docs/spec.md` §10 — the budget rule above was applied in revision 3; M2-T1
  implements exactly it and must not drift from the spec text.
- `go get github.com/moby/moby/client@v0.6.3`.

**Scope**

Exactly the flags in `AGENTS.md`: `NetworkMode=none`, `ReadonlyRootfs=true`,
`CapDrop=ALL`, `SecurityOpt=no-new-privileges:true`, `User=65534:65534`,
`Memory` and `MemorySwap` equal, `NanoCPUs`, `PidsLimit`, tmpfs
`/tmp:rw,noexec,nosuid,size=64m`, `Init=true`, `AutoRemove=false` (needed to read
`OOMKilled`), `LogConfig{Type: "none"}`, no binds, no devices, no port bindings.
No worker, no store, no S3. `Run` never pulls an image: the caller pre-pulls and the
runner fails fast with `sandbox_error` when `ImageInspect` cannot find it. `Run` owns
container removal so no caller can complete a job while its container still exists
(`docs/spec.md` §9).

**Verify**

```bash
go test -race -count=1 ./internal/sandbox/
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

Pass: `TestConfigIsolation` asserts every flag in the table above from the pure builder
and all three labels (`app=sandbox-runner`, `sandbox.job_id`, `sandbox.attempt`);
`TestDemux` covers split frames across `Read` boundaries and both streams; `TestLogCap`
asserts a 5 MiB stream yields `len(head)+len(marker)+len(tail) <= 4 MiB` with the head and
tail preserved (the marker is inside the budget, not on top of it); `TestSweepKeep` drives
the keep predicate with a fake lister and asserts only rejected containers are removed;
`TestResultPrecedence` covers the six precedence combinations.

**Done when** the builder test enumerates all isolation flags and the demuxer test passes
on a `bytes.Reader` that returns one byte at a time.

---

### M2-T2 — Worker loop

**Files**

- Create `internal/worker/worker.go` — `Worker{store *store.Store; runner Runner;
  cfg Config; log *slog.Logger}` with the loop: claim up to `Concurrency` jobs, then for
  each job run the **claim-path `Sweep`** with
  `keep = func(ref) { return ref.JobID != job.ID || ref.Attempt == job.Attempts }` —
  every other job's container survives; only stale attempts of the claimed job die
  before create — then `MarkRunning` (sets `status='running'` and `started_at` before
  `Runner.Run`'s image inspect/container create/container start, so failures before
  container start still record `started_at`), start heartbeat ticker (15s), `Runner.Run`
  (which removes its own container), upload logs **while the heartbeat is still alive** bounded
  by `LOG_UPLOAD_TIMEOUT` (10s), `CompleteJob` with the guarded attempt, **then** stop
  the heartbeat — and nothing after it. On heartbeat error: cancel the run context,
  discard the result, skip `CompleteJob`, and clean up with a fresh context.
- Create `internal/worker/reclaim.go` — 20s ticker calling `ReclaimExpired`, incrementing
  `sandbox_leases_reclaimed_total{outcome}`, then `Sweep` **only when
  `outcome == "exhausted"`** with
  `keep = func(ref) { return ref.JobID != reclaimedJobID }` — remove every container for
  the exhausted job, touch no other job. A requeued job is left alone here; a queued job
  owns no container, so its container is removed by the startup/periodic sweep (job is
  `queued`) and, if the job is claimed again, by the next claimant's claim-path sweep.
- Create `internal/worker/sweep.go` — startup sweep plus a periodic
  `SWEEP_INTERVAL` (60s) ticker that closes the crash-between-complete-and-remove
  window: for each container, `GetJobByID` and keep it only if the job exists,
  `job.Status` is `leased` or `running`, and `ref.Attempt == job.Attempts`; remove
  otherwise (missing job, terminal job, queued job, or stale attempt).
- Create `internal/worker/metrics.go` — `sandbox_jobs_claimed_total`,
  `sandbox_job_duration_seconds`, `sandbox_job_failures_total{failure_reason}`; separate
  registry exposed on `WORKER_METRICS_ADDR` (default `:9091`).
- Create `cmd/worker/main.go` — config, store, runner, signal handling, graceful
  shutdown: stop claiming, wait for in-flight runs, then exit.
- Create `internal/worker/worker_test.go` — `fakeRunner` implementing the two-method
  `Runner` interface (`Run`, `Sweep`); tests drive claim/complete/reclaim/sweep against
  the real test DB.
- Update `internal/store` — add `GetJobByID(ctx, jobID string) (Job, error)`; a malformed
  UUID returns `ErrNotFound` before SQL (run §0.3 for the new exported method).
- Update `internal/config/config.go` — `LEASE_TTL` (60s), `HEARTBEAT_INTERVAL` (15s),
  `RECLAIM_INTERVAL` (20s), `SWEEP_INTERVAL` (60s), `LOG_UPLOAD_TIMEOUT` (10s),
  `WORKER_POLL_INTERVAL` (1s), `WORKER_CONCURRENCY` (1), `WORKER_METRICS_ADDR`,
  `ALLOWED_IMAGE_PREFIXES`.
- Update `.env.example`.
- Validation in `internal/config/config.go` (and `config_test.go`) — `LoadWorker` must
  reject `WORKER_POLL_INTERVAL <= 0` (zero/negative must NOT be accepted; a zero poll
  interval stops claiming), require `LEASE_TTL > 0` and
  `0 < HEARTBEAT_INTERVAL < LEASE_TTL`, and require positive values for the other
  configured intervals (`RECLAIM_INTERVAL`, `SWEEP_INTERVAL`, `LOG_UPLOAD_TIMEOUT`).
  Tests cover zero poll interval, heartbeat >= lease TTL, and heartbeat <= 0. Test
  configs use short positive intervals (e.g. `LEASE_TTL=2s`, `HEARTBEAT_INTERVAL=500ms`,
  `RECLAIM_INTERVAL=500ms`, `SWEEP_INTERVAL=500ms`, `WORKER_POLL_INTERVAL=100ms`)
  instead of zero to disable tickers — zero is rejected, not a disable switch.

**Scope**

One queue consumer loop. No abstraction over the queue, no in-memory buffer, no
exactly-once claims. `Concurrency` defaults to 1; the code takes `limit = free slots` but
does not implement a scheduler. The heartbeat outlives the log upload so a slow object
store cannot let the lease expire mid-upload; it is stopped only after `CompleteJob`.
Container reaping is split by outcome so the claiming worker — the only party that knows
the current attempt — owns the claim-path reap. A `queued` job owns no container (no
worker, no lease), so the startup/periodic sweep removes containers for queued jobs too,
not just terminal or missing ones.

Every worker store call (`ClaimJobs`, `ReclaimExpired`, `MarkRunning`, `Heartbeat`,
`CompleteJob`) runs with a bounded context/deadline (e.g., a per-call timeout derived
from the loop context) so a stalled Postgres cannot hang heartbeat or `stopHeartbeat`,
completion, or shutdown indefinitely. A heartbeat timeout takes the lease-loss/cancel
path: cancel the run context, skip `CompleteJob`, and clean up with a fresh bounded
context. Verification must use bounded contexts and fakes/stalled-DB tests, no sleeps.

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/worker/ ./internal/store/
go build ./cmd/worker && go vet ./...
```

Pass: a fake-runner success path yields `succeeded` with `exit_code=0`; a non-zero exit
yields `failed` + `nonzero_exit`; a `ForceExpire` during a run causes the completion to be
a no-op and the reclaim path to requeue; a heartbeat error cancels the run and completes
**nothing** (the job stays `running` for the reclaim path); the claim-path `Sweep` keeps
every other job's container and removes only stale attempts of the claimed job; reclaim
calls `Sweep` only for `outcome == "exhausted"` and removes only that job's containers;
the startup/periodic sweep removes containers for missing, terminal, queued, and
stale-attempt jobs and keeps one only when the job exists, is `leased` or `running`, and
`ref.Attempt == job.Attempts` (the "live" case); in particular a container for a queued
job is removed; SIGTERM during a run waits for it and completes it; a stalled store call
bounded by its deadline takes the timeout path rather than hanging the loop; config
validation rejects `WORKER_POLL_INTERVAL=0` and `-1s`, `HEARTBEAT_INTERVAL=0`, `-1s`, and
`LEASE_TTL` or greater, and non-positive
`LEASE_TTL`/`RECLAIM_INTERVAL`/`SWEEP_INTERVAL`/`LOG_UPLOAD_TIMEOUT`; no goroutine is left
running (assert with a `runtime.NumGoroutine` baseline check after the loop exits).

**Done when** every case passes at `-race` and shutdown leaves no goroutine running.

---

### M2-T3 — Object storage and real log endpoints

**Files**

- Create `internal/objstore/s3.go` — minio-go client, path-style, `PutLog(ctx, key,
  io.Reader, size int64) error`, `PresignGet(ctx, key string, ttl time.Duration)
  (string, error)`; bucket from config; errors wrapped.
- Create `internal/objstore/s3_test.go` — skipped unless `S3_ENDPOINT` is set.
- Update `docker-compose.yml` — `minio` (`minio/minio` pinned release, `server /data`,
  `9000:9000`) and a one-shot `createbuckets` service using pinned `minio/mc` that creates
  `sandbox-logs` idempotently.
- Update `internal/config/config.go` + `.env.example` — `S3_ENDPOINT`, `S3_ACCESS_KEY`,
  `S3_SECRET_KEY`, `S3_BUCKET`, `S3_REGION`, `S3_USE_SSL`, `LOG_PRESIGN_TTL` (5m).
- Update `internal/api/logs.go` — if a `LogPresigner` is configured and
  `log_object_key` is set, respond `302` to the presigned URL; otherwise `409
  logs_not_ready`.
- Update `internal/api/server.go`, `cmd/api/main.go` — inject the presigner.
- Update `internal/worker/worker.go`, `cmd/worker/main.go` — optional one-method
  `LogSink`; upload **while the heartbeat is still alive**, bounded by
  `LOG_UPLOAD_TIMEOUT`; stop the heartbeat after `CompleteJob`; if upload fails, complete
  with a nil `log_object_key` and log at `Warn` (never fail the job for a log upload).
- Update `internal/api/api_test.go` — presign path with a fake presigner.
- Update `Makefile` — `integration` target.
- `go get github.com/minio/minio-go/v7@v7.4.1`.

**Scope**

Logs only. Keys are `logs/{tenant_id}/{job_id}.log`. No lifecycle rules locally (M3 owns
the 30-day rule in OCI). MinIO is dev-only. The MinIO round-trip lives in
`internal/objstore/s3_test.go` and runs under `-tags=integration` with `S3_ENDPOINT`
set; there is no duplicate `tests/integration/objstore_test.go`.

**Verify**

```bash
docker compose up -d
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go test -race -count=1 ./internal/objstore/ ./internal/api/
go test -race -count=1 -tags=integration ./internal/objstore/
```

Pass: an object round-trips byte-for-byte; the presigned URL is fetched with plain
`http.Get` and returns the body; a job with a log key returns 302; a job without one
returns 409; a failed upload still yields a `succeeded` job with a null log key.

**Done when** the 302 path is exercised end-to-end against MinIO and the upload-failure
path is covered by a test that injects a sink error.

---

### M2-T4 — Failure injection: SIGKILL of Worker 1

**Files**

- Create `tests/integration/helpers_test.go` — `//go:build integration`; `buildBinaries(t)`
  (`go build -race` of `cmd/api` and `cmd/worker` into `t.TempDir()`),
  `startWorker(t, env...)` returning
  cmd + stderr buffer, `waitForJob(t, store, id, predicate)` with a 30s deadline,
  `freePort()`, `assertNoSandboxContainers(t)`, and `alpineDigest(t)` resolving the
  **multi-arch manifest-list** digest once via
  `docker buildx imagetools inspect alpine:3.20` (never a hardcoded amd64 digest — the
  M3 benchmark runs on ARM64).
- Create `tests/integration/lease_failover_test.go` — `//go:build integration`,
  `TestWorkerSIGKILLLeaseFailover`.

**Scope**

One test, one job. Environment for both workers:
`LEASE_TTL=2s`, `HEARTBEAT_INTERVAL=500ms`, `RECLAIM_INTERVAL=500ms`,
`SWEEP_INTERVAL=500ms`, `WORKER_POLL_INTERVAL=100ms`, `WORKER_METRICS_ADDR=127.0.0.1:0`,
`S3_ENDPOINT=`. Job: `alpine@<multi-arch digest from alpineDigest(t)>`, argv
`sh -c 'sleep 5'`, `max_attempts=2`. Image is pulled once in the test setup with an
explicit deadline so the test does not measure pull time.

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run TestWorkerSIGKILLLeaseFailover -v
```

Pass, in order:

1. Worker 1 claims; job reaches `running` with `attempts=1` (polled, not slept).
2. Test sends `SIGKILL` to Worker 1's process (no graceful shutdown).
3. Worker 2 starts; the lease expires; the reclaim scan requeues the job.
4. Worker 2 claims at `attempts=2` and the job ends `succeeded`, `exit_code=0`,
   `finished_at` set.
5. Worker 2's claim-path sweep removes the attempt-1 container before creating its own
   and leaves every other job's container alone (keep predicate:
   `ref.JobID != job.ID || ref.Attempt == 2`).
6. Worker 2's stderr contains no `DATA RACE`.

**Done when** the test passes 3 consecutive `-count=1` runs and leaves zero containers.

---

### M2-T5 — Failure injection: OOM and fork bomb

**Files**

- Create `tests/integration/isolation_test.go` — `//go:build integration`,
  `TestOOMKilled`, `TestForkBombIsolated`, `TestConcurrentJobUnaffected`.

**Scope**

Two abusive jobs plus one healthy concurrent job. All jobs `max_attempts=1` so a kill is
terminal, not retried.

- OOM: `alpine@<multi-arch digest>`, `memory_mb=64`, argv
  `["awk", "BEGIN{while(1){s=s \"xxxxxxxxxxxxxxxx\"; a[NR++]=s}}"]` — awk is PID 1, so
  the cgroup kill marks the container `OOMKilled`.
- Fork bomb: `alpine@<multi-arch digest>`, `pids_limit=32`, `timeout_seconds=5`, argv
  `["sh", "-c", "f(){ f | f & }; f; exec sleep 60"]` — the `exec sleep 60` keeps PID 1
  alive so the pids cgroup, not a quick exit, is what trips the `timed_out` deadline.
- Healthy: `alpine@<multi-arch digest>`, `["sh", "-c", "sleep 1; exit 0"]`, started
  before the bombs.

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run 'TestOOMKilled|TestForkBomb|TestConcurrentJobUnaffected' -v
```

Pass: OOM job → `failed` + `oom_killed`; fork bomb → `failed` + `timed_out` (the pids
cgroup starves the bomb and the deadline fires; `sandbox_error`/`nonzero_exit` are
accepted alternates only if the daemon reports the cgroup kill that way); healthy job →
`succeeded` with `exit_code=0`; the worker process is still alive and serves `/metrics`;
zero containers remain.

**Done when** both bombs are terminal, the healthy job is unaffected, and no container
leaks.

---

### M2-T6 — Production-paranoia review and milestone gate

**Files**

- Create `docs/reviews/m2-production-paranoia.md` — one row per item below with
  `pass` / `fixed in <commit>` / `accepted risk`.
- Update `docs/verification.md`.
- Fix only issues the review finds; each fix gets a §0.4 root-cause entry.

**Review checklist** (this is the `production-paranoia` substitute)

Lease and correctness:
- Every completion is guarded by id + worker + attempt + status.
- A stale worker can never overwrite a re-claimed job (covered by T3/T4 tests).
- Reclaim cannot double-requeue a row (single UPDATE, `where lease_expires_at < now()`).
- `attempts` is incremented exactly once per claim.

Resources and shutdown:
- Every Docker call takes a context with a deadline.
- Worker SIGTERM waits for in-flight runs and stops claiming.
- Containers are removed on success, failure, timeout, and heartbeat loss.
- No goroutine leak after loop exit.

Security:
- Isolation flags verified by test, not by comment.
- No secrets, API keys, env values, or full payloads in logs.
- Log capture capped at 4 MiB and marked truncated.
- Image digest regex and allowlist enforced server-side.

Data and observability:
- Claim query uses `jobs_claim_idx` (check `EXPLAIN`); no seq scan on `jobs`.
- Reclaim query uses `jobs_lease_expiry_idx`.
- Metric labels are bounded (route pattern, not path; no tenant/job).
- `/metrics` is not reachable from the public listener.

Revision-2 additions:
- A malformed path UUID returns `404 not_found` on every route and never a 500.
- The 4 MiB log budget includes the truncation marker (head + marker + tail).
- Every error response, including router-level 404/405 and recovered handler panics,
  uses the stable JSON error envelope.
- Every store/DB call (claim, reclaim, mark-running, heartbeat, complete) runs with a
  bounded context/deadline; a stalled DB cannot block worker shutdown or drain.
- Reaping is split by outcome: claim-path sweep (stale attempts of the claimed job),
  reclaim-exhausted sweep (containers of the exhausted job), and a startup/periodic
  sweep for the crash-between-complete-and-remove window that removes containers for
  missing, terminal, queued, and stale-attempt jobs (keeping only when the job exists,
  is `leased` or `running`, and `ref.Attempt == job.Attempts`).
- The heartbeat outlives the log upload and is stopped after `CompleteJob`.
- Images are pre-pulled and inspected; `Run` never pulls.
- Every test image uses a multi-arch manifest-list digest.
- `deploy.sh` never prints secrets or PAR URLs.

**Verify**

```bash
docker compose up -d
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go test -race -count=1 ./...
go test -race -count=1 -tags=integration ./...
test -z "$(gofmt -l .)" && go vet ./...
docker ps -a --filter label=app=sandbox-runner   # must be empty
```

**Done when** everything is green, the review file has no open `fail` rows, and the
milestone is reported for review. **Stop here.**

## Milestone 3 — Self-Hosted 2-Node Cluster + Multi-Node Benchmark

Goal: the same binaries run on a self-hosted two-node cluster (node-1: PostgreSQL 17,
API, and worker; node-2: worker) and survive a cross-node worker kill. The Terraform in
`infra/oci` stays in the repo as an optional/legacy OCI deployment path and is not on the
critical path.

**Gate**: every job container created under the gVisor `runsc` runtime on both nodes; a
cross-node SIGKILL failover between the two workers in which the killed worker stays
masked until the surviving node completes attempt 2; a k6 run of 1,000 submissions
recording throughput, p50/p99 API latency, and `queue_to_marked_running` latency (queue
to `MarkRunning`).

### M3-T0 — Settled decisions

These were the open questions in revision 1; they are now settled. The tasks below assume
these answers.

1. **Operator access to private VMs — OCI Bastion (STANDARD).** Managed session + SSH
   port-forward; no extra VM, so the 3-VM / ~141 GB topology is preserved. No
   operator-CIDR public SSH rule and no ephemeral public IPs.
2. **TLS certificate source — operator-supplied.** PEM + key in sensitive Terraform
   variables (`oci_load_balancer_certificate`). No ACME client in v1.
3. **Secrets — accepted in state and cloud-init for v1.** This includes `db_password`,
   `api_key_hash`, and the Object Storage customer secret key. v2 hardening is OCI Vault
   or Instance Principals, never a self-hosted Vault. Secrets are never printed by
   `apply` or `deploy.sh`.
4. **Deploy topology — API and ARM-2 are stateless and may be replaced.** ARM-1 holds
   Postgres and is updated in place over SSH, never replaced. Postgres is a single node;
   no HA in v1.
5. **Worker concurrency — `WORKER_CONCURRENCY` default `1`.** It is bumped only in M3-T6,
   and only if `queue_to_marked_running` latency bottlenecks the 8 rps k6 target, with
   before/after numbers recorded in `docs/verification.md`.
6. **Sandbox runtime — gVisor `runsc`, adopted in M3-T5b.** The M2 isolation flags stay;
   only the runtime changes. Docker alone shares the host kernel, which is the residual
   risk for tenant-supplied images. gVisor's `systrap` platform runs inside a VM without
   KVM and publishes arm64 compatibility; Firecracker and Kata both require KVM, which
   OCI VM shapes do not expose, so they cannot meet the Always Free target. The runtime
   is not an env knob: a missing `runsc` is a startup error, never a silent fall back to
   `runc`. M3-T6 records the measured overhead.

For every M3 task below, `make tf-validate` must also pass `terraform fmt -check`.

### M3-T1 — Terraform scaffold and remote state

**Files**

- Create `infra/oci/versions.tf` — `required_version >= 1.9`, `hashicorp/oci` pinned.
- Create `infra/oci/providers.tf` — `oci` provider from `tenancy_ocid`, `user_ocid`,
  `fingerprint`, `private_key_path`, `region`, `compartment_ocid`.
- Create `infra/oci/backend.tf` — S3-compatible backend pointed at OCI Object Storage
  (`endpoints.s3`, `skip_region_validation`, `skip_credentials_validation`,
  `skip_requesting_account_id`, `skip_s3_checksum`); config supplied by
  `backend.hcl` (gitignored, example committed).
- Create `infra/oci/variables.tf` — the tenancy/provider inputs plus `ssh_public_key`,
  `operator_cidr`, `allowed_image_prefixes`, `cert_pem`, `cert_key_pem` (sensitive).
- Create `infra/oci/terraform.tfvars.example`, `infra/oci/backend.hcl.example`.
- Create `infra/oci/bootstrap/` — creates the state bucket and the app IAM
  user/group/policy/customer secret key, with local state only.
- Create `infra/oci/README.md` — one-page runbook: bootstrap → backend → plan → apply,
  and the single-operator rule (no state locking).
- Update `Makefile` — `tf-fmt`, `tf-init`, `tf-validate`, `tf-plan`, `tf-apply`, all via
  the pinned Terraform image with `--user "$(id -u):$(id -g)" -e HOME=/tmp`.
- Update `.gitignore` — `.terraform/`, `*.tfstate*`, `backend.hcl`, `terraform.tfvars`.

**Scope**

Scaffold and state only. No network, compute, or LB resources yet. Remote state is
S3-compatible with no locking: document that exactly one operator applies at a time.

**Verify**

```bash
make tf-validate
```

Pass: `terraform fmt -check -recursive` and `terraform validate` both report success
inside the container; `tfstate` files are untracked.

**Done when** `make tf-validate` is green on the scaffold and `bootstrap/` is documented.

---

### M3-T2 — Network, security lists, flow logs, bastion

**Files**

- Create `infra/oci/network.tf` — VCN `10.0.0.0/16`; public subnet `10.0.1.0/24`
  (LB only), private subnet `10.0.2.0/24` (everything else); IGW, NAT gateway, Service
  Gateway for Object Storage; route tables per subnet.
- Create `infra/oci/security.tf` — NSGs `nsg-lb`, `nsg-api`, `nsg-worker`, `nsg-db`,
  `nsg-bastion` with exactly these rules:
  - `nsg-lb`: ingress 80 and 443 from `0.0.0.0/0`; egress 8080 to `nsg-api`.
  - `nsg-api`: ingress 8080 from `nsg-lb`, **ingress 22 from `nsg-bastion`**; egress
    5432 to `nsg-db`, 443 to the OCI Services CIDR (Object Storage via Service Gateway),
    and **443 to `0.0.0.0/0` through the NAT Gateway** (cloud-init `apt-get`).
  - `nsg-worker`: **ingress 22 from `nsg-bastion`** only; egress 5432 to `nsg-db`, 443
    to OCI Services, and **443 to `0.0.0.0/0` through the NAT Gateway** (cloud-init
    `apt-get`, `docker pull`).
  - `nsg-db`: ingress 5432 from `nsg-api` and `nsg-worker` only, **ingress 22 from
    `nsg-bastion`**; no egress.
  - `nsg-bastion`: ingress 22 from `operator_cidr`; egress 22 to `nsg-api`,
    `nsg-worker`, `nsg-db`. **The egress rule alone is not enough in OCI: each target
    NSG must also admit 22 from `nsg-bastion`, or Bastion sessions time out.**
  The VCN's default security list has no ingress; no private node has a public IP.
  Private nodes reach the internet only through the NAT Gateway; the Service Gateway
  gives Object Storage access, never general egress.
- Create `infra/oci/bastion.tf` — `oci_bastion_bastion` (STANDARD), target subnet
  private, allowed CIDR = `operator_cidr`.
- Create `infra/oci/logging.tf` — VCN flow log on the private subnet into a logging log
  group; `oci_sch_service_connector` to the flow-log bucket in `storage.tf`.
- Create `infra/oci/storage.tf` — flow-log bucket.
- Create `infra/oci/outputs.tf` — VCN, subnet, NSG, and bastion OCIDs.

**Scope**

Network and logging only. No compute. No ingress on the private subnet beyond NSG rules.

**Verify**

```bash
make tf-validate
```

**Done when** validate is green and `terraform plan` (run in T6, not here) shows no
public IP on any compute resource.

---

### M3-T3 — Compute and cloud-init

**Files**

- Create `infra/oci/compute.tf` — 1 `VM.Standard.E2.1.Micro` (API, private),
  2 `VM.Standard.A1.Flex` 1 OCPU / 6 GB (ARM-1, ARM-2, private), each with a 47 GB boot
  volume (total 141 GB < 200 GB cap); Ubuntu 24.04 image via data source filtered by
  shape. User data is `base64encode(templatefile("${path.module}/cloud-init/<file>.yaml",
  {db_password = var.db_password, api_key_hash = var.api_key_hash}))` — never
  `file(...)`, which would ship the placeholders verbatim.
- Create `infra/oci/cloud-init/postgres-worker1.yaml` — installs PostgreSQL 17 from the
  PGDG repo, creates role/db, sets `listen_addresses` and `pg_hba` to the VCN CIDR only,
  installs the worker systemd unit and artifact download step. Worker env sets
  `WORKER_METRICS_ADDR=127.0.0.1:9091` so the metrics listener binds loopback only.
  **Does not run migrations** — `deploy.sh` runs `./migrate` before (re)starting the
  worker. Shell expansions inside the template are written `$${...}` so `templatefile`
  leaves them.
- Create `infra/oci/cloud-init/worker2.yaml` — PostgreSQL client only; worker unit;
  worker env sets `WORKER_METRICS_ADDR=127.0.0.1:9091` (loopback only); same
  `$${...}` rule.
- Create `infra/oci/cloud-init/api.yaml` — API unit; `DATABASE_URL` and
  `METRICS_ADDR=127.0.0.1:9090` (loopback only); same `$${...}` rule.
- Update `infra/oci/outputs.tf` — private IPs, instance OCIDs.
- Update `infra/oci/variables.tf` — `db_password` (sensitive), `api_key_hash`.

**Scope**

Three VMs, private, correct shapes and boot volumes. No LB, no TLS yet. Postgres listens
only on the private subnet and authenticates only API/worker NSG sources. Secrets are
interpolated into user data at plan time (accepted risk per M3-T0) and never printed.
The worker VMs install Docker Engine here; M3-T5b adds gVisor `runsc` to both worker
cloud-init templates and makes it the only job runtime.

**Verify**

```bash
make tf-validate
```

**Done when** validate is green and the planned boot volume total is 141 GB.

---

### M3-T4 — Release artifacts, systemd units, deploy script

**Files**

- Update `Makefile` — `release`: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` for
  `cmd/api`, `GOARCH=arm64` for `cmd/worker` and `cmd/migrate`, with
  `-ldflags "-X main.version=..."`; write `dist/` plus `dist/SHA256SUMS`.
- Create `scripts/deploy.sh` — uploads `dist/*` and `SHA256SUMS` to the artifacts bucket
  via pinned `mc` using a mode-600 `--env-file`; creates object PARs and writes them to a
  mode-600, gitignored `dist/pars.env`; **prints only the path**, never a URL. Runs
  `./migrate` on ARM-1 over Bastion SSH before restarting any worker. Uses
  `set -euo pipefail`. M3-T5b adds a `runsc` preflight: refuse to restart a worker whose
  Docker daemon does not list the runtime.
- Create `scripts/failover.sh` — the victim is ARM-2's worker, and ARM-1's worker stays
  stopped until after the kill so it cannot claim the job instead of ARM-2. ARM-2 is
  masked around the SIGKILL so `Restart=always` cannot bring it back or let it claim
  attempt 2; only ARM-1 can complete attempt 2:
  1. `systemctl stop sandbox-worker` on ARM-1 over Bastion SSH.
  2. Submit the long job through the LB.
  3. Poll the job row (psql on ARM-1) until ARM-2 reaches `running` at `attempts=1`
     (proves ARM-2 claimed it). Record `worker_id` and assert it identifies ARM-2:
     its `hostname:` prefix matches `hostname` on ARM-2 (the default `worker_id` is
     `hostname:pid`; if the unit env sets an explicit `WORKER_ID`, assert it matches
     ARM-2's configured value and not ARM-1's).
  4. `systemctl mask sandbox-worker` on ARM-2 while the unit is still active — mask
     only, never `--now`, because a graceful stop would let the worker drain and
     complete attempt 1 — then confirm `systemctl is-enabled sandbox-worker` reports
     `masked`. Now `systemctl kill -s SIGKILL sandbox-worker` on ARM-2. The masked unit
     cannot be restarted by `Restart=always`; assert it stays masked and not active and
     that its attempt-1 container is still on ARM-2's Docker daemon (`sandbox.job_id` =
     the job, `sandbox.attempt=1`). The orphan is not reaped: the worker is dead, so
     neither its startup sweep nor its periodic sweep runs, and the job is `running`
     at `attempts=1` with `ref.Attempt == job.Attempts`.
  5. Start ARM-1's worker.
  6. Poll the job row (psql on ARM-1) until `attempts=2`, `status='succeeded'`, and
     `exit_code=0`. Assert `worker_id` identifies ARM-1's worker: its `hostname:`
     prefix matches `hostname` on ARM-1 (or, with an explicit `WORKER_ID`, matches
     ARM-1's configured value) and it differs from the attempt-1 `worker_id`; capture
     both values. On every poll iteration also assert ARM-2's unit is not `active`
     and still `masked`, so only ARM-1 could claim and complete attempt 2; capture
     that evidence.
  7. Before unmasking, re-check ARM-2's daemon still holds the attempt-1 container for
     this job, proving the cross-VM SIGKILL left it orphaned and ARM-1 did not remove
     it.
  8. `systemctl unmask sandbox-worker` and `systemctl start sandbox-worker` on ARM-2.
     Its startup sweep reaps the terminal job's orphan. Poll each Docker daemon (ARM-1
     and ARM-2) for zero `app=sandbox-runner` containers, with a ceiling of
     `LEASE_TTL + RECLAIM_INTERVAL + SWEEP_INTERVAL + 30s` using the same env overrides
     the units are deployed with, so the test's short values apply. ARM-1's `Runner.Run`
     removes its own attempt-2 container; ARM-2's startup sweep (or its periodic sweep
     within the ceiling, if the startup sweep raced) removes the attempt-1 orphan now
     that the job is terminal.

  An `EXIT` trap unmasks and starts ARM-2's worker if the script aborts early, so a
  failed run does not leave ARM-2 masked.
- Create `systemd/sandbox-api.service`, `systemd/sandbox-worker.service` —
  `Restart=always`, `EnvironmentFile=/etc/sandbox/env`, `NoNewPrivileges=yes`,
  `ProtectSystem=strict`, dedicated user, no shell. `/etc/sandbox/env` is created by
  cloud-init/deploy with `install -m 0600 -o root -g root` (or equivalent): mode `0600`,
  owned `root:root` — systemd (PID 1) reads it as root, and the secrets it holds
  (`DATABASE_URL`, S3 credentials) must not be world-readable.
- Update `infra/oci/storage.tf` — artifacts bucket + object PARs.
- Update `.gitignore` — `dist/`, `*.par`.

**Scope**

Build and deploy only. ARM-1 updates in place (data); API and ARM-2 may be replaced.
No secrets in `dist/`, in `deploy.sh`, or in stdout. PAR URLs are capability secrets,
so they are written to a mode-600 file, never echoed. `/etc/sandbox/env` is mode `0600`
and owned `root:root` on every VM; both API and worker metrics listeners stay on
loopback (`METRICS_ADDR=127.0.0.1:9090`, `WORKER_METRICS_ADDR=127.0.0.1:9091`).
Cross-VM reaping is impossible
(each VM has its own Docker daemon). While ARM-2 is masked its worker does not run, so
neither its startup sweep nor its periodic sweep can reap the attempt-1 orphan during
the job; the SIGKILL leaves that container orphaned on ARM-2's daemon. After ARM-1 has
completed attempt 2 and ARM-2 is unmasked and started, ARM-2's startup sweep removes
the terminal job's orphan (or its periodic sweep within the poll ceiling if the startup
sweep raced); ARM-1's `Runner.Run` removes its own attempt-2 container.

**Verify**

```bash
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 scripts/deploy.sh scripts/failover.sh
make release
file dist/api-linux-amd64 dist/worker-linux-arm64
make tf-validate
# On each VM (API, ARM-1, ARM-2) over Bastion SSH:
stat -c '%a %U %G' /etc/sandbox/env   # -> 600 root root
```

Pass: shellcheck exits 0; `file` reports statically linked `x86-64` and `ARM aarch64`
executables; validate is green; `stat -c '%a %U %G' /etc/sandbox/env` prints
`600 root root` on every VM.

**Done when** shellcheck and the release build pass, the deploy script prints no secret
or PAR URL, `dist/pars.env` is gitignored at mode 600, and `/etc/sandbox/env` is
`600 root root` on every VM.

---

### M3-T5 — Load balancer, TLS, log lifecycle

**Files**

- Create `infra/oci/lb.tf` — flexible LB, 10/10 Mbps min/max, public subnet, 443 listener
  with `oci_load_balancer_certificate`, 80→443 redirect, backend set → API :8080,
  `/healthz` health check, session persistence off.
- Update `infra/oci/storage.tf` — logs bucket, 30-day lifecycle rule on `logs/`;
  30-day rule on the flow-log bucket.
- Update `infra/oci/iam.tf` (or `bootstrap/`) — app IAM user scoped to the logs bucket
  only; customer secret key.
- Update `infra/oci/outputs.tf` — LB public IP, DNS-shaped URL.
- Update `infra/oci/variables.tf` — certificate inputs.

**Scope**

Ingress and object lifecycle only. Both metrics listeners stay on loopback and are never
in the backend set: API `METRICS_ADDR=127.0.0.1:9090`, worker
`WORKER_METRICS_ADDR=127.0.0.1:9091` on both ARM-1 and ARM-2.

**Verify**

```bash
make tf-validate
```

**Done when** validate is green and the backend set contains exactly one backend (API).

---

### M3-T5b — gVisor sandbox runtime

**Files**

- Update `internal/sandbox/spec.go` — `config(spec)` takes the runtime name and sets
  `container.HostConfig.Runtime` to it. Isolation flags, labels, tmpfs, limits, and the
  log driver do not change: gVisor replaces the runtime, not the contract.
- Update `internal/sandbox/runner.go` — `NewRunner(cli, runtime)` stores the runtime.
  There is no default and no fallback: the caller states the runtime explicitly.
- Create `internal/sandbox/runtime.go` — `RequireRuntime(ctx, cli, name) error` calls
  `cli.RuntimeList` and returns an error naming the runtime when it is absent.
- Update `cmd/worker` — construct the runner with `"runsc"` and call `RequireRuntime`
  before the first claim; on error, log and exit non-zero. The worker has no env knob for
  the runtime.
- Update `internal/sandbox/runner_test.go` — assert `HostConfig.Runtime` equals the
  constructor value; add a `RequireRuntime` test with a fake Docker client whose
  `RuntimeList` omits `runsc`.
- Update `infra/oci/cloud-init/postgres-worker1.yaml` and `worker2.yaml` — install the
  pinned gVisor release for arm64, run `runsc install`, restart Docker, and assert in the
  boot script that `docker info` lists `runsc`. Same `$${...}` rule as M3-T3.
- Update `scripts/deploy.sh` — preflight `docker info --format '{{json .Runtimes}}'` on
  the target worker and refuse to restart it when `runsc` is absent.
- Update `tests/integration` — construct the runner with `"runc"` explicitly. gVisor does
  not run on the macOS Docker daemon, so the local M2-T4/T5 proofs keep exercising the
  isolation flags under runc; the `runsc` proof runs on the ARM workers in M3-T6.
- Update `docs/verification.md` — record the unit output and the local suite result.

**Scope**

Runtime selection and worker fail-closed startup only. No API, schema, or store change.
Job images stay pinned by multi-arch manifest-list digest. The deployed worker creates
every job container under `runsc`; a daemon without it stops the worker and never
creates a container under `runc`. Firecracker and Kata are out: both require KVM, which
OCI VM shapes do not expose (M3-T0.6). Overhead is measured in M3-T6, not here.

**Verify**

```bash
go test -race -count=1 ./internal/sandbox/ ./internal/worker/
go test -race -count=1 -tags=integration ./...
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
make tf-validate
```

Pass: the runtime-assertion and missing-runtime tests pass; the full tagged suite passes
with the local runner on `runc`; `cmd/worker` compiles with `runsc` wired in; the
cloud-init templates still render with no `${`/`%{` markers; `make tf-validate` is green.

**Done when** the worker refuses to start without `runsc`, every deployed job container
requests `runsc`, and local tests say `runc` out loud rather than defaulting to it.

---

### M3-T6 — Deploy, seed, cross-node failover, k6 benchmark

**Files**

- Use `bench/k6/jobs.js` — 1,000 iterations at ~8 rps (below the 10 rps limit), unique
  `Idempotency-Key` per request, poll `GET /v1/jobs/{id}` to a terminal status, custom
  trends for POST p50/p99, GET p50/p99, and `queue_to_marked_running`
  (`started_at - created_at`). `started_at` is the `MarkRunning` timestamp, not container
  start: this trend measures queue-to-marked-running (queue to `MarkRunning`) and includes
  claim + `MarkRunning` overhead, not container create/start latency.
- Use `scripts/seed.sh` — first asserts `schema_migrations` contains every embedded
  migration — at minimum `001_init` and `002_queued_not_started` — and fails loudly
  listing any missing versions, then inserts the tenant and the operator-supplied
  `API_KEY`'s hash on node-1. The operator supplies the key; the script never generates or
  prints one.
- Create `docs/self-hosted-runbook.md` — clean-host steps to the M3-T6 evidence.
- Update `docs/verification.md`.
- Use the `Makefile` `bench` target with the pinned k6 image.

**Scope**

Target is the self-hosted two-node cluster: node-1 runs PostgreSQL 17, the API, and one
worker; node-2 runs a worker pointed at node-1's PostgreSQL over the LAN. Bootstrap each
node with `scripts/setup-local-host.sh`, deploy from release artifacts, apply migrations
`001`–`003`, seed the tenant, and run the services under the `systemd/` units (or direct
binaries). Pre-pull the same multi-arch manifest-list digest of `alpine:3.20` on both nodes
before benchmarking so pull time is excluded; an architecture-mismatched digest fails with
exec format error. `infra/oci` is optional/legacy and is not part of this task's pass
criteria.

**Verify**

```bash
./scripts/failover.sh
BASE_URL=http://<node-1-lan-ip>:8080 API_KEY="$API_KEY" \
  IMAGE=alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc \
  make bench
```

Pass:

- Deployment: release artifacts (api, worker, migrate) installed on the cluster from the
  same build; migrations `001_init`, `002_queued_not_started`, and `003_next_run_at`
  applied; the tenant seeded; node-1's PostgreSQL 17 reachable from node-1 and node-2; the
  `systemd/` units (`sandbox-api`, `sandbox-worker`, `sandbox-reaper.timer`) or direct
  binaries running on both nodes.
- Sandbox runtime: `runsc --version` and `docker info --format '{{json .Runtimes}}'`
  recorded on node-1 and node-2; the attempt-1 orphan's
  `docker inspect --format '{{.HostConfig.Runtime}}'` reports `runsc`, so the failover
  proof is on the gVisor path, not runc.
- OOM reporting under gVisor: submit an over-limit job on a worker and record whether the
  result is `oom_killed`. If gVisor does not surface `OOMKilled`, record the observed
  `failure_reason` as an accepted difference and open a task; do not claim the M2-T5 proof
  holds under `runsc` without evidence.
- Failover: the node that claims attempt 1 is masked and not active from the SIGKILL until
  the peer node has completed attempt 2; the job reaches `attempts=2`, `succeeded`,
  `exit_code=0` with a `worker_id` identifying the peer node (hostname prefix and
  different from the attempt-1 `worker_id`); the attempt-1 container is still orphaned on
  the killed node's daemon at that point; after unmask/start no orphan container remains
  on either daemon.
- k6: exactly 1,000 submissions, 0 errors; POST p50/p99, GET p50/p99, and
  `queue_to_marked_running` (queue to `MarkRunning`, including claim + `MarkRunning`
  overhead, not container create/start) recorded in `docs/verification.md`; sustained
  throughput >= 8 rps. If `queue_to_marked_running` bottlenecks the target, bump
  `WORKER_CONCURRENCY` and record before/after numbers.

**Done when** all numbers are recorded in `docs/verification.md` and the failover proof
passes on the self-hosted two-node cluster.

---

### M3-T7 — Milestone gate

**Files**

- Update `docs/verification.md` with the cluster deployment, failover transcript, k6
  summary, and the documented state of both nodes.

**Verify**

```bash
# On both nodes: gVisor registered, units active, no orphan sandbox containers.
runsc --version
docker info --format '{{json .Runtimes}}'
systemctl is-active sandbox-worker sandbox-reaper.timer
docker ps -aq --filter 'label=app=sandbox-runner'   # must be empty
# On node-1: API unit active; schema_migrations contains 001-003.
systemctl is-active sandbox-api
docker exec -i sandbox-postgres psql -U sandbox -d sandbox -Atc \
  'select version from schema_migrations order by version'
```

**Done when** the cluster state is documented drift-free in `docs/verification.md` (both
nodes running the deployed artifacts, `runsc` registered, units active, no orphan
containers, migrations `001`–`003` applied), the M3-T6 failover and 1,000-iteration k6
numbers are recorded there, and the milestone is reported for review. The optional
`infra/oci` path is not part of this gate. **Stop here.**

---

## Milestone 4 — Architecture Doc + Optional Wiro Eval Client

Tasks run in order: M4-T0 measures raw claim throughput, M4-T1 writes the architecture
doc citing those measured numbers, and M4-T2 is the optional Wiro eval client.

### M4-T0 — Claim throughput measurement

**Files**

- Create `internal/store/bench_test.go` — `package store_test`; `BenchmarkClaimJobs`
  with sub-benchmarks for a single worker and concurrent workers (e.g., 8), backed by
  real Postgres through `testutil` (the scratch database from `main_test.go`). Uses
  `testing.B` and `b.StopTimer`/`b.StartTimer` so seeding is not measured.
- Extend `internal/testutil/db.go` — change `NewDB`, `SeedTenant`, and `SeedJobs` (and
  the helpers they call) to accept `testing.TB` instead of `*testing.T` so benchmarks
  can use them. No behavior change.

**Scope**

Measure raw `Store.ClaimJobs` throughput (not HTTP, not execution) against the real
PostgreSQL 17 queue:

- Queue: 10,000 queued jobs per iteration, seeded with `testutil.SeedJobs`; batch size
  100 (`ClaimJobs(ctx, workerID, 100, ttl)`); TTL long enough that no lease expires
  during the timed drain (e.g., 60s).
- Concurrency: one worker (`b.Run("workers=1")`) and 8 concurrent workers
  (`b.Run("workers=8")`), each claiming with its own worker ID. One benchmark op is one
  full drain of the 10,000-job queue (100 batches for one worker; 8 workers claim
  concurrently until the queue is empty). Setup seeds a fresh queue while the timer is
  stopped; assert the number of jobs claimed equals the number seeded so a partial drain
  fails the benchmark.
- Report jobs/sec (`10000 / op duration`), approximate per-batch claim latency
  (op duration / batches claimed), and per-worker latency for the 8-worker case via
  `b.ReportMetric` so the output is directly citable.
- No Redis/Kafka/ORM, no schema or store-signature changes, no sleeps, and no tuning
  that changes `ClaimJobs` behavior. Record host/Postgres context (CPU/arch, Postgres
  image/version, local Docker) alongside the numbers.

**Verify**

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -run '^$' -bench '^BenchmarkClaimJobs$' -benchtime=5s -count=3 ./internal/store/
test -z "$(gofmt -l .)" && go vet ./...
# results must be recorded in docs/verification.md, not left as placeholders
grep -q 'M4-T0' docs/verification.md
grep -q 'BenchmarkClaimJobs' docs/verification.md
grep -q 'jobs/sec' docs/verification.md
```

**Done when** reproducible claim throughput for one worker and 8 concurrent workers is
measured on the 10,000-job queue with batch 100 and recorded in `docs/verification.md`
with jobs/sec, approximate claim latency, and host/Postgres context.

---

### M4-T1 — `docs/architecture.md`

**Files**

- Create `docs/architecture.md`.

**Scope**

Required sections, each grounded in this repo rather than generic prose:

1. **Queue choice** — why Postgres `FOR UPDATE SKIP LOCKED`: one datastore, transactional
   enqueue + claim, no dual-write, operations cost zero on Always Free. What Redis/Kafka
   would have bought (higher claim throughput, consumer groups, replay) and why it is not
   worth it at this scale. Cite the measured claim throughput from M4-T0 by name with its
   exact numbers and conditions: single-worker and 8-worker jobs/sec, the 10,000-job
   queue, batch size 100, approximate claim latency, and the hardware/PostgreSQL context
   recorded in `docs/verification.md`. Do not state a throughput figure without those
   conditions.
2. **At-least-once + idempotency** — execution is at-least-once; duplicate suppression is
   the client's `Idempotency-Key`; `payload_hash` turns a reused key with a changed body
   into a 409 rather than a silent wrong replay. State plainly that a job can run twice
   and what that implies for user code.
3. **Isolation** — the exact container flags and the gVisor `runsc` runtime, what each
   blocks, and the residual risk (shared Docker daemon and cgroup boundary; Firecracker
   rejected for lack of KVM).
4. **Measured numbers** — k6 throughput, POST p50/p99, GET p50/p99,
   `queue_to_marked_running` (queue to `MarkRunning`, including claim + `MarkRunning`
   overhead, not container create/start) from M3-T6, with the host shapes and network
   (10 Mbps LB) that produced them.
5. **10x bottlenecks** — ranked: single Postgres writer, claim-query contention and
   connection count, Docker create/start latency (including gVisor startup), log upload
   bandwidth, the 10 Mbps LB, no HA/failover, one worker per ARM node. For each: the
   first metric that would show
   it and the cheapest fix.
6. **Reaping and heartbeats** — the three `Sweep` modes (claim path keeps every other
   job's container and only the current attempt of the claimed job; reclaim removes only
   when `outcome == "exhausted"`; startup/periodic removes containers whose job is
   terminal, queued, gone, or a stale attempt — keeping only when the job exists, is
   `leased` or `running`, and `ref.Attempt == job.Attempts`), why `Run` removes its
   container before returning, why the heartbeat stays alive through the log upload and
   stops after `CompleteJob`, and why cross-VM reaping is local-only (each daemon reaps
   its own containers once the job is terminal, queued, or has advanced past that
   attempt; a peer VM cannot remove them). Restate at-least-once: a crash can run a job
   twice.

**Verify**

```bash
test -s docs/architecture.md
grep -q 'SKIP LOCKED' docs/architecture.md
grep -q 'p99' docs/architecture.md
grep -q 'at-least-once' docs/architecture.md
grep -q 'Sweep' docs/architecture.md
grep -q 'M4-T0' docs/architecture.md
# the numbers must be the measured ones, not placeholders
! grep -qi 'TODO\|TBD\|lorem' docs/architecture.md
```

**Done when** every required section is present and cites measured values from
`docs/verification.md`.

---

### M4-T2 — Optional `cmd/eval` (Wiro) client

**Files**

- Create `internal/wiro/client.go` — minimal `POST /v1/chat/completions` client with
  bearer auth, context timeout, and an `ErrUpstream` typed error; no SDK.
- Create `internal/wiro/client_test.go` — `httptest` server; asserts request shape, auth
  header, timeout, and non-2xx mapping.
- Create `cmd/eval/main.go` — `-trajectory <file> -dry-run`; `dry-run` prints the job
  body (`image`, `argv`, `env` keys only) and exits; otherwise submits to the API with a
  generated idempotency key.
- Create `cmd/eval/testdata/trajectory.json`.

**Scope**

Optional and fully decoupled: no changes to `internal/store`, `internal/api`,
`internal/worker`, or the schema. The eval client is a caller of the public API, nothing
more. If the trajectory does not fit an existing field, it does not ship.

**Verify**

```bash
go test -race ./internal/wiro
go run ./cmd/eval -dry-run -trajectory cmd/eval/testdata/trajectory.json
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

**Done when** dry-run prints a well-formed job body with no secrets and the unit tests
pass under `-race`.

---

## 5. Adaptations, open questions, and review checklist

### 5.1 Deviations from the requested workflow

- `setup-plan.sh --json` exits 1: there is no speckit feature directory
  (`SPECIFY_FEATURE_DIRECTORY` unset, no `.specify/feature.json`). The feature-directory
  workflow was skipped; this file is `docs/plan.md` as requested, not `specs/###/plan.md`.
- `.specify/memory/constitution.md` is an unfilled template (`[PROJECT_NAME]`,
  `[PRINCIPLE_1_NAME]`), so no real Constitution Check is possible. The gates above are
  derived from `AGENTS.md` and `docs/spec.md` instead.
- `.specify/extensions.yml` does not exist; no hooks ran.
- Named skills (`superpowers`, `karpathy-guidelines`, `blast-radius`, `root-cause`,
  `production-paranoia`) are unavailable; §0.3, §0.4, and M2-T6 implement their intent
  as concrete procedures.
- Speckit's Phase 0/1 artifacts (`research.md`, `data-model.md`, `contracts/`,
  `quickstart.md`) are folded into `docs/spec.md` (contract + data model) and this plan,
  per the requested format.
- `terraform`, `k6`, `psql`, and `shellcheck` are not installed; all run via pinned
  Docker images (§0.6).

### 5.2 Prerequisites reconstructed after the interrupted prior session

`AGENTS.md`, `docs/spec.md`, and `db/migrations/001_init.sql` were rebuilt from the
completed design Q&A rather than surviving the original session. The migration has been
validated against PostgreSQL 17 (lifecycle, guards, reclaim, idempotency constraint), but
the three files should be re-read in this review before approving M1-T1.

`docs/spec.md` was amended in this session with two error codes needed by the HTTP layer:
`request_too_large` (413) and `unsupported_media_type` (415).

The M0 lifecycle proof now lives in the repo as `db/validation/001_lifecycle.sql`,
wrapped in `BEGIN`/`ROLLBACK` so it is re-runnable, and is exercised by `make db-check`.
`docs/spec.md` §10's log-cap rule is now
`len(head) + len(marker) + len(tail) <= 4 MiB` with
`tail = 4 MiB - len(head) - len(marker)` (applied in revision 3); M2-T1 implements
exactly that budget.

### 5.3 Decisions settled by the revision-2 and revision-3 audits

All of M3-T0 is settled (see that task), and the last cosmetic question is resolved:

- `.env.example` ships `ALLOWED_IMAGE_PREFIXES=alpine`. The dev seed and the smoke test
  both need it; the allowlist is still deny-by-default for anything else.

### 5.4 Review checklist for this plan

- [ ] Every task names exact files and touches nothing else.
- [ ] Every task has a command that can actually fail.
- [ ] No task introduces Redis, Kafka, an ORM, or an abstraction with one implementation.
- [ ] No task implements a later milestone's work.
- [ ] The two M2 failure proofs are deterministic without sleeps.
- [ ] Every gate is recorded in `docs/verification.md` before moving on.
- [ ] M3 apply is gated on explicit approval.
- [ ] Malformed input never produces a 500 (path UUID → 404, body → 422).
- [ ] Every error response, including router-level 404/405 and recovered handler panics,
      uses the stable JSON error envelope.
- [ ] Every store/DB call (claim, reclaim, mark-running, heartbeat, complete) runs with a
      bounded context/deadline; a stalled DB cannot block worker shutdown or drain.
- [ ] The 4 MiB log cap includes the truncation marker.
- [ ] Reaping is split by outcome, and a startup/periodic sweep closes the crash window:
      it removes containers for missing, terminal, queued, and stale-attempt jobs and
      keeps only when the job exists, is `leased` or `running`, and
      `ref.Attempt == job.Attempts`.
- [ ] Every `Sweep` keep predicate retains other jobs' containers (`ref.JobID != ...`).
- [ ] The heartbeat outlives the log upload and stops after `CompleteJob`.
- [ ] Responses are built from `JobResponse`, never `store.Job`; the key set is exactly
      spec §8's 20 keys.
- [ ] `argv`/`env`/`stdin` size limits are enforced in the handler with 422, not left to
      the DB constraints.
- [ ] Every container carries `app=sandbox-runner`, `sandbox.job_id`, `sandbox.attempt`.
- [ ] (OCI-only, optional) Bastion can reach all three targets (ingress 22 on each NSG)
      and private nodes have NAT egress 443 for `apt-get`/`docker pull`.
- [ ] Images are pre-pulled and inspected; `Run` never pulls.
- [ ] Every test and deployed image uses a multi-arch manifest-list digest.
- [ ] Every deployed job container is created with `Runtime=runsc`; `cmd/worker` refuses
      to start when the runtime is missing and never falls back to `runc`.
- [ ] `internal/sandbox` has no runtime default: tests pass `runc` (or `runsc`) explicitly
      to `NewRunner`.
- [ ] M3-T6 records `runsc` evidence for both nodes on the self-hosted cluster and the
      gVisor `OOMKilled` behavior, and does not claim the local runc OOM proof holds
      unchanged.
- [ ] `deploy.sh` prints no secret and no PAR URL.
- [ ] Worker config rejects `WORKER_POLL_INTERVAL <= 0`, `LEASE_TTL <= 0`,
      `HEARTBEAT_INTERVAL <= 0`, `HEARTBEAT_INTERVAL >= LEASE_TTL`, and non-positive
      `RECLAIM_INTERVAL`/`SWEEP_INTERVAL`/`LOG_UPLOAD_TIMEOUT`; tests use short positive
      intervals, never zero, to disable tickers.
- [ ] `/etc/sandbox/env` is mode `600` owned `root:root` on every VM; both metrics
      listeners bind loopback (`METRICS_ADDR=127.0.0.1:9090`,
      `WORKER_METRICS_ADDR=127.0.0.1:9091`).

### 5.5 Revision-2 change log

| Finding | Where it landed |
| --- | --- |
| Multi-arch manifest-list digest, not amd64-only | M1-T6, M2-T4, M2-T5, M3-T6 |
| Reap split by outcome + startup/periodic sweep | M2-T1 (`Sweep`), M2-T2 (three modes), M2-T4, M4-T1 §6 |
| 4 MiB log budget includes the marker | M2-T1 (with the `docs/spec.md` §10 fix) |
| Cross-VM reaping impossible; victim's startup sweep | M3-T4 `failover.sh`, M2-T2 `sweep.go` |
| `Run` removes the container before returning | M2-T1 |
| Heartbeat alive through the upload | M2-T2, M2-T3 |
| Pre-pulled images, `ImageInspect`, fail fast | M2-T1 |
| Malformed UUID → 404, never 500 | M1-T1, M1-T2, M1-T4, M1-T6 |
| `metadata.user_data` templating; migrate before seed | M3-T3, M3-T4, M3-T6 |
| M1-T6 smoke readiness and cleanup | M1-T6 |
| OCI Bastion; operator TLS; secrets in state; concurrency 1 | M3-T0, §5.3 |

The 24 findings from the read-only review are folded in across the tasks above. This log
does not renumber them; each row cites the task that carries the fix.

### 5.6 Revision-3 change log

Revision 3 fixes three bugs introduced by revision 2 and restores the four findings and
three minors that revision 2 dropped.

| Finding / bug | Where it landed |
| --- | --- |
| Claim-path keep predicate killed other jobs' containers | M2-T2, M2-T4 |
| Heartbeat stopped before `CompleteJob` | M2-T2 |
| `failover.sh` claim race and 30s ceiling before `attempts=2` | M3-T4, M3-T6 |
| Bastion ingress on API/worker/db; NAT egress 443 | M3-T2 |
| `JobResponse` DTO; exact spec §8 20-key assertion | M1-T4 |
| Handler-level `argv`/`env`/`stdin` size validation | M1-T4 |
| Container labels assigned in `config(spec)` | M2-T1 |
| Duplicate `tests/integration/objstore_test.go` | M2-T3 (deleted; `s3_test.go` covers it) |
| Missing `//go:build integration` on helpers | M2-T4 |
| Seed check scoped to the dev tenant | M1-T5 |
| `ALLOWED_IMAGE_PREFIXES=alpine` in `.env.example` | M1-T1, §5.3 |
| `docs/spec.md` §10 budget rule | applied in this revision; M2-T1 implements it |

`wf_cef8023e-7fa` was not resumed against the unedited plan. Any re-run must start from
this revision and set `NODE_EXTRA_CA_CERTS` for the reviewer environment.




### 5.7 Revision-4 change log

Revision 4 changes one locked decision after a research pass on sandbox isolation. It
does not renumber or reopen earlier tasks.

| Change | Where it landed |
| --- | --- |
| Job containers run under gVisor (`runsc`) instead of runc | §0.5 #27, M3-T0.6, M3-T5b, `docs/spec.md` §9, `AGENTS.md` hard rules, `docs/project-context.md` §7.2 |
| Worker fails closed when `runsc` is not registered; no runtime env knob | M3-T5b (`cmd/worker`, `internal/sandbox/runtime.go`) |
| gVisor installed and asserted in worker cloud-init; `deploy.sh` preflight | M3-T3, M3-T4, M3-T5b |
| `runsc` evidence and gVisor OOM behavior recorded on real VMs | M3-T6 pass criteria, M3-T7 gate |
| Firecracker/Kata rejected (KVM unavailable on OCI VM shapes) | M3-T0.6, `docs/spec.md` §9 |

Sources for the decision: gVisor platform and arm64 documentation
(<https://gvisor.dev/docs/user_guide/platforms/>, arm64 compatibility page) and its
adopters list (<https://gvisor.dev/users/>, which names Anthropic, Ant Group and Tines);
the Firecracker README, which states the KVM requirement
(<https://github.com/firecracker-microvm/firecracker>). The claim that OCI VM shapes do
not expose `/dev/kvm` was not confirmed from Oracle documentation; M3-T6 checks
`ls -l /dev/kvm` on ARM-1 and records it. If a shape does expose KVM, Firecracker becomes
possible but is still not adopted in v1.

### 5.8 Revision-5 change log

Revision 5 drops OCI as the deployment target after the owner decision of 2026-12-30 and
retargets the milestone to a self-hosted 2-node cluster (node-1: PostgreSQL 17 + API +
worker; node-2: worker). It does not renumber or reopen earlier tasks; `infra/oci` and the
OCI tasks (M3-T1–M3-T5b) remain in the repo as an optional/legacy path.

| Change | Where it landed |
| --- | --- |
| Deployment target is a self-hosted 2-node cluster; OCI is optional/legacy | Milestone 3 heading and gate, M3-T6, M3-T7, `docs/architecture.md`, `README.md` |
| Terraform apply, bastion SSH, OCI LB, and ARM-only criteria removed from the milestone acceptance | M3-T6 pass criteria, M3-T7 gate |
| Cross-node failover, `runsc` evidence on both nodes, OOM under `runsc`, deploy from release artifacts, seed, and the 1,000-iteration k6 benchmark retained | M3-T6 pass criteria, M3-T7 gate, `docs/verification.md` (existing two-node run) |
| New self-hosted runbook linked from the README | `docs/self-hosted-runbook.md` |
