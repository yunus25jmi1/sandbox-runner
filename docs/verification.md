# Verification log

Every entry records the exact command and the observed result, not a summary of intent.
Run these from the repo root against a clean `docker compose` database.

## M0 — schema lifecycle proof

The M0 deliverable is `db/validation/001_lifecycle.sql`, a committed, re-runnable proof
against the real `001_init.sql` schema. It runs inside a single `BEGIN`/`ROLLBACK` (with
`ON_ERROR_STOP=1`), seeds a throwaway tenant, and asserts:

1. `FOR UPDATE SKIP LOCKED` claim produces a `leased` attempt-1 job with `worker_id` set.
2. Completing the job produces a terminal success with the lease cleared.
3. Replaying a completion against a terminal job updates zero rows (stale-leader guard).
4. The first lease expiry requeues an attempt-1 job with `worker_id`, `started_at`,
   `lease_expires_at`, `failure_reason`, and `finished_at` all cleared.
5. The second expiry exhausts the lease: `failed`, `attempts=2`,
   `failure_reason='lease_exhausted'`, lease cleared.
6. An idempotent `INSERT … ON CONFLICT (tenant_id, idempotency_key) DO NOTHING` replay
   inserts no duplicate.

Command: `make db-check` (equivalently
`docker compose exec -T postgres psql -U sandbox -d sandbox -v ON_ERROR_STOP=1 -f - < db/validation/001_lifecycle.sql`).

Observed on 2026-12-03, exit 0:

```text
BEGIN
INSERT 0 1
INSERT 0 1
INSERT 0 1
UPDATE 1
DO
UPDATE 1
UPDATE 1
DO
DO
INSERT 0 1
UPDATE 1
UPDATE 1
UPDATE 1
UPDATE 1
DO
UPDATE 1
DO
UPDATE 1
UPDATE 1
UPDATE 1
DO
DO
 idempotency_key |  status   | attempts | worker_id | failure_reason  | exit_code | lease_cleared
-----------------+-----------+----------+-----------+-----------------+-----------+---------------
 job-1           | succeeded |        1 | w1        |                 |         0 | t
 job-2           | failed    |        2 | w2        | lease_exhausted |           | t
(2 rows)

ROLLBACK
```

Residue after the run: `tenants|api_keys|jobs = 0|0|0`.

## M1-T1 — Bootstrap, compose, and the migration runner

Date: 2026-12-03. Verify sequence from `docs/plan.md` M1-T1, with `--wait` on compose
(see the deviation note below).

```bash
docker compose up -d --wait postgres
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go run ./cmd/migrate
make db-check
go run ./cmd/migrate
docker compose exec -T postgres psql -U sandbox -d sandbox -Atc \
  'select version from schema_migrations order by version'
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

Observed:

- `docker compose up -d --wait postgres` → `sandbox-runner-postgres-1 Healthy`.
- First `go run ./cmd/migrate` → `INFO migrations applied versions=[001_init]`, exit 0.
- `make db-check` → exit 0, proof output as recorded under M0.
- Second `go run ./cmd/migrate` → `INFO no migrations applied`, exit 0.
- `select version from schema_migrations order by version` → `001_init` (exactly one row).
- Residue after `make db-check` → `0|0|0`.
- `go build ./...` clean; `go vet ./...` clean; `gofmt -l .` prints nothing.

Recorded deviations (both folded back into `docs/plan.md`):

- `store.Migrate` returns `([]string, error)` instead of `error` so `cmd/migrate` can log
  the versions applied by that call; with `error` only it could not satisfy the plan's
  "logs applied versions" requirement.
- The Verify block uses `docker compose up -d --wait postgres` so the first migrate
  cannot race Postgres startup. No sleep or raised timeout is used.

## M1-T2 — Store: pool, tenant auth, submit, and get

Date: 2026-12-03. Files added: `internal/store/{store,models,errors,tenants,jobs}.go`,
`internal/store/{tenants,jobs}_test.go` (package `store_test`), and
`internal/testutil/db.go`. `go mod tidy` added two indirect, pinned modules required by
`pgxpool`: `github.com/jackc/puddle/v2 v2.2.3` and `golang.org/x/sync v0.23.0`.

Verify sequence from `docs/plan.md` M1-T2:

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/store/ -run 'TestAuthenticate|TestSubmitJob|TestGetJob'
go test -race -count=10 ./internal/store/ -run 'TestSubmitJobConcurrentIdempotency'
```

Observed:

- First command: `ok sandbox-runner/internal/store 1.569s`. All four `TestAuthenticate`
  subtests (active, unknown, revoked, empty) pass; `TestSubmitJob` confirms
  `created=true` for a new key, `created=false` with the same ID on replay, and
  `ErrIdempotencyConflict` for the same key with a different `payload_hash`;
  `TestGetJob` confirms `ErrNotFound` for a foreign tenant, a malformed job ID, a
  malformed tenant ID, and a well-formed missing job (no `22P02` reaches Postgres).
- Second command: 10/10 runs pass under `-race` (`ok … 2.683s`); each run asserts
  exactly one `created=true` and one shared job ID across 10 concurrent submitters.
- Full suite (`go test -race -count=1 ./...`): `ok sandbox-runner/internal/store
  1.564s`, all other packages report no test files.
- Residue after the suite: `tenants|api_keys|jobs|schema_migrations = 0|0|0|1`
  (`SeedTenant` deletes its tenant on cleanup).

Recorded deviations:

- `internal/testutil` also exposes `RevokeAPIKey` (not named in the plan) because the
  required "revoked key returns `ErrUnauthorized`" assertion needs a way to revoke.
- `NewDB` defaults to the compose DSN and skips the test when Postgres is unreachable;
  `TEST_DATABASE_URL` overrides the DSN. `MigrateOnce` still applies migrations once per
  process under the advisory lock.

## M1-T3 — Store: lease claim, heartbeat, completion, reclaim

Date: 2026-12-03. Files added: `internal/store/lease.go`,
`internal/store/lease_test.go` (package `store_test`), and
`internal/testutil.SeedJobs` in `internal/testutil/db.go`.

Verify sequence from `docs/plan.md` M1-T3:

```bash
docker compose up -d --wait postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -v ./internal/store/
go test -race -count=10 -v ./internal/store/ -run 'TestClaimConcurrent|TestReclaim'
```

Observed:

- `docker compose up -d --wait postgres` → `sandbox-runner-postgres-1 Healthy`.
- First command: every test `PASS`, `ok sandbox-runner/internal/store 2.194s`, and
  zero `--- SKIP` lines (the run was verbose specifically so a database-down skip
  could not hide). New cases cover: `ClaimJobs` returns `Status=leased`,
  `Attempts=1`, a lease deadline, the decoded `Env` map, the raw `Stdin` bytes, and
  sorted `EnvKeys`; a second claim returns zero jobs. `TestHeartbeat` passes on an
  active lease and returns `ErrNotFound` for a stale worker, a stale attempt, and a
  `ForceExpire`d lease. `TestCompleteJob` returns `ErrNotFound` for a stale worker,
  a stale attempt, and a replay against the terminal job, while a completion issued
  after `ForceExpire` still succeeds — the Decision #13 asymmetry. `TestReclaimExpired`
  proves first expiry → `queued` with `worker_id`/`lease_expires_at`/`started_at`/
  `failure_reason`/`finished_at` all null and `Outcome="requeued"`; second expiry →
  `failed`/`lease_exhausted`/`finished_at` set with `Outcome="exhausted"`; a further
  claim returns zero jobs (attempt budget respected) and a second `ReclaimExpired`
  returns no results.
- Gate command: `10` × `TestClaimConcurrent` `PASS` and `10` × `TestReclaimExpired`
  `PASS`, `PASS`, `ok sandbox-runner/internal/store 4.329s`. `TestClaimConcurrent`
  runs 16 goroutines × 5 `ClaimJobs(limit 5)` over 200 seeded jobs and asserts every
  seeded ID is claimed exactly once with zero duplicates and zero missed, then that
  a final claim drains nothing. 10/10 runs pass under `-race`.
- Full suite (`go test -race -count=1 ./...`): `ok sandbox-runner/internal/store
  2.315s`; all other packages report no test files.
- `gofmt -l .` prints nothing; `go vet ./...` clean.
- Residue after the suite: `tenants|api_keys|jobs|schema_migrations = 0|0|0|1`.

Recorded deviations:

- The claim CTE aliases its column as `picked_id` (`select id as picked_id …`) instead
  of `id`. The first gate run failed with `column reference "id" is ambiguous
  (SQLSTATE 42702)`: in the `UPDATE … FROM picked … RETURNING` list the shared
  `jobColumns` leaves `id` unqualified, and `picked` also has an `id`. Aliasing the
  CTE column removes the ambiguity so `returning` can keep using the shared column
  list. Root cause fixed; no test or timeout was changed.
- `internal/store/jobs.go` gained an unexported `scanJobWith(row, extra ...any)` that
  `scanJob` delegates to, so `ClaimJobs` can append the raw `stdin` destination and
  return decoded `Env`/`Stdin` on `ClaimedJob`. No exported signature changed, so no
  store-contract blast-radius run was required.

## M1-T4 — API core: submit, get, logs stub, health

Date: 2026-12-03. Files added: `internal/api/{server,router,errors,params,auth,jobs,logs,health}.go`,
`internal/api/api_test.go` (package `api_test`), and `cmd/api/main.go`. `go mod tidy`
added `github.com/go-chi/chi/v5 v5.5.0` as the only new direct dependency. The API
owns no SQL and never migrates; it calls `store.Authenticate`, `store.SubmitJob`,
`store.GetJob`, and `store.Ping` only.

Verify sequence from `docs/plan.md` M1-T4:

```bash
docker compose up -d --wait postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -v ./internal/api/
go build ./cmd/api && go vet ./... && test -z "$(gofmt -l .)"
```

Observed:

- `docker compose up -d --wait postgres` → `sandbox-runner-postgres-1 Healthy`.
- `go test -race -count=1 -v ./internal/api/` → exit 0, `ok sandbox-runner/internal/api
  2.682s`, **62 `--- PASS` (11 top-level + subtests), 0 `--- SKIP`, 0 `--- FAIL`**. The
  verbose run was deliberate: `testutil.NewDB` skips when the database is unreachable,
  so a silent SKIP would otherwise look like a pass. Coverage of the gate's watchpoints:
  - Exact 20-key DTO: every job response is unmarshaled into
    `map[string]json.RawMessage` and its sorted keys must equal the 20 spec keys; the
    test also asserts `tenant_id`, `log_object_key`, `payload_hash`, `idempotency_key`,
    `env`, and `stdin` are absent, `env_keys` is sorted, and the stdin secret never
    appears in the response body.
  - Status boundaries: `TestSubmitValidation` runs 27 cases, all `422
    validation_failed` with the expected `details[].field`; `TestSubmitBodyTooLarge`
    (`200 KiB` body) → `413 request_too_large`; `TestSubmitContentType` → `415` for
    `text/plain` and missing, `201` for `application/json; charset=utf-8` and
    `Application/JSON`; malformed path UUIDs → `404 not_found`;
    `TestNoFourHundredResponses` proves no input path yields `400`.
  - Segment-boundary allowlist: `alpine` and `alpine/git` → `201`; `alpine-evil` and
    `alpinex/git` → `422` with an `image` detail; nil prefixes deny all.
  - Canonical `payload_hash`: `TestSubmitCanonicalDefaults` replays minimal
    `{"image":…}` and an explicit all-defaults body (with `[]`, `{}`, and `null`) to the
    same key as `200` with identical IDs, while adding `env` → `409
    idempotency_conflict` and a reordered-but-equal `env` replays `200`.
- `go build ./cmd/api && go vet ./... && test -z "$(gofmt -l .)"` → `LINT-OK`, exit 0.
- Full suite (`go test -race -count=1 ./...`) → `ok sandbox-runner/internal/api 2.743s`,
  `ok sandbox-runner/internal/store 2.238s`; other packages report no test files.
- Residue after the suite: `tenants|api_keys|jobs|schema_migrations = 0|0|0|1`.
- Manual binary proof (build separate from launch so `$!` is the binary's own PID):

  ```bash
  go build -o /tmp/sandbox-api ./cmd/api
  DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable' \
  LISTEN_ADDR='127.0.0.1:18080' ALLOWED_IMAGE_PREFIXES='alpine' \
  /tmp/sandbox-api >/tmp/sandbox-api.log 2>&1 &
  pid=$!
  curl -sf --retry 30 --retry-connrefused --retry-delay 1 http://127.0.0.1:18080/healthz
  kill -TERM "$pid"
  wait "$pid"; echo "exit=$?"
  ```

  Observed `{"status":"ok"}` for `/healthz` with no `Authorization` header, then
  `exit=0` after `SIGTERM` (graceful shutdown), with the JSON logs showing
  `"msg":"api listening"` and one `"msg":"http request"` line for the health check.
  The process was reaped and the port closed. A first attempt backgrounded the whole
  `go build && binary` list, so `$!` was a wrapper subshell and `wait` reported
  `143`; that run was discarded and the proof redone as above.

Recorded deviations:

- `chi/v5@v5.5.0` is the only added direct dependency, exactly as the plan names; no
  other router or middleware library was introduced.
- The logs handler is a deliberate M1 stub: it returns `409 logs_not_ready` when
  `log_object_key` is null and `404 not_found` for unknown, foreign, or malformed IDs.
  M2-T3 replaces only this handler body once presigning lands.
- `internal/api` exposes `JobResponse` so the test can decode it, but handlers never
  marshal `store.Job` directly; the test pins the wire shape by raw key set so a future
  refactor cannot silently change it.

