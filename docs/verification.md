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

## M1-T5 — Per-tenant rate limit, Prometheus metrics, dev seed

Date: 2026-12-03. Files added: `internal/api/{ratelimit,metrics}.go`,
`internal/api/{ratelimit,metrics}_test.go`, and `db/seed_dev.sql`; touched:
`internal/api/{server,router,jobs,api_test}.go`, `cmd/api/main.go`, `Makefile`, and
`.env.example`. `go mod tidy` added `golang.org/x/time v0.16.0` and
`github.com/prometheus/client_golang v1.25.0` as the only new direct dependencies.

Verify sequence from `docs/plan.md` M1-T5:

```bash
docker compose up -d postgres
make seed && make seed
docker compose exec -T postgres psql -U sandbox -d sandbox -tAc \
  "select count(*) from tenants where name='dev';
   select count(*) from api_keys k join tenants t on t.id=k.tenant_id where t.name='dev';"
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 ./internal/api/ ./internal/store/
go test -race -count=1 -v ./internal/api/
go test -race -count=1 ./...
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
```

Observed:

- `make seed` on clean dev rows → `INSERT 0 1` then `INSERT 0 1`; the immediate rerun
  → `INSERT 0 0` then `INSERT 0 0`. The per-tenant counts were `1|1` (one `dev` tenant,
  one key), proving the seed is idempotent and does not duplicate keys.
- `go test -race -count=1 ./internal/api/ ./internal/store/` → exit 0,
  `ok sandbox-runner/internal/api 3.351s`, `ok sandbox-runner/internal/store 2.225s`.
- `go test -race -count=1 -v ./internal/api/` → exit 0, `ok sandbox-runner/internal/api
  3.322s`, **68 `--- PASS` (17 top-level + 51 subtests), 0 `--- SKIP`, 0 `--- FAIL`**.
  The six new tests are `TestMetricsHTTPRequestLabels`, `TestMetricsJobsSubmitted`,
  `TestMetricsNotMountedOnPublicRouter`, `TestMetricsRegistryIsPerServer`,
  `TestRateLimitZeroBurstRejectsEverySubmit`, and `TestRateLimitIsPerTenant`.
- `go test -race -count=1 ./...` → `ok sandbox-runner/internal/api 3.384s`,
  `ok sandbox-runner/internal/store 2.208s`; the remaining packages report no test files;
  exit 0.
- Residue after the suite: `tenants|api_keys|jobs|schema_migrations = 1|1|0|1`. The
  non-zero rows are exactly the seeded `dev` tenant and key; every fixture tenant is
  removed by its cleanup.
- `go build ./... && go vet ./... && test -z "$(gofmt -l .)"` → `BUILD_OK`, exit 0.
- Redaction grep (`grep -rn "redacted" internal/ docs/ db/ cmd/`) →
  `NO_REDACTION_MARKERS`.

Watchpoint coverage:

- The request middleware reads `chi.RouteContext(r.Context()).RoutePattern()` **after**
  `next.ServeHTTP`; an unmatched route records the fixed label `unmatched`, never the
  raw path, and methods collapse to the closed set `GET|POST|HEAD|OTHER`.
  `TestMetricsHTTPRequestLabels` asserts the series for `/healthz`, `/v1/jobs/{id}`,
  `unmatched`, unauthenticated `POST /v1/jobs`, and `OTHER`, plus the banned label keys
  (`tenant`, `tenant_id`, `job`, `job_id`) and absence of raw IDs/paths.
- `rateLimitMiddleware` is mounted only on `POST /v1/jobs` and runs after
  `requireAuth`, so the tenant is already resolved; GETs and `/healthz` are unlimited.
  The metrics middleware is global, so 401, 404, and 429 responses are all counted.
  `TestRateLimitZeroBurstRejectsEverySubmit` proves GET `/v1/jobs/{id}` stays 404 and
  `/healthz` stays 200 under a zero-burst limiter.
- `RATE_LIMIT_RPS=0` and `RATE_LIMIT_BURST=0` are read with `os.LookupEnv`, so an
  explicit `"0"` is preserved instead of falling back to 10/20; a zero-burst limiter
  never admits, which makes the 429 path deterministic with no sleeps.
  `TestRateLimitIsPerTenant` sets `RPS=0, BURST=1` and proves each tenant's first submit
  is `201` and its second is `429`, so buckets are not shared.
- The third metric `sandbox_jobs_submitted_total{result}` is registered and incremented
  for every outcome: `created` (201), `replayed` (200), `conflict` (409), and `rejected`
  on `413`, `415`, `422`, and `429`. `TestMetricsJobsSubmitted` drains one of each and
  asserts the exact counts.
- Prometheus is served only on `METRICS_ADDR` (default `:9090`) through a private
  registry; the public router answers `/metrics` with `404`, asserted by
  `TestMetricsNotMountedOnPublicRouter`. `TestMetricsRegistryIsPerServer` proves one
  server's counters cannot leak into another fixture. `cmd/api` shuts both
  `http.Server`s down on `SIGINT`/`SIGTERM`, including when only one listener fails.
- Manual dual-listener proof (build separate from launch so `$!` is the binary's own
  PID):

  ```bash
  go build -o /tmp/sandbox-api ./cmd/api
  DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable' \
  LISTEN_ADDR='127.0.0.1:18081' METRICS_ADDR='127.0.0.1:19091' \
  ALLOWED_IMAGE_PREFIXES='alpine' /tmp/sandbox-api >/tmp/api-dual.log 2>&1 &
  pid=$!
  curl -sf --retry 30 --retry-connrefused --retry-delay 1 http://127.0.0.1:18081/healthz
  curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18081/metrics
  curl -s -o /dev/null http://127.0.0.1:18081/no-such-route
  curl -s http://127.0.0.1:19091/metrics | grep sandbox_http_requests_total
  kill -TERM "$pid"
  wait "$pid"; echo "exit=$?"
  ```

  Observed `{"status":"ok"}`, public `/metrics` status `404`, and on the metrics
  listener `sandbox_http_requests_total{method="GET",route="/healthz",status="200"} 1`
  and `sandbox_http_requests_total{method="GET",route="unmatched",status="404"} 2` (the
  public `/metrics` probe and `/no-such-route`). `SIGTERM` produced `exit=0`, zero
  `"level":"ERROR"` lines, both `"msg":"api listening"` / `"msg":"metrics listening"`
  lines, and no process or listener left behind. A first attempt backgrounded the whole
  `cd && go build && binary` list, so `$!` was a wrapper subshell, `wait` reported
  `143`, and the real binary stayed bound to both ports; that run was discarded, the
  orphan was terminated and the ports confirmed free, and the proof was redone as
  above.

Recorded deviations:

- The plan names a `scripts/seed.sh` hook; the M1 skeleton has no such script, so the
  Makefile pipes `db/seed_dev.sql` into `docker compose exec -T postgres psql` with
  `ON_ERROR_STOP=1`. The SQL itself is idempotent, which is what `make seed && make
  seed` verifies.
- Rate-limit environment parsing lives in `internal/api` (`limitersFromEnv`) rather than
  `internal/config`, keeping `api.New`'s signature and the config package stable.
  Unset/empty values use 10/20; malformed or negative values log a warning and use the
  default; explicit zero is honoured.
- Each `api.Server` owns a private `prometheus.Registry`. This keeps `/metrics` off the
  public router, prevents fixture-to-fixture metric collisions, and is what makes the
  per-server isolation test possible. The handler is exposed as `MetricsHandler()` and
  bound to its own listener in `cmd/api`.
- `metrics_test.go` parses the Prometheus text exposition format with a small local
  parser instead of importing `prometheus/common/expfmt`, so no extra direct test
  dependency was added.
- `sandbox_jobs_submitted_total` is not incremented on `500` paths; the plan's `result`
  enum covers only the four client-visible submit outcomes.
- The seeded key is `sha256("dev-key-change-me")` and is public by design; it is
  local-development-only and must never be reused outside the compose stack.

## M1-T6 — Milestone 1 gate

Date: 2026-12-03. No source changes: the gate exposed no defects. The only file touched
is this one.

Environment: `docker compose up -d postgres` (already running);
`DATABASE_URL`/`TEST_DATABASE_URL` =
`postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable`;
`ALLOWED_IMAGE_PREFIXES=alpine`; `LISTEN_ADDR=127.0.0.1:8080`,
`METRICS_ADDR=127.0.0.1:9090`.

Verify sequence from `docs/plan.md` M1-T6:

```bash
go run ./cmd/migrate
make seed
go test -race -count=1 -v ./...
go test -race -count=10 ./internal/store/ -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
DIGEST=$(docker buildx imagetools inspect alpine:3.20 --format '{{json .Manifest.Digest}}' | tr -d '"')
test -n "$DIGEST"
```

Observed:

- `go run ./cmd/migrate` → `no migrations applied`, exit 0.
- `make seed` → both statements `INSERT 0 0` (dev tenant/key already present), exit 0.
- `go test -race -count=1 -v ./...` → exit 0; **26 top-level / 89 including subtests
  PASS, 0 `--- SKIP`, 0 `--- FAIL`**; `ok sandbox-runner/internal/api 3.572s`,
  `ok sandbox-runner/internal/store 2.353s`; the five remaining packages report no test
  files.
- `go test -race -count=10 ./internal/store/ -run
  'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'` → exit 0,
  `ok sandbox-runner/internal/store 4.936s`.
- `go build ./... && go vet ./... && test -z "$(gofmt -l .)"` → `BUILD_OK`, `VET_OK`,
  `GOFMT_OK`.
- Digest resolution → `sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc`,
  non-empty. This is the multi-arch manifest-list digest from buildx, not an invented
  amd64 image ID.

Manual smoke against the seeded dev key (`dev-key-change-me`), with the API built first
and the binary backgrounded alone so `$!` is its own PID:

```bash
go build -o /tmp/sandbox-api ./cmd/api
/tmp/sandbox-api > /tmp/sandbox-api.log 2>&1 &
API_PID=$!
trap 'kill "$API_PID" 2>/dev/null || true; wait "$API_PID" 2>/dev/null || true;
      rm -f /tmp/sandbox-api' EXIT
# bounded readiness poll: curl -fsS http://127.0.0.1:8080/healthz, 100 x 0.1s
# submit/replay/conflict with smoke-1; GET job, malformed UUID, logs
kill -TERM "$API_PID"; wait "$API_PID"
```

Observed:

- Readiness: `READY=1`.
- Status sequence: `201 200 409 200 404 409` (create, replay, conflict, GET job,
  malformed UUID, logs).
- `GET /v1/jobs/not-a-uuid` → `404`, body
  `{"error":{"code":"not_found","message":"job not found","details":[]}}`; the API log
  contains **0** occurrences of `22P02`.
- `GET /v1/jobs/$JOB_ID` → `200`; the body omits the exact tokens `"tenant_id":`,
  `"env":`, and `"stdin":`, and contains `"env_keys":[]` and `"has_stdin":false`.
- `GET /v1/jobs/$JOB_ID/logs` → `409`.
- `SIGTERM` → `exit=0`; zero `"level":"ERROR"` lines.
- Residue: API processes `0`, listeners on 8080/9090 `0`,
  `docker ps -aq --filter label=app=sandbox-runner` → 0 containers, and
  `/tmp/sandbox-api` removed. `ASSERTION_FAILURES=0`.

Pass criteria: every command exited 0; the smoke printed exactly
`201 200 409 200 404 409`; the malformed-UUID body is the `not_found` envelope and no
`22P02` appears in the log; no response body leaked `tenant_id`, `env`, or `stdin`; no
containers exist. The gate is green.

Recorded deviations:

- The test run used `-v` and a separate `-count=10` concurrency run; the plan block lists
  neither. Both are additions for evidence, not relaxations.
- All smoke URLs pin `127.0.0.1` instead of `localhost`, avoiding an IPv6/IPv4
  resolution mismatch between the listener and the probe.
- The API is built first and backgrounded as a single command. Backgrounding a
  `build && binary` compound list makes `$!` a wrapper subshell: `wait` reports `143`
  and the binary is orphaned still bound to the ports. The trap kills the real PID and
  removes the binary.
- The body assertions grep the quoted tokens `"tenant_id":`, `"env":`, and `"stdin":`
  so `"env_keys":` and `"has_stdin":` cannot false-positive.


## M2-T1 — Sandbox runner: spec, lifecycle, logs, sweep

Date: 2026-12-03. New package `internal/sandbox` only; no worker, store, S3, HTTP, or
migration changes. `db/migrations/001_init.sql` remains frozen.

Dependency change: `github.com/moby/moby/client v0.6.3`. Its option structs take
`github.com/moby/moby/api/types/container` values, so `github.com/moby/moby/api v1.57.0`
appears as a direct require; it is pinned by the client and is the only type dependency
added. All other new modules are indirect (`go mod tidy`).

Verify sequence from `docs/plan.md` M2-T1:

- `gofmt -l .` → empty output.
- `go build ./...` → exit 0.
- `go vet ./...` → exit 0.
- `go test -race -count=1 -v ./internal/sandbox/` → **58 PASS / 0 SKIP / 0 FAIL**,
  `ok sandbox-runner/internal/sandbox 1.843s`.
- `go test -race -count=1 -run '^$' ./...` → every package and test file compiles,
  including the existing `internal/api` and `internal/store` suites.

Pass criteria mapping:

- `TestConfigIsolation` asserts from the pure `config(spec)` builder: `NetworkMode=none`,
  `ReadonlyRootfs`, `CapDrop=["ALL"]`, `SecurityOpt=["no-new-privileges:true"]`,
  `User=65534:65534`, `Memory == MemorySwap`, `NanoCPUs=CPU_millis*1e6`, `PidsLimit`,
  `/tmp` tmpfs `rw,noexec,nosuid,size=64m`, `Init=true`, `AutoRemove=false`,
  `LogConfig.Type="none"`, and no binds, mounts, devices, device requests, port
  bindings, published ports, or exposed ports; it asserts all three labels
  (`app=sandbox-runner`, `sandbox.job_id`, `sandbox.attempt`).
- `TestDemux` feeds both streams through a 1-byte-per-`Read` wrapper with headers and
  payloads split across reads, including 100 KiB payloads and an unknown stream that is
  discarded; `TestDemuxTruncatedFrame` proves a cut frame is an error.
- `TestLogCap` on a 5 MiB stream yields `head`, marker, and `tail` with
  `len(head)+len(marker)+len(tail) == 4 MiB` exactly and
  `tail == 4 MiB - len(head) - len(marker)`; `TestLogCapture` covers empty, verbatim,
  over-budget, and exactly-4-MiB inputs; `TestLogCaptureSplitWrites` crosses the head
  boundary one byte at a time.
- `TestSweepKeep` drives `sweep` with a fake lister and asserts only rejected
  containers are removed; `TestSweepKeepErrorStopsSweep` proves a keep error aborts
  without removing anything. `Sweep(ctx, keep)` is the only reaping primitive; there is
  no `RemoveStale`.
- `TestResultPrecedence` covers all six combinations: timeout over OOM over non-zero
  exit over Docker error, clean exit (nil), Docker error with zero exit
  (`sandbox_error`), and Docker error after a non-zero exit (`nonzero_exit`).
- `TestCleanupContextSurvivesCancelledParent` proves `ContainerKill`, the settling
  `ContainerWait`, `ContainerInspect`, and `ContainerRemove` use
  `context.WithoutCancel` plus a 10 s bound after the run context expires.

Recorded additions: `TestConfigIsPure`, `TestDemuxTruncatedFrame`, `TestLogCapture`,
`TestLogCaptureSplitWrites`, `TestSweepKeepErrorStopsSweep`, and
`TestCleanupContextSurvivesCancelledParent` exceed the listed test set for evidence;
they do not relax any listed assertion. Postgres, Docker, and MinIO were not required
by this task and were not started.

## M2-T2 — Worker loop

Date: 2026-12-13. Files added: `internal/worker/{worker,reclaim,sweep,metrics}.go`,
`internal/worker/worker_test.go`, and `cmd/worker/main.go`; touched:
`internal/config/config.go` (new `LeaseTTL`, `HeartbeatInterval`, `ReclaimInterval`,
`SweepInterval`, `LogUploadTimeout`, `WorkerPollInterval`, `WorkerConcurrency`, and
`WorkerMetricsAddr` fields), `.env.example` (`LEASE_TTL`, `HEARTBEAT_INTERVAL`,
`RECLAIM_INTERVAL`, `SWEEP_INTERVAL`, `LOG_UPLOAD_TIMEOUT`, `WORKER_POLL_INTERVAL`,
`WORKER_CONCURRENCY`, `WORKER_METRICS_ADDR`), and `internal/store/jobs.go` plus
`internal/store/jobs_test.go` (`GetJobByID` and `TestGetJobByID`). No migration, HTTP
shape, or existing store signature changed; `db/migrations/001_init.sql` remains frozen.

Verify sequence from `docs/plan.md` M2-T2, run from the repo root:

```bash
docker compose up -d postgres
docker compose exec -T postgres pg_isready -U sandbox -d sandbox
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
gofmt -l .
go build ./...
go vet ./...
go test -race -count=1 ./internal/worker/ ./internal/store/
go test -race -count=1 -v ./internal/worker/
go build ./cmd/worker
```

Observed:

- `docker compose up -d postgres` → `Container sandbox-runner-postgres-1 Running`.
- `docker compose exec -T postgres pg_isready -U sandbox -d sandbox` →
  `/run/postgresql:5432 - accepting connections`.
- `gofmt -l .` → no output; `go build ./...` and `go vet ./...` → exit 0.
- Combined gate command → exit 0:

  ```text
  ok  	sandbox-runner/internal/worker	1.758s
  ok  	sandbox-runner/internal/store	1.384s
  ```

- `go test -race -count=1 -v ./internal/worker/` → exit 0, all tests PASS:

  ```text
  === RUN   TestWorkerCompletion
  === RUN   TestWorkerCompletion/success
  === RUN   TestWorkerCompletion/nonzero_exit
  --- PASS: TestWorkerCompletion (0.15s)
      --- PASS: TestWorkerCompletion/success (0.11s)
      --- PASS: TestWorkerCompletion/nonzero_exit (0.04s)
  === RUN   TestWorkerLeaseLostCompletionNoOp
  --- PASS: TestWorkerLeaseLostCompletionNoOp (0.03s)
  === RUN   TestWorkerHeartbeatLossCancelsRun
  --- PASS: TestWorkerHeartbeatLossCancelsRun (0.05s)
  === RUN   TestWorkerClaimPathSweep
  --- PASS: TestWorkerClaimPathSweep (0.07s)
  === RUN   TestWorkerReclaimSweepsExhaustedOnly
  --- PASS: TestWorkerReclaimSweepsExhaustedOnly (0.07s)
  === RUN   TestWorkerStartupSweep
  --- PASS: TestWorkerStartupSweep (0.05s)
  === RUN   TestWorkerShutdownWaitsForInflightRun
  --- PASS: TestWorkerShutdownWaitsForInflightRun (0.13s)
  === RUN   TestWorkerNoGoroutineLeak
  --- PASS: TestWorkerNoGoroutineLeak (0.05s)
  PASS
  ok  	sandbox-runner/internal/worker	1.781s
  ```

- Store package verification: `go test -race -count=1 -v ./internal/store/` reported
  PASS with 0 `--- SKIP` lines and `ok sandbox-runner/internal/store 1.390s`. The new
  `TestGetJobByID` covers the worker's unscoped lookup, including `ErrNotFound` for an
  unknown and for malformed IDs, and confirms decoded `EnvKeys`/`HasStdin`.
- Repeat stability: the combined command was run three additional times; every run
  passed (`internal/worker` 1.760s/1.757s/1.802s, `internal/store`
  1.350s/1.374s/1.380s). No test was skipped.
- `go build ./cmd/worker` → exit 0. The resulting untracked `./worker` binary was then
  deleted, so the working tree contains no build artifact.

Pass criteria mapping:

- Fake-runner success → `TestWorkerCompletion/success` asserts `succeeded`,
  `exit_code=0`, attempts 1, a `finished_at`, and a nil `failure_reason`.
- Non-zero exit → `TestWorkerCompletion/nonzero_exit` asserts `failed`, `exit_code=3`,
  and `failure_reason='nonzero_exit'`.
- `ForceExpire` during a run → `TestWorkerLeaseLostCompletionNoOp` requeues via
  `ReclaimExpired` (`outcome="requeued"`), the late completion is a no-op, and the row
  stays `queued` at attempt 1 with nil exit, failure reason, and finished timestamp.
- Heartbeat error cancels the run and completes nothing →
  `TestWorkerHeartbeatLossCancelsRun` leaves the job `running` at attempt 1 with nil
  exit, failure reason, and finished timestamp, so the reclaim path still owns it.
- Claim-path `Sweep` → `TestWorkerClaimPathSweep` removes only the stale attempt of the
  claimed job (`stale-container`) and keeps that job's live attempt and the other
  job's container; the startup sweep in that run removes nothing.
- Reclaim sweeps only an exhausted job → `TestWorkerReclaimSweepsExhaustedOnly` drives
  attempt 2 to `failed`/`lease_exhausted`, removes `exhausted-container`, and leaves
  the live job `running` with its container untouched.
- Startup/periodic sweep → `TestWorkerStartupSweep` removes a terminal job's container
  and keeps a live queued job's container. The periodic ticker reuses the same `sweep`
  function; it is not ticked separately in the test.
- Shutdown waits for an in-flight run → `TestWorkerShutdownWaitsForInflightRun` cancels
  the worker context (the path `SIGTERM` triggers in `cmd/worker`), proves `Run` does
  not return while the run is blocked, then releases it and asserts the job reaches
  `succeeded` with `exit_code=0`.
- No goroutine left → `TestWorkerNoGoroutineLeak` waits for `runtime.NumGoroutine()` to
  fall back to its pre-`Run` baseline after shutdown.

Recorded additions and deviations:

- `worker_test.go` gives this package its own scratch database in `TestMain` (named
  from `TEST_DATABASE_URL`) because `ClaimJobs`/`ReclaimExpired` are global and `go
  test` runs package binaries in parallel; a shared database would let the worker and
  store suites claim each other's fixtures. If the scratch database cannot be created,
  `TestMain` prints a warning and falls back to the shared test database; the scratch
  database is dropped after `m.Run()`.
- Docker/MinIO integration tests were not run: they are not part of this gate, and the
  worker tests drive the real database through a fake two-method `Runner` rather than
  executing containers.
- `go build ./cmd/worker` was run separately from the combined suite so the produced
  `./worker` binary could be removed immediately; no build artifact is left behind.

## M1 post-gate gap fixes (audit follow-up)

Date: 2026-12-17. Root-cause fixes for the Milestone 1 audit gaps, in priority order:

1. `db/seed_dev.sql` now seeds the plan's canonical dev tenant UUID
   `00000000-0000-0000-0000-000000000001`.
2. `internal/config` splits `Load()` (API) from `LoadWorker()` and exposes
   `DatabaseURL()`; `cmd/migrate` uses only `DatabaseURL()` and installs JSON
   `log/slog` output to stderr, so worker-only env cannot break migration.
3. `internal/api/jobs.go` validates every repository path component and registry
   host, rejecting `.` / `..` / `...` / empty segments.
4. `db/migrations/002_queued_not_started.sql` adds `jobs_queued_not_started`
   (`status <> 'queued' OR started_at IS NULL`); `001_init.sql` was not edited
   after the M1 gate.
5. `internal/ids.ValidUUID` is the single canonical lowercase UUID predicate used
   by both `internal/api` and `internal/store`.
6. Removed the unused duplicate `Server.Serve`; `cmd/api` is the single owner of
   the dual-listener HTTP lifecycle.
7. `requireAuth` logs through `s.logger()` so a nil logger cannot panic.
8. `SubmitJob`'s conflict path loads `payload_hash` and the existing job row in
   one statement instead of two snapshots.
9. `submitRequest` rejects JSON `null` for `argv`, `env`, and every non-nullable
   numeric field while keeping `stdin: null` valid.
10. `CompleteJob` validates terminal field combinations before SQL;
    `ReclaimExpired` clears `log_object_key`, `log_bytes`, and `log_truncated`
    when requeueing.

Contract-change protocol (§0.3) — schema constraint, affected statements, docs:

```text
jobs_queued_not_started CHECK (status <> 'queued'::text OR started_at IS NULL)
jobs_leased_not_started CHECK (status <> 'leased'::text OR started_at IS NULL)
jobs_success_started CHECK (status <> 'succeeded'::text OR started_at IS NOT NULL)

submit conflict select: Index Scan using jobs_idempotency_unique on jobs
  Index Cond: ((tenant_id = ...::uuid) AND (idempotency_key = ...::text))
reclaim update (EXPLAIN in BEGIN/ROLLBACK): Index Scan using jobs_lease_expiry_idx
  Index Cond: (lease_expires_at < now())
  Filter: (status = ANY ('{leased,running}'::text[]))
```

`docs/spec.md` §6 was updated to state that both `queued` and `leased` jobs have
`started_at = NULL`; no request/response JSON shape or exported store signature
changed.

Verification commands (fresh compose volume):

```bash
export DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export TEST_DATABASE_URL="$DATABASE_URL"
go run ./cmd/migrate                                  # applied 001_init, 002_queued_not_started
go run ./cmd/migrate                                  # no migrations applied
make seed && make seed
WORKER_CONCURRENCY=0 LEASE_TTL=not-a-duration go run ./cmd/migrate
make db-check
go test -race -count=1 ./...
go test -race -count=10 ./internal/store/ -run 'TestClaimConcurrent|TestSubmitJobConcurrentIdempotency'
go test -race -count=5 ./internal/store/ ./internal/api/ ./internal/worker/
test -z "$(gofmt -l .)" && go vet ./...
```

Observed:

- Migrate output is JSON (`{"level":"INFO",...}`), second run reports
  `no migrations applied`, and worker-only invalid env does not fail it.
- `make seed && make seed` → `INSERT 0 1`/`INSERT 0 1`, then `INSERT 0 0`/
  `INSERT 0 0`; `tenants` has `00000000-0000-0000-0000-000000000001|dev` and one
  key.
- `make db-check` exits 0 with the same lifecycle output as M0.
- Full suite after the fixes: `ok` for `internal/api`, `internal/config`,
  `internal/ids`, `internal/sandbox`, `internal/store`, `internal/worker`;
  0 skips/failures. `-count=10` concurrency: `ok sandbox-runner/internal/store
  5.115s`. Five repeated package runs (`store`, `api`, `worker`) all pass under
  `-race`.
- New tests cover: config isolation/defaults; canonical/lowercase UUIDs; every
  image traversal case; JSON null rejection for all optional fields; queued
  `started_at` constraint; invalid `CompleteJob` combinations; reclaim log-field
  clearing; nil-logger auth error path; and uppercase path UUID → 404.

Failure-protocol fix recorded during this pass:

- The first post-fix full suite exposed a pre-existing package-isolation race:
  `internal/store` and `internal/api` ran in parallel against one database, and
  the store's global `ClaimJobs`/`ReclaimExpired` could pick up jobs submitted by
  API tests (`TestReclaimExpired` claimed a foreign fixture job).
- Root cause fixed by moving the worker's scratch-database logic into
  `testutil.ScratchDatabase` and giving `internal/store` its own `TestMain`
  scratch database. No sleep or timeout adjustment was added. Scratch DBs are
  force-dropped after each package's tests; `go test ./...` remained green on the
  next full run.

## M2-T3 — Object storage and real log endpoints

Date: 2026-12-17. Task: object storage client, MinIO compose services, S3 config,
presigned 302 log endpoint, and worker log upload with timeout/failure handling.

Contract-change protocol (§0.3) — log endpoint shape and config/env names:

```text
# Readers of log fields/codes (docs/spec.md was updated in this task):
docs/spec.md:164  logs_not_ready -> "No log object exists or log storage is not configured"
docs/spec.md:180  GET /logs: 409 if log_object_key is null or no presigner is configured
docs/spec.md:182  302 Location: presigned GET URL (default 5m, LOG_PRESIGN_TTL)
docs/spec.md:306  review decision 3 updated to the M2 behavior
internal/api/server.go: LogPresigner + WithLogPresigner
internal/api/logs.go: 409 logs_not_ready / 302 Location / 500 on presign error
cmd/api/main.go: injects objstore client when S3_ENDPOINT is set

# Schema untouched: db/ has no changes; 001_init.sql not edited.
# benchmark/k6 directory does not exist yet (arrives M3-T6); no logs reference.
# Env names are single-sourced in .env.example, config.go, Makefile, docs/spec.md:
S3_ENDPOINT S3_ACCESS_KEY S3_SECRET_KEY S3_BUCKET S3_REGION S3_USE_SSL
LOG_PRESIGN_TTL
```

Implementation summary:

- `internal/objstore/s3.go`: minio-go v7.4.1 path-style client;
  `PutLog(ctx, key, io.Reader, size)` and `PresignGet(ctx, key, ttl)`; endpoint
  accepts bare `host:port` or http(s) URL; errors wrapped; canonical key
  `logs/{tenant_id}/{job_id}.log`.
- `internal/config`: S3 settings shared by API and worker; empty `S3_ENDPOINT`
  disables object storage; credentials required when enabled; bucket
  `sandbox-logs`, region `us-east-1`, `S3_USE_SSL=false`, `LOG_PRESIGN_TTL=5m`.
- `internal/api`: optional `LogPresigner` injected through `WithLogPresigner`;
  `GET /v1/jobs/{id}/logs` returns `302` with `Location` when both presigner and
  `log_object_key` exist, `409 logs_not_ready` otherwise, `500` on presign error.
- `internal/worker`: optional one-method `LogSink`; uploads captured log bytes
  with a `LOG_UPLOAD_TIMEOUT` context **before** `CompleteJob` and stops the
  heartbeat only after `CompleteJob`; upload failure logs at Warn and completes
  the job with a null log key; heartbeat loss during upload discards the result.
- `docker-compose.yml`: MinIO + idempotent `createbuckets` + `miniodata` volume.
- `Makefile`: `integration` target starts Postgres/MinIO, ensures the bucket, and
  runs `go test -race -count=1 -tags=integration ./...`.

Verification commands (compose up with MinIO):

```bash
docker compose up -d
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go test -race -count=1 ./internal/objstore/ ./internal/api/
go test -race -count=1 -tags=integration ./internal/objstore/
make integration
go test -race -count=1 ./...
test -z "$(gofmt -l .)" && go vet ./...
```

Observed:

- `go test -race -count=1 ./internal/objstore/ ./internal/api/` → exit 0:
  `ok sandbox-runner/internal/api 3.772s`; objstore has no non-tagged test files.
- `go test -race -count=1 -tags=integration ./internal/objstore/` → exit 0:
  `ok sandbox-runner/internal/objstore 1.225s`. Tests include `TestLogKey`,
  `TestNewRejectsInvalidConfig` (5/5 invalid configs), `TestPutLogPresignRoundTrip`
  (payload byte-for-byte via plain `http.Get` of presigned URL), and
  `TestLogsEndpointRedirectsToMinIO` (real API 302 Location fetched from MinIO
  and body matched). Without `S3_ENDPOINT`, the two MinIO tests report SKIP and
  the package passes.
- `make integration` → exit 0; `createbuckets` created bucket and exited 0;
  all packages passed, including `ok sandbox-runner/internal/objstore 1.279s`.
- Full suite with `-tags=integration` and S3 env → 219 PASS entries, 0 FAIL,
  0 SKIP; `ok` for `internal/api`, `config`, `ids`, `objstore`, `sandbox`,
  `store`, `worker`.
- New targeted tests: `TestWorkerUploadsLogs` (key/bytes/truncated/body),
  `TestWorkerUploadFailureStillSucceeds` (succeeded + exit 0 + null log key),
  `TestWorkerLogUploadTimeout` (upload bounded, job still succeeds),
  `TestWorkerHeartbeatStaysAliveDuringUpload` (lease advances while upload is
  blocked, completion after release), `TestGetJobLogsPresigned` (302 path, no
  log key → 409, no presigner → 409, presign error → 500),
  `TestS3ConfigDefaultsAndValidation`, and objstore integration tests above.
  `-count=10` targeted worker and API upload tests passed under `-race`.
- `gofmt -l .` empty and `go vet ./...` passed.

Recorded deviations:

- Upstream `minio/minio` and `minio/mc` Docker Hub repositories were removed in
  September 2026 (pull returns repository does not exist; Quay anonymous pull is
  unauthorized). Compose pins `bitnamilegacy/minio:2025.7.23-debian-12-r5`, a
  mirror carrying the MinIO server release and `mc` (`DEVELOPMENT.2025-07-21`)
  in one image, with `minio server /data` and an idempotent `mc mb
  --ignore-existing local/sandbox-logs` one-shot. `S3_ENDPOINT` semantics are
  unchanged and production M3 still targets OCI Object Storage.
- No edits to `db/migrations/001_init.sql`, store signatures, or job response
  DTO shape. `api.New` gained variadic `Option` values; existing call sites
  remain source-compatible.

## M2-T4 — Failure injection: SIGKILL of Worker 1

Date: 2026-12-17. Task: end-to-end proof that a SIGKILLed worker's expired lease
is reclaimed, its orphaned container is swept before the new attempt starts, and
the retried job succeeds.

Files added (build tag `integration`):

- `tests/integration/helpers_test.go` — `TestMain` scratch database (so real
  worker binaries never claim fixtures from other packages), `buildBinaries(t)`
  (`go build -race` for `cmd/api` and `cmd/worker` into `t.TempDir()`),
  `startWorker(t, env...)` returning `*exec.Cmd` + race-safe stderr buffer,
  `waitForJob(t, store, id, predicate)` with a 30s deadline, `freePort()`,
  `assertNoSandboxContainers(t)`, `alpineDigest(t)` resolving the multi-arch
  manifest-list digest once via
  `docker buildx imagetools inspect --format '{{.Manifest.Digest}}' alpine:3.20`,
  `pullImage(t, ref)` with a 2-minute setup deadline, and a Docker event
  collector for container create/start/destroy ordering.
- `tests/integration/lease_failover_test.go` — `TestWorkerSIGKILLLeaseFailover`.

Implementation notes:

- Both workers run with `LEASE_TTL=2s`, `HEARTBEAT_INTERVAL=500ms`,
  `RECLAIM_INTERVAL=500ms`, `SWEEP_INTERVAL=500ms`,
  `WORKER_POLL_INTERVAL=100ms`, `WORKER_METRICS_ADDR=127.0.0.1:0`,
  `S3_ENDPOINT=` and `DATABASE_URL` pointing at the integration scratch database.
- Job: `alpine@<manifest-list digest>`, argv `sh -c 'sleep 5'`,
  `max_attempts=2`, timeout 30s; image is pulled before the test starts.
- Pass 1 polls the job row until `running`/`attempts=1`, then waits for the
  attempt-1 container to reach Docker state `running`; no sleeps.
- Pass 2 sends `syscall.SIGKILL` and waits for Worker 1; the attempt-1 container
  is confirmed still present as an orphan.
- Pass 3-4 starts Worker 2, polls for `running`/`attempts=2`, checks attempt 1
  is gone, then polls for `succeeded` with `exit_code=0`, non-null
  `finished_at`, nil `failure_reason`.
- Pass 5 uses Docker events to assert the attempt-1 `destroy` event precedes the
  attempt-2 `create` event. Keeping other jobs' containers is covered by the
  existing `internal/worker/TestWorkerClaimPathSweep` unit test; this integration
  proof intentionally uses one job per Scope.
- Pass 6 stops Worker 2 with SIGTERM, waits for exit, asserts its stderr has no
  `DATA RACE`, and asserts zero `app=sandbox-runner` containers remain.
- `resolveDockerHost()` in `TestMain` resolves the active Docker CLI context
  when `DOCKER_HOST` is unset, because `client.FromEnv` only reads `DOCKER_HOST`
  while `docker context` (Colima on this host) selects the socket.

No contract change: no edit to `db/migrations/001_init.sql`, HTTP shapes, or
store signatures. No new dependency.

Verification command (exact):

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run TestWorkerSIGKILLLeaseFailover -v
```

Observed (three consecutive `-count=1` runs, exit 0 each):

```text
=== RUN   TestWorkerSIGKILLLeaseFailover
--- PASS: TestWorkerSIGKILLLeaseFailover (32.58s)
PASS
ok  	sandbox-runner/tests/integration	33.921s

=== RUN   TestWorkerSIGKILLLeaseFailover
--- PASS: TestWorkerSIGKILLLeaseFailover (31.58s)
PASS
ok  	sandbox-runner/tests/integration	32.872s

=== RUN   TestWorkerSIGKILLLeaseFailover
--- PASS: TestWorkerSIGKILLLeaseFailover (31.22s)
PASS
ok  	sandbox-runner/tests/integration	32.604s

docker ps -aq --filter label=app=sandbox-runner | wc -l
0
```

Additional checks:

- `go test -race -count=1 ./...` → all packages pass (`tests/integration` is
  ignored without the integration tag).
- `go test -race -count=1 -tags=integration ./...` → all packages pass,
  including `ok sandbox-runner/tests/integration 33.324s`; existing worker
  claim-path keep predicate test remains green.
- `go build ./...`, `gofmt -l .` (empty), and `go vet ./...` all pass.

## M2-T5 — Failure injection: OOM and fork bomb

Date: 2026-12-17. Task: prove an OOM job and a pids-limited fork bomb fail
terminally without affecting a concurrent healthy job, while the worker stays
alive and no containers leak.

Files added (build tag `integration`):

- `tests/integration/isolation_test.go` — `TestOOMKilled`,
  `TestForkBombIsolated`, `TestConcurrentJobUnaffected`, plus helpers
  `isolationImage`, `startIsolationWorker`, `submitIsolationJob`,
  `assertForkBombReason`, `waitForMetrics`, `assertWorkerAlive`,
  `stopAndCheckWorker`.

Implementation notes:

- All three tests use `alpine@<multi-arch manifest-list digest>`, pull it once
  in setup with the explicit deadline, and submit jobs with `max_attempts=1`.
- OOM job: `memory_mb=64`, `timeout_seconds=30`, argv
  `awk 'BEGIN{while(1){s=s "xxxxxxxxxxxxxxxx"; a[NR++]=s}}'`.
  Asserts `failed` + `oom_killed`, `attempts=1`, nil `exit_code`.
- Fork bomb: `pids_limit=32`, `timeout_seconds=5`, argv
  `sh -c 'f(){ f | f & }; f; exec sleep 60'`. Asserts `failed` with
  `timed_out`; `sandbox_error`/`nonzero_exit` are accepted only as daemon
  cgroup-kill alternates, and the observed run required no alternate.
- Healthy concurrent path: worker starts with `WORKER_CONCURRENCY=3`; the
  healthy job (`sh -c 'sleep 1; exit 0'`) is submitted first and confirmed
  `running` with its attempt-1 container running before the OOM and fork-bomb
  jobs are submitted. Asserts healthy `succeeded`, `attempts=1`,
  `exit_code=0`, nil failure reason, non-null `finished_at`; both bombs fail
  terminally.
- Worker liveness: each test withholds metrics checks until the terminal state,
  then fetches `/metrics` on `WORKER_METRICS_ADDR=127.0.0.1:<freePort>` and
  checks `sandbox_jobs_claimed_total` plus the expected failure-reason labels;
  the worker process is checked alive with signal 0 before graceful SIGTERM.
- Cleanup/race check: Worker stderr is checked for `DATA RACE` after SIGTERM
  awaits exit; `assertNoSandboxContainers(t)` asserts zero
  `app=sandbox-runner` containers after every test.

No contract change: no edit to `db/migrations/001_init.sql`, HTTP shapes, or
store signatures. No new dependency; reused M2-T4 integration helpers
(`buildBinaries`, `startWorker`, `waitForJob`, `freePort`,
`assertNoSandboxContainers`, `alpineDigest`, `pullImage`, `stopWorker`).

Verification command (exact):

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run 'TestOOMKilled|TestForkBomb|TestConcurrentJobUnaffected' -v
```

Observed:

```text
=== RUN   TestOOMKilled
--- PASS: TestOOMKilled (25.75s)
=== RUN   TestForkBombIsolated
--- PASS: TestForkBombIsolated (20.28s)
=== RUN   TestConcurrentJobUnaffected
--- PASS: TestConcurrentJobUnaffected (20.52s)
PASS
ok  	sandbox-runner/tests/integration	67.892s
```

Additional checks:

- `docker ps -aq --filter label=app=sandbox-runner | wc -l` → `0`.
- `go test -race -count=1 -tags=integration ./...` → all packages pass,
  including `ok sandbox-runner/tests/integration 89.856s`.
- `go test -race -count=1 ./...` → all unit packages pass.
- `go build ./...`, `gofmt -l .` (empty), and `go vet ./...` pass.

## M2-T6 — Production-paranoia review and milestone gate

Date: 2026-12-17. Task: complete the M2 checklist review in
`docs/reviews/m2-production-paranoia.md`, fix only findings, and run the exact M2-T6
Verify sequence.

Files touched:

- `docs/reviews/m2-production-paranoia.md` — 23 checklist rows (`pass` /
  `fixed in 973a412` / `accepted risk`).
- `internal/sandbox/runner.go`, `internal/sandbox/container.go` — bounded Docker call
  contexts for image inspect and sweep list/remove, plus always-deadlined run context.
- `internal/sandbox/docker_context_test.go` — regression tests for the Docker-request
  deadlines.
- `docs/verification.md` — this entry.

No contract change: `db/migrations/001_init.sql` untouched, no HTTP shape change, no
exported `internal/store` signature change, no new dependency.

### §0.4 failure-protocol fix: Docker calls without deadlines

Finding during review: `Runner.Run` passed the caller context directly to
`ImageInspect` before any timeout context existed, and `Runner.Sweep` passed the caller
context directly to `ContainerList` and `ContainerRemove`. Worker callers supply
`context.WithoutCancel` for claim-path sweeps and long-lived signal contexts for
startup/periodic/reclaim sweeps, so a wedged daemon could block those Docker calls
without a deadline. `ContainerCreate`/`Attach`/`Start`/`Wait` also depended on a
positive `Spec.Timeout` and had no fallback deadline.

Capture before the fix (new regression tests run against pre-fix
`runner.go`/`container.go`):

```text
=== RUN   TestRunImageInspectHasDeadline
    docker_context_test.go:86: ImageInspect request had no deadline
--- FAIL: TestRunImageInspectHasDeadline (0.00s)
=== RUN   TestSweepDockerCallsHaveDeadline
    docker_context_test.go:116: ContainerList request had no deadline
--- FAIL: TestSweepDockerCallsHaveDeadline (0.00s)
FAIL
FAIL	sandbox-runner/internal/sandbox	0.060s
PRE_FIX_EXIT=1
```

Root cause: timeout construction happened after `ImageInspect`, and the sandbox boundary
trusted callers to supply bounded contexts for the sweep primitives. Fix: added
`dockerCallContext` (`dockerCallTimeout = 10s`, honoring earlier parent deadlines) and
used it for `ImageInspect`, `ContainerList`, and `ContainerRemove`; `Run` now always
derives `runCtx` with a deadline (`spec.Timeout`, falling back to `maxRunTimeout = 1h`
only for non-positive specs) before create/attach/start/wait. Cleanup contexts were
already bounded by `cleanupContext`. No sleep, timeout increase, or retry was added.

After the fix:

```text
go test -race -count=1 ./internal/sandbox/ \
  -run 'TestRunImageInspectHasDeadline|TestSweepDockerCallsHaveDeadline' -v
  --- PASS: TestRunImageInspectHasDeadline (0.01s)
  --- PASS: TestSweepDockerCallsHaveDeadline (0.00s)
  ok  	sandbox-runner/internal/sandbox	1.048s

go test -race -count=10 ./internal/sandbox/ \
  -run 'TestRunImageInspectHasDeadline|TestSweepDockerCallsHaveDeadline'
  ok  	sandbox-runner/internal/sandbox	1.114s
```

### EXPLAIN evidence (20,000 queued + 2,000 expired leased rows, inside BEGIN/ROLLBACK)

```text
=== CLAIM (ClaimJobs) ===
Index Scan using jobs_claim_idx on jobs
  Filter: ((attempts < max_attempts) AND (status = 'queued'::text))
  (no Seq Scan on jobs)

=== RECLAIM (ReclaimExpired) ===
Index Scan using jobs_lease_expiry_idx on jobs
  Index Cond: (lease_expires_at < now())
  Filter: (status = ANY ('{leased,running}'::text[]))
  (no Seq Scan on jobs)
```

### Exact M2-T6 Verify

```bash
docker compose up -d
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go test -race -count=1 ./...
go test -race -count=1 -tags=integration ./...
test -z "$(gofmt -l .)" && go vet ./...
docker ps -a --filter label=app=sandbox-runner
```

Observed (all exit 0):

```text
docker compose up -d
  minio healthy; postgres healthy; createbuckets started/exited 0

go test -race -count=1 ./...
  ok sandbox-runner/internal/api      3.131s
  ok sandbox-runner/internal/config   1.022s
  ok sandbox-runner/internal/ids      1.024s
  ok sandbox-runner/internal/sandbox  1.388s
  ok sandbox-runner/internal/store    2.570s
  ok sandbox-runner/internal/worker   3.387s

go test -race -count=1 -tags=integration ./...
  ok sandbox-runner/internal/api      3.155s
  ok sandbox-runner/internal/config   1.027s
  ok sandbox-runner/internal/ids      1.027s
  ok sandbox-runner/internal/objstore 1.268s
  ok sandbox-runner/internal/sandbox  1.417s
  ok sandbox-runner/internal/store    2.733s
  ok sandbox-runner/internal/worker   3.244s
  ok sandbox-runner/tests/integration 91.289s

test -z "$(gofmt -l .)" && go vet ./...
  exit 0 (empty gofmt output)

docker ps -a --filter label=app=sandbox-runner
  CONTAINER ID   IMAGE     COMMAND   CREATED   STATUS    PORTS     NAMES
  (zero container rows)
```

Milestone gate: review file has no open `fail` rows (21 pass, 1 fixed in 973a412,
1 accepted risk deferred to M3-T4); unit, integration, lint, and container-residue
checks are green. Milestone 2 reported for review.

## Post-M2-T6 follow-ups — review items 24 and 25

Date: 2026-12-27. Imported from leftover worktrees: item 24 router error envelope
(`internal/api/{errors,router}.go`, `internal/api/router_errors_test.go`) and item 25
bounded worker store calls (`internal/worker/{worker,reclaim}.go`,
`internal/worker/store_deadline_test.go`).

Fixed flaky tests (root cause): a store query blocked on a lock can commit on the
server after the client context times out (pgx cancel loses the race with commit), so
the claim or reclaim did happen but the client saw a deadline error. `TestWorkerClaimStoreTimeout`
now enables reclaim with a 2s lease so a late-committed lease is recovered by lease
expiry; `TestWorkerReclaimStoreTimeout` asserts `succeeded` at attempt 2 instead of
requiring the requeue log line, which a late-committing cancel suppresses.

Verify:

```bash
docker compose up -d
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
export S3_ENDPOINT='http://localhost:9000' S3_ACCESS_KEY=minioadmin S3_SECRET_KEY=minioadmin
go test -race -count=15 -tags=integration ./internal/worker/ -run 'TestWorker.*StoreTimeout|TestWorkerHeartbeatStoreTimeoutCancelsRun|TestWorkerStopHeartbeatWhileStoreBlocked'
go test -race -count=1 ./...
go test -race -count=1 -tags=integration ./...
test -z "$(gofmt -l .)" && go vet ./...
docker ps -a --filter label=app=sandbox-runner
```

Observed (all exit 0):

- Stability run: `ok sandbox-runner/internal/worker 37.322s` (15 consecutive runs).
- Unit: `ok` for `internal/api 7.809s`, `internal/config 1.044s`, `internal/ids 1.090s`,
  `internal/sandbox 2.165s`, `internal/store 6.051s`, `internal/worker 10.195s`.
- Integration: same packages plus `internal/objstore 1.646s` and
  `tests/integration 128.679s`, all `ok`.
- `gofmt -l .` prints nothing; `go vet ./...` clean.
- `docker ps -a --filter label=app=sandbox-runner` prints the header only.

## Milestone 3 — OCI Terraform (M3-T1…M3-T5, local validation)

Date: 2026-12-27. Local Terraform tasks M3-T1 through M3-T5 are implemented and
validated with Terraform 1.9.8 in Docker and provider `hashicorp/oci` 9.15.0.
No OCI credentials were used and no cloud resource was created or changed.
`make tf-init`, `make tf-plan`, `make tf-apply`, the VM `stat /etc/sandbox/env`
check, deploy, failover, and k6 are M3-T6/T7 work: they need OCI credentials
and explicit approval for apply.

Plan revision 4 added **M3-T5b (gVisor `runsc` runtime)** after the original
M3 validation. Local runtime-selection and fail-closed startup validation is
recorded under M3-T5b below; the `runsc` container proof is still M3-T6 work on
the ARM workers. Nothing below claims gVisor served a job locally.

### M3-T1 — Terraform scaffold and remote state

Files: `infra/oci/{versions,providers,backend,variables}.tf`,
`infra/oci/terraform.tfvars.example`, `infra/oci/backend.hcl.example`,
`infra/oci/bootstrap/*`, `infra/oci/README.md`; Makefile targets `tf-fmt`,
`tf-init`, `tf-validate`, `tf-plan`, `tf-apply`.

```bash
make tf-fmt
make tf-validate
```

Observed: both exit 0. `fmt -check -recursive` is clean; root and `bootstrap/`
both print `Success! The configuration is valid.` No `*.tfstate*` or
`.terraform/` file is tracked; `backend.hcl`, `terraform.tfvars`, `.terraform/`,
and `dist/` are gitignored.

### M3-T2 — Network, security lists, flow logs, bastion

Files: `infra/oci/network.tf`, `security.tf`, `bastion.tf`, `logging.tf`,
`storage.tf` (flow-log bucket), `outputs.tf`.

```bash
make tf-validate
```

Observed: exit 0, `Success! The configuration is valid.` for root and bootstrap.
The VCN default security list has no rules; five NSGs carry the exact flows;
private subnet has `prohibit_public_ip_on_vnic = true`.

### M3-T3 — Compute and cloud-init

Files: `infra/oci/compute.tf`, `infra/oci/cloud-init/{api,postgres-worker1,worker2}.yaml`,
`infra/oci/variables.tf` (`db_password`, `api_key_hash`, S3 secret inputs),
`infra/oci/outputs.tf` (instance OCIDs and private IPs).

```bash
make tf-validate
```

Observed: exit 0. Boot volumes are 47 GB each (3 × 47 = 141 GB).
Rendered the three templates with `terraform console` using dummy values:
no `${` or `%{` markers remain; all embedded `/bin/sh` scripts pass `sh -n`
(5 scripts); rendered YAML parses with Ruby `YAML.load_stream` (3 files).

### M3-T4 — Release artifacts, systemd units, deploy script

Files: `systemd/sandbox-api.service`, `systemd/sandbox-worker.service`,
`scripts/deploy.sh`, `scripts/failover.sh`; Makefile `release`;
`infra/oci/storage.tf` (artifacts bucket + object PARs); `.gitignore` (`*.par`).

```bash
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 scripts/deploy.sh scripts/failover.sh
make release
file dist/api-linux-amd64 dist/worker-linux-arm64 dist/migrate-linux-arm64
make tf-validate
```

Observed: shellcheck exit 0; `make release` exit 0; `file` reports statically
linked ELF x86-64 for `api-linux-amd64` and statically linked ELF ARM aarch64
for `worker-linux-arm64` and `migrate-linux-arm64`; validate exit 0. `dist/`
(including `dist/pars.env`, `dist/SHA256SUMS`) is gitignored. `deploy.sh` and
`failover.sh` were not run: no VMs exist until M3-T6 apply.

### M3-T5 — Load balancer, TLS, log lifecycle

Files: `infra/oci/lb.tf`, `infra/oci/storage.tf` (logs bucket + 30-day
lifecycle rules on `logs/` and `flowlogs/`), `infra/oci/outputs.tf`
(`lb_public_ip`, `lb_url`), `infra/oci/bootstrap/main.tf` (app IAM user scoped
to the logs bucket + customer secret key), certificate inputs in
`infra/oci/variables.tf`.

```bash
make tf-validate
```

Observed: exit 0, `Success! The configuration is valid.` for root and bootstrap,
no validation warnings. Backend set `api-backends` has exactly one backend:
`api` at `10.0.2.10:8080`; session persistence is not configured.

### M3-T5b — gVisor sandbox runtime (runtime selection and fail-closed startup)

Date: 2026-12-30. Local validation only: the macOS Docker daemon has no `runsc`
(`docker info --format '{{json .Runtimes}}'` lists `io.containerd.runc.v2` and
`runc`), so the integration worker is built with `-tags integration` and
constructs the runner with `"runc"` explicitly. The gVisor install and the
`runsc` job path are M3-T6 work on the ARM workers; nothing here claims a
container ran under gVisor.

Files: `internal/sandbox/{spec.go,runner.go,runtime.go,runner_test.go,docker_context_test.go}`,
`cmd/worker/{main.go,runtime.go,runtime_integration.go}`,
`tests/integration/helpers_test.go`,
`infra/oci/cloud-init/{postgres-worker1,worker2}.yaml`, `scripts/deploy.sh`.

```bash
go test -race -count=1 -run 'TestConfigIsolation|TestConfigIsPure|TestRunnerUsesConstructorRuntime|TestRequireRuntime' -v ./internal/sandbox/
go test -race -count=1 ./internal/sandbox/ ./internal/worker/
go test -race -count=1 -tags=integration ./...
go build ./... && go vet ./... && test -z "$(gofmt -l .)"
make tf-validate
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 scripts/deploy.sh
```

Observed: all exit 0.
- Unit detail: `--- PASS: TestConfigIsolation` (including the `runtime` subtest
  for `runsc`), `--- PASS: TestConfigIsPure`,
  `--- PASS: TestRunnerUsesConstructorRuntime`,
  `--- PASS: TestRequireRuntime` with subtests `registered_runtime`,
  `runsc_omitted`, and `empty_runtime_name`; `ok sandbox-runner/internal/sandbox 1.070s`.
- Required unit run: `ok sandbox-runner/internal/sandbox 1.760s`,
  `ok sandbox-runner/internal/worker 5.220s`.
- Tagged suite: every package `ok`, including
  `ok sandbox-runner/tests/integration 88.893s`; Postgres and MinIO were up via
  `docker compose`. The integration worker built with `-tags integration` used
  `"runc"` explicitly.
- Lint: `go build ./...`, `go vet ./...`, and `gofmt -l .` clean (exit 0).
- Terraform validate: `Success! The configuration is valid.` for root and
  bootstrap (exit 0).
- Worker cloud-init render with dummy values: `postgres-worker1` and `worker2`
  render with no `${` or `%{` markers, parse with Ruby `YAML.load_stream`, and
  all embedded `/bin/sh` scripts pass `sh -n` (6 scripts across the three
  templates).
- `shellcheck` on `scripts/deploy.sh` exited 0.
- Fail-closed startup observed locally: the built worker run against the local
  Docker daemon without `runsc` exited 1 with
  `sandbox runtime: docker runtime "runsc" is not registered (available: io.containerd.runc.v2, runc)`.

## Leftover-worktree imports and flake root-cause

Date: 2026-12-27. Mined the five stale agent worktrees left by earlier sessions
and landed their fixes. Commits: `c9cfdb4` (router envelope + bounded store
calls), `efe00f8` (sweep reaps queued jobs; tolerant attempt label), `236d939`
(worker interval validation), `bbfcdc3` (submit NUL/env-key validation),
`503516c` (`testutil` accepts `testing.TB`), `d938684` (bounded-store test
headroom), `d85d8b6` (M3-T1..M3-T5 infra). The worktrees were removed after
mining; the M4-T0 claim benchmark stays parked.

### Flake root-caused: TestWorkerReclaimStoreTimeout

`TestWorkerReclaimStoreTimeout` failed 1 run in ~10 (`-count=10`, integration).
The failure dump showed the job `failed` at `attempts=2` with `started_at`
null and the worker log ending in `expired lease not requeued ... exhausted`.

Cause: a claim whose client-side context expired (100 ms `StoreCallTimeout`)
still committed on the server while the test's `ACCESS EXCLUSIVE` lock was
released. That spent an attempt with nothing executed. `testutil.SeedJobs`
uses the schema default `max_attempts=2`, so the requeued job had exactly one
attempt left; the relic claim consumed it and the next reclaim exhausted it.
The job therefore never ran attempt 2 and the poll could never see `succeeded`.

Fix: `deadlineSeedJob` raises seeded `max_attempts` to the schema maximum of 5
for the bounded-store tests, the reclaim assertion is `attempts >= 2` (a second
claim can only follow a requeue), and a failing poll now dumps the job row and
the worker log tail.

Accepted risk (not fixed here): in production, a claim lost this way still
spends an attempt. With `max_attempts=2` a single lost claim can fail a job
that never executed. Reconciling a worker's own zombie `leased` rows (re-claim
before expiry) is a design change, deferred.

Verify:

```bash
docker compose up -d
go test -race -count=1 ./...
go test -race -count=1 -tags=integration ./...
go test -race -count=20 -tags=integration ./internal/worker/ \
  -run 'TestWorker.*StoreTimeout|TestWorkerHeartbeatStoreTimeoutCancelsRun|TestWorkerStopHeartbeatWhileStoreBlocked'
test -z "$(gofmt -l .)" && go vet ./...
make tf-fmt && make tf-validate
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 scripts/deploy.sh scripts/failover.sh
docker ps -a --filter label=app=sandbox-runner
```

Observed (all exit 0):

- Unit: `ok` for `internal/api 6.706s`, `internal/config 1.114s`,
  `internal/ids 1.071s`, `internal/sandbox 2.256s`, `internal/store 4.703s`,
  `internal/worker 8.244s`.
- Integration: `ok` for `internal/api 5.839s`, `internal/config 1.059s`,
  `internal/ids 1.043s`, `internal/objstore 1.139s`, `internal/sandbox 2.003s`,
  `internal/store 4.490s`, `internal/worker 7.390s`, `tests/integration 114.557s`.
- Stability: `ok sandbox-runner/internal/worker 66.726s` (20 consecutive runs).
- `gofmt -l .` prints nothing; `go vet ./...` clean.
- `make tf-fmt` and `make tf-validate`: both exit 0, `Success! The configuration
  is valid.` for root and `bootstrap/`.
- Shellcheck v0.10.0 on `scripts/deploy.sh` and `scripts/failover.sh`: clean.


## M4-T0 — Claim-throughput benchmark

Date: 2026-12-21. Files added/changed: `internal/store/bench_test.go` (new, package
`store_test`), `internal/testutil/db.go` (`NewDB`, `SeedTenant`, `SeedJobs`, and
`admin` now accept `testing.TB` so tests and benchmarks share the fixtures; no
signature or behavior change for existing `*testing.T` callers), and this entry.

Benchmark design:

- `BenchmarkClaimJobs/workers=1` and `BenchmarkClaimJobs/workers=8`, both backed by
  the package `TestMain` scratch database (real Postgres, real migrations) via
  `testutil.NewDB`.
- Each op seeds 10,000 queued jobs with `testutil.SeedJobs` while `b.StopTimer()`
  and drains them while the timer runs. Each seed uses a fresh tenant, so every op
  starts from an empty queued set for that tenant; the drain also asserts the
  claimed set equals the seeded set exactly (no misses, no duplicates, no foreign
  jobs).
- Batch size 100 (`ClaimJobs(ctx, workerID, 100, 60s)`). One worker claims 100
  batches sequentially; 8 goroutines with distinct worker IDs claim concurrently
  until `ClaimJobs` returns zero jobs. The 60s TTL exceeds the drain time so no
  lease expires during a measured op.
- Reported metrics: `jobs/s` (10,000 / mean op duration), `ms/batch` (mean op
  duration / mean batches), and for `workers=8` `ms/worker-batch` (wall-clock
  duration a single worker observes per batch while the other 7 claim concurrently,
  i.e. duration / (batches / 8)). A partial drain fails the benchmark.

Environment: Darwin 24.6.0 (macOS) amd64, 13th Gen Intel(R) Core(TM) i5-13450HX,
Go 1.27.5, Docker CLI context `colima` (x86_64 VM), Postgres image
`postgres:17-alpine` (compose service `postgres`). `docker compose up -d postgres`
could not be run in this isolated worktree because the worktree's compose project
name differs and port 5432 is already published by another running
`postgres:17-alpine` container; the benchmark ran against that real Postgres 17
instance at the standard DSN.

Verify sequence:

```bash
docker compose up -d postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go test -run '^$' -bench '^BenchmarkClaimJobs$' -benchtime=5s -count=3 ./internal/store/
test -z "$(gofmt -l .)" && go vet ./...
```

Observed benchmark output (exact, `-count=3`, exit 0):

```text
goos: darwin
goarch: amd64
pkg: sandbox-runner/internal/store
cpu: 13th Gen Intel(R) Core(TM) i5-13450HX
BenchmarkClaimJobs/workers=1-16         	       3	2063970110 ns/op	      4870 jobs/s	        20.53 ms/batch
BenchmarkClaimJobs/workers=1-16         	       3	1754748266 ns/op	      5722 jobs/s	        17.48 ms/batch
BenchmarkClaimJobs/workers=1-16         	       4	1788620590 ns/op	      5605 jobs/s	        17.84 ms/batch
BenchmarkClaimJobs/workers=8-16         	      12	 594000200 ns/op	     16932 jobs/s	         5.697 ms/batch	        45.58 ms/worker-batch
BenchmarkClaimJobs/workers=8-16         	       9	 610797803 ns/op	     16464 jobs/s	         5.865 ms/batch	        46.92 ms/worker-batch
BenchmarkClaimJobs/workers=8-16         	      12	 516372014 ns/op	     19458 jobs/s	         4.994 ms/batch	        39.95 ms/worker-batch
PASS
ok  	sandbox-runner/internal/store	126.272s
```

Summary:

| Case | jobs/s (3 runs) | approx per-batch claim latency |
| --- | --- | --- |
| workers=1 | 4870, 5722, 5605 (mean ~5399) | 20.53, 17.48, 17.84 ms/batch |
| workers=8 | 16932, 16464, 19458 (mean ~17618) | 5.70, 5.87, 4.99 ms/batch (~3.1x single-worker throughput); per-worker wall-clock 39.95–46.92 ms/worker-batch |

Checks:

- `go vet ./...` → exit 0, no output.
- `test -z "$(gofmt -l .)"` → verified clean for the changed files (`gofmt -l
  internal/store/bench_test.go internal/testutil/db.go` printed nothing).
- `go test -run '^$' -count=1 ./...` → every package's test files compile, including
  all existing `*testing.T` callers of `testutil.NewDB`, `SeedTenant`, and
  `SeedJobs`.

Recorded deviations:

- The exact compose command could not be issued from this worktree because port
  5432 was already held by another running `postgres:17-alpine` container in the
  same Colima Docker context; measurements used that live Postgres 17 instance via
  `TEST_DATABASE_URL`. No numbers were fabricated.
- `-benchtime=5s` yields a small `b.N` (3–4 for one worker, 9–12 for eight) because
  one op drains 10,000 rows; the three `-count=3` samples are all reported above.

## M3-T6 — k6 bench script, seed script, local verification

Date: 2026-12-30. Files added/changed: `bench/k6/jobs.js` (new),
`scripts/seed.sh` (new), `Makefile` (`bench` target passes `BASE_URL`, `API_KEY`,
`IMAGE`, `RATE`, `ITERATIONS`, and `POLL_TIMEOUT_MS` into the pinned
`grafana/k6:0.54.0` container), and this entry. The cloud M3-T6 run (Terraform
apply, seeding the real ARM-1, cross-VM failover, and the 1,000-iteration k6
benchmark) was **not** run: it needs OCI credentials and explicit approval for
apply, and this task forbids touching cloud resources. The numbers below are
local smoke evidence that the artifacts work, not the M3-T6 production
measurements.

### Bench script

`bench/k6/jobs.js` runs a `constant-arrival-rate` scenario: 1,000 iterations
at 8 rps by default (125s), unique `Idempotency-Key` per POST, submit body
`{"image":<digest-pinned>,"argv":["sh","-c","true"],"timeout_seconds":30,"max_attempts":1}`,
and polls `GET /v1/jobs/{id}` until `succeeded` or `failed`. `BASE_URL` and
`API_KEY` come from the k6 environment (the script throws if either is unset and
never prints the key). The default image is the multi-arch manifest-list digest
of `alpine:3.20` from `docker buildx imagetools inspect alpine:3.20`:
`sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc`.
Custom trends: `post_jobs_duration`, `get_job_duration`, and
`queue_to_marked_running` (`started_at - created_at` in ms; `started_at` is the
`MarkRunning` timestamp). `summaryTrendStats` includes `p(50)` and `p(99)`;
thresholds fail the run on any HTTP error, failed check, or iteration count
other than the configured count.

Local smoke: started `cmd/api` (`LISTEN_ADDR=127.0.0.1:18080`,
`RATE_LIMIT_RPS=10`, `RATE_LIMIT_BURST=20`, `ALLOWED_IMAGE_PREFIXES=alpine`,
S3 disabled) and `cmd/worker` (`WORKER_CONCURRENCY=4`,
`WORKER_POLL_INTERVAL=200ms`, `DOCKER_HOST=unix://$HOME/.colima/default/docker.sock`)
against the already-running compose Postgres 17 (`001_init` and
`002_queued_not_started` applied), seeded the dev tenant with
`db/seed_dev.sql`, and pre-pulled the alpine digest. Then ran:

```bash
BASE_URL=http://host.docker.internal:18080 API_KEY=dev-key-change-me \
  ITERATIONS=10 RATE=5 POLL_TIMEOUT_MS=30000 make bench
```

Observed (exit 0):

- `iterations` = 10 (threshold `count==10` passed), `checks` 246/246 = 100.00%,
  `http_req_failed` 0/226 = 0.00%; POST `201`, GET `200`, every job reached
  `succeeded`.
- `post_jobs_duration`: p(50)=18.77ms, p(99)=159.34ms.
- `get_job_duration`: p(50)=11.73ms, p(99)=149.88ms.
- `queue_to_marked_running`: p(50)=1.24s, p(99)=1.99s.
- This was a 10-iteration smoke on macOS/Colima with 4 worker slots; the full
  1,000-iteration ~8 rps run on the OCI ARM workers remains for M3-T6 with
  cloud access, so no production throughput claim is made here.

### Seed script

`scripts/seed.sh` requires an operator-supplied `API_KEY` (16–128 printable
ASCII; never generated or printed), computes its SHA-256 locally, queries
`schema_migrations` on ARM-1 over SSH, aborts listing every embedded migration
version missing from the database (at minimum `001_init` and
`002_queued_not_started`) before inserting anything, then upserts the tenant
(default `operator`) and `api_keys` row in one transaction.

Verified locally with a temporary Postgres database and an SSH/sudo shim that
routed the remote `psql` calls into the compose Postgres (no cloud host used):

- Database containing only `001_init` in `schema_migrations`: exit 1, stderr
  `seed aborted: schema_migrations is missing: 002_queued_not_started`, and
  `tenants` remained `0`.
- Both migrations present: `INSERT 0 1` for tenant and key; the stored
  `key_hash` matched the local SHA-256 of the supplied test key; the script
  output did not contain the key.
- Immediate rerun: `INSERT 0 0` twice, tenant/key counts stayed `1|1`
  (idempotent).
- Temporary database was dropped and the local smoke rows removed; the shared
  compose database is back to `tenants|api_keys|jobs = 0|0|0`.

### Validation

```bash
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 \
  scripts/seed.sh scripts/deploy.sh scripts/failover.sh
go build ./...
```

Observed: shellcheck v0.10.0 exit 0 with no findings; `go build ./...` exit 0
(`BUILD_OK`). `docker ps -a --filter label=app=sandbox-runner` was empty after
the smoke run.

Recorded deviations:

- The first seed-script run failed on this device's Bash 3.2 with
  `SSH_ARGS[@]: unbound variable` when `SSH_CONFIG` was unset. The script builds
  the `ssh` invocation without an empty array expansion; the retest passed.
- The local smoke used `host.docker.internal` because the k6 container runs on
  Colima; the `make bench` target still uses `--network host` per the plan for
  the OCI/Linux case. The small smoke run is not the M3-T6 1,000-submission
  acceptance run.

## M3 security audit fixes — F1, F2, F3

Date: 2026-12-30. Scope: `infra/oci/cloud-init/{api,postgres-worker1,worker2}.yaml`,
`scripts/deploy.sh`, `scripts/failover.sh`, `infra/oci/variables.tf`.

Changes recorded:

- F1: the DB password is written to `/etc/sandbox/db_password` (root:root, `0600`)
  instead of being embedded in the setup script; `sandbox-setup-postgres` is
  `0700`, reads the password from that file, passes it with `psql -v "pw=$pw"`
  into a single-quoted `<<'SQL'` heredoc using `:'pw'`, then removes the file.
- F2: `/opt/sandbox/bin` is created `root:root 0755` in all three cloud-init
  templates and in `deploy.sh`; `sandbox-fetch` installs binaries root-owned.
- F3: `deploy.sh` sends the artifact PAR to `sandbox-fetch` on stdin (and the
  helper gives it to `curl --config` from a `0600` file), so the URL is not in
  remote argv; `failover.sh` sends the API key to `curl --config -` on stdin;
  `artifact_par_expires` default tightened from `2029-12-31T23:59:59Z` to
  `2027-12-31T23:59:59Z`.

Verify commands:

```bash
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 \
  scripts/deploy.sh scripts/failover.sh scripts/seed.sh
make tf-validate
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
go build ./... && go vet ./... && go test -race -count=1 ./...
```

Observed (all exit 0):

- shellcheck v0.10.0 on the three repository scripts: clean. Shellcheck on the
  six embedded `/bin/sh` scripts extracted from the rendered templates: clean.
- Rendering check: rendered all three templates with Terraform 1.9.8
  `templatefile` using `db_password` = ``p'a$s"s\`w`` (single quote, dollar,
  double quote, backslash, backtick); `docker run ... hashicorp/terraform:1.9.8`
  apply/output produced the rendered files. No `${` or `%{` placeholders
  remain; Ruby `YAML.load_stream` parses all three; all 6 embedded scripts pass
  `sh -n`; `sandbox-setup-postgres` renders `permissions: "0700"` and contains
  no password literal.
- Password fidelity: against the local PostgreSQL 17 instance, the same
  `psql -v "pw=$pw"` + stdin `SELECT :'pw'` pattern returned the password
  byte-for-byte, including every adversarial character above.
- Curl config check: a local HTTP probe confirmed `--config -` with the escaped
  `Authorization: Bearer ...` header delivered the exact key containing `"`,
  `\`, `$`, and a backtick, with the key absent from process argv.
- `make tf-validate`: `Success! The configuration is valid.` for root and
  bootstrap, plus `terraform fmt -check -recursive` clean.
- `go build ./...` and `go vet ./...`: clean. `go test -race -count=1 ./...`:
  `ok` for `internal/api 3.608s`, `internal/config 1.031s`, `internal/ids
  1.025s`, `internal/sandbox 1.472s`, `internal/store 2.821s`, `internal/worker
  5.216s`; packages without tests reported `[no test files]`.

Not exercised: no live OCI VMs are deployed in this change, so the cloud-init
runs, remote `deploy.sh` transfer, and failover flow were verified by render,
static analysis, and local `psql`/`curl` probes only.

## R3 — jittered retry backoff via `next_run_at`

Date: 2026-12-30. Files: `db/migrations/003_next_run_at.sql`,
`internal/store/lease.go`, `internal/store/lease_test.go`,
`internal/testutil/db.go`, `internal/worker/worker_test.go`,
`db/validation/001_lifecycle.sql`, `docs/spec.md`, `docs/architecture.md`.

- Migration adds `jobs.next_run_at timestamptz NOT NULL DEFAULT now()` and rebuilds
  `jobs_claim_idx` as `(next_run_at, created_at, id) WHERE status = 'queued'`.
- `ClaimJobs` adds `next_run_at <= now()` and orders by `next_run_at, created_at, id`.
- `ReclaimExpired` requeue branch sets
  `next_run_at = now() + make_interval(secs => least(60, power(2, attempts)) * (0.9 + random() * 0.2))`.
  Exhausted jobs leave `next_run_at` unchanged.
- Blast-radius protocol: `\d+ jobs` before the migration showed no `next_run_at` and
  the old `jobs_claim_idx (created_at, id) WHERE status = 'queued'` index;
  `rg` found the only `ClaimJobs`/`ReclaimExpired` callers in `internal/worker`; contract
  docs and the lifecycle proof were updated in the same change.
- Tests added/updated: `TestReclaimExpired` asserts a requeued job is not claimable
  until the backoff elapses (verified by immediate `ClaimJobs` returning 0 after
  reclaim, then clearing `next_run_at` to simulate clock passage — no sleeps).
  `TestReclaimBackoff` drives attempts 1–4 and asserts the requeue delay falls in
  `[0.88, 1.12] × 2^attempts` seconds (the ±10% jitter window plus query-latency
  slack), and probes the SQL backoff term: `least(60, power(2, 5)) = 32`,
  `least(60, power(2, 10)) = 60` (the 60s cap is unreachable through the lifecycle
  because `jobs_attempts_bounds` limits `attempts` to 5).
- Verification environment note: `docker compose up -d postgres` could not bind port
  5432 because a matching Postgres 17 compose container from another thread in the
  same Colima context already held it. All DB tests therefore ran against that
  already-running server at the standard `TEST_DATABASE_URL`
  (`postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable`).

Commands run and observed (all exit 0):

```bash
TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable' \
  go test -race -count=1 ./...
test -z "$(gofmt -l .)" && go vet ./...
```

- `internal/api` ok 3.750s, `internal/config` ok 1.030s, `internal/ids` ok 1.025s,
  `internal/sandbox` ok 1.511s, `internal/store` ok 2.919s, `internal/wiro` ok 1.102s,
  `internal/worker` ok 7.518s; `gofmt`/`go vet` clean.
- `db/validation/001_lifecycle.sql` passed against a migrated scratch database
  (`VALIDATION_OK`).
- `EXPLAIN (ANALYZE, BUFFERS)` on the new claim statement with 20,000 queued rows:
  `Index Scan using jobs_claim_idx on jobs`, `Index Cond: (next_run_at <= now())`,
  `Filter: ((attempts < max_attempts) AND (status = 'queued'::text))`; update join via
  `Index Scan using jobs_pkey`; no `Seq Scan`.

Not exercised: live OCI deployment or worker draining against a real backlog; the
backoff cap relies on direct SQL assertion because the schema bounds `attempts <= 5`.
## R2 — sandbox.deadline label + host-side deadline reaper

Date: 2026-12-30. Scope: `internal/sandbox/{spec,runner,container,reaper}.go`,
`cmd/worker/main.go`, `systemd/sandbox-reaper.{service,timer}`,
`infra/oci/cloud-init/{postgres-worker1,worker2}.yaml`, `scripts/deploy.sh`.

Changes recorded:

- Every job container now carries `sandbox.deadline=<unix epoch>` derived at
  creation from creation time + effective job timeout (falling back to the 1h max) +
  a 30 s grace. The label is set in the pure `config` builder and asserted by unit
  tests for positive, zero, and negative timeouts.
- `sandbox.ReapExpired(ctx, cli, now)` lists `app=sandbox-runner` containers on the
  local Docker daemon and force-removes any whose `sandbox.deadline` is at or before
  `now`. Missing, non-numeric, zero, and negative deadlines are ignored; Docker
  NotFound on remove counts as success; any other remove error is returned.
- `cmd/worker` gains a one-shot `reap` subcommand (same deployed binary, no new
  artifact/PAR) that runs `sandbox.ReapExpired` without opening Postgres or S3.
- `sandbox-reaper.timer` runs `/opt/sandbox/bin/worker reap` every 30 s on each
  worker VM, independent of the worker process. Both worker cloud-init templates and
  `scripts/deploy.sh` install and enable the timer.

Verify commands:

```bash
docker compose up -d --wait postgres
export TEST_DATABASE_URL='postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable'
gofmt -l . && go vet ./... && go test -race -count=1 ./...
make tf-validate
```

Observed (all exit 0):

- `go test -race -count=1 ./...` against live PostgreSQL: `ok` for `internal/api`,
  `internal/config`, `internal/ids`, `internal/sandbox`, `internal/store`,
  `internal/wiro`, `internal/worker` (packages without tests
  `[no test files]`).
- `make tf-validate`: `Success! The configuration is valid.` for root and bootstrap
  plus `terraform fmt -check -recursive` clean.
- Template parse: Ruby YAML loaded all three cloud-init templates; both worker
  templates embed `sandbox-reaper.service` and `sandbox-reaper.timer` byte-for-byte
  identical to `systemd/`, and their `runcmd` enables `sandbox-reaper.timer`.
- Live Docker probe (colima, `DOCKER_HOST` pointing at the colima socket): created
  four containers — expired `app=sandbox-runner` (deadline 1), live `app=sandbox-runner`
  (deadline now+300s), unlabeled `app=sandbox-runner`, and expired `app=other`.
  `go run ./cmd/worker reap` logged `reaper finished removed=1`; only the expired
  `app=sandbox-runner` container was removed, the other three were kept.

Not exercised: no OCI VM was booted, so the systemd timer's 30 s cadence was verified
by unit-file inspection and template render only.

## Host setup script — two-laptop local test

Date: 2026-12-30. Scope: `scripts/setup-local-host.sh`.

Adds an idempotent host bootstrap for Ubuntu Server 24.04 / Debian on x86_64 or
aarch64: installs `docker.io` via apt, enables and starts docker, adds the sudo
invoking user to the docker group, installs the pinned gVisor runsc 20260817.0
with sha512 verification via `runsc install`, restarts docker, asserts `runsc` in
`docker info --format '{{json .Runtimes}}'`, pre-pulls the pinned multi-arch
alpine digest and prints next steps. It re-execs itself with sudo when not root
and never prints secrets.

Verify commands:

```bash
bash -n scripts/setup-local-host.sh
docker run --rm -v "$PWD:/mnt:ro" koalaman/shellcheck:v0.10.0 /mnt/scripts/setup-local-host.sh
```

Observed (both exit 0, no output):

- `bash -n: clean (exit 0)` — syntax accepted.
- `shellcheck: clean (exit 0)` — no findings at v0.10.0.

Not exercised: the script was not run on a Linux host — this workspace is
macOS, so apt, systemd, `runsc install`, and the docker group changes were not
executed live. They mirror the cloud-init `sandbox-setup-runsc` block in
`infra/oci/cloud-init/worker2.yaml`; run the script on each laptop and check the
printed runtime and docker version before starting workers.

## M3-T6 — local two-node failover on laptops

Date: 2026-12-30. A local two-node substitute for the M3-T6 cross-VM ARM proof.
No repository files changed for this run; binaries were built from `main` at
`ee764de` (`go build` for linux/amd64: `api`, `worker`, `migrate`). The cloud
M3-T6 items — Terraform apply, seeding ARM-1, cross-VM failover on ARM, and the
1,000-iteration k6 benchmark — remain unrun because this environment has no OCI
credentials. Everything below is what was observed on the two laptops, not the
M3-T6 production measurements.

### Environment (verified live)

- node-1: Ubuntu 24.04 x86_64, 6 GB RAM, Docker 29.1.3, gVisor `runsc`
  release-20260817.0. Postgres 17 container (`postgres:17-alpine`, database/user/
  password `sandbox`), API on `:8080`, worker `WORKER_ID=node1-worker`.
- node-2: Debian x86_64, 1 GB RAM, Docker 20.10.24, gVisor `runsc`
  release-20260817.0, worker `WORKER_ID=node2-worker`, `DATABASE_URL` pointing at
  node-1's Postgres over the LAN (`192.168.1.16:5432`).
- Both nodes: migrations `001_init`, `002_queued_not_started`, `003_next_run_at`
  applied; dev tenant seeded from `db/seed_dev.sql`. Both workers ran the regular
  (non-integration) worker build, so job containers use the `runsc` runtime.

### Cross-host failover (node-1 worker SIGKILL → node-2 completes attempt 2)

Submitted job `f4bd6970-bd55-44ca-98af-fc25eab54f0e` with image
`alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc`,
argv `["sh","-c","sleep 15"]`, `timeout_seconds=60`, `max_attempts=2`.

Observed:

- After submit the row was `status=running`, `attempts=1`, `worker_id=node1-worker`,
  `lease_expires_at=2026-12-30T08:41:24.032911Z` (attempt 1 claimed on node-1).
- The node-2 worker was started, then the node-1 worker was `SIGKILL`ed
  (`pkill -9`).
- The node-2 worker logged `expired lease requeued` at `08:41:31.75Z`, started
  attempt 2 at `08:41:34.076253Z`, and finished it at `08:41:56.10498Z`.
- Final DB row: `status=succeeded`, `attempts=2`, `worker_id=node2-worker`,
  `exit_code=0`, `failure_reason` null.
- Immediately afterward node-2 held zero sandbox containers; node-1 still held the
  orphaned attempt-1 container (`Exited (0)`, label
  `sandbox.job_id=f4bd6970-bd55-44ca-98af-fc25eab54f0e`). Restarting the node-1
  worker removed it through the startup sweep, leaving zero containers on both
  nodes.

Difference from the M3-T6 pass criteria: the local run has no load balancer, so LB
health was not measured, and the failover direction is reversed (attempt 1 on
node-1, attempt 2 on node-2) compared with the planned ARM-2 → ARM-1 sequence.
The `attempts=2`, `succeeded`, `exit_code=0`, different `worker_id`, orphan-then-swept
container behavior and lease reclaim all matched.

### gVisor (`runsc`) evidence

Job `d5a2fcaa-d4c8-44d9-a6cd-27bad55edf2a` ran in container `9f722e9f8881` on
node-2. `docker inspect` on that container reported:

- runtime `runsc`
- `NetworkMode=none`
- rootfs read-only
- user `65534:65534`
- `CapDrop=["ALL"]`
- `SecurityOpt=["no-new-privileges:true"]`

### OOM under gVisor

Job `d598fd7a-5139-43d9-927f-69c90351550e` (an `awk` memory hog, `memory_mb=64`,
`max_attempts=1`) failed with `attempts=1`, `worker_id=node1-worker`,
`failure_reason=oom_killed`, `exit_code` null. gVisor surfaces `OOMKilled` as
expected, so the M2-T5 OOM proof holds under `runsc` on this local run.

Not exercised / still open: Terraform apply on OCI, seed on ARM-1, cross-VM
failover on the ARM workers, rendered user-data placeholder check, and the
1,000-iteration k6 benchmark on the ARM workers.

## M3-T6 preflight — script fixes and credential-free checks

Date: 2026-12-30. Scope: `scripts/deploy.sh`, `scripts/failover.sh`,
`Makefile`, `docs/verification.md`. The cloud run (Terraform apply, deploy,
seed on ARM-1, cross-VM failover, 1,000-iteration k6 benchmark) still requires
OCI credentials and explicit apply approval; nothing below touches OCI.

Fixes:

- `deploy.sh` and `failover.sh` expanded an empty `SSH_ARGS` array under
  `set -u`, which aborts on macOS Bash 3.2 (`SSH_ARGS[@]: unbound variable`)
  whenever `SSH_CONFIG` is unset. Both now branch between `ssh -F "$SSH_CONFIG"`
  and plain `ssh`, matching `seed.sh`.
- `deploy.sh` default SSH hosts now match the repository convention
  (`API_HOST=api`, `ARM1_HOST=arm1`, `ARM2_HOST=arm2`), the same as `seed.sh`,
  `failover.sh`, and the README examples.
- `make tf-plan` now passes `-detailed-exitcode` so the M3-T7 drift gate
  (`0` = no drift, `2` = changes present) works as written in `docs/plan.md`.
- `failover.sh` now reads `HostConfig.Runtime` of the attempt-1 orphan on ARM-2
  before unmasking and fails unless it is `runsc`, printing the observed value
  for the M3-T6 pass criterion.
- `compute.tf` boot volumes are 50 GB instead of 47 GB: OCI requires an
  explicit custom boot volume on a Linux platform image to be at least max(image
  default, 50 GB). Total 150 GB stays under the 200 GB Always Free cap.
- Makefile `TF_RUN` passes `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`
  into the Terraform container when exported, so `make tf-init`/`tf-plan`/
  `tf-apply` can reach the S3-compatible state backend (only `deploy.sh` did
  before). The OCI PEM path in `terraform.tfvars` must still be visible inside
  the container: either place it under `infra/oci/` (mounted at `/work`) or
  override `TF_RUN` with `-v "$HOME/.oci:/oci:ro"` and point the var at
  `/oci/<key>.pem`.

Verify commands and observed results:

```bash
bash -n scripts/*.sh
docker run --rm -v "$PWD:/mnt" -w /mnt koalaman/shellcheck:v0.10.0 \
  scripts/seed.sh scripts/deploy.sh scripts/failover.sh
make tf-fmt
make tf-validate
docker run --rm -v "$PWD/bench/k6:/scripts" grafana/k6:0.54.0 inspect \
  -e BASE_URL=https://example.com -e API_KEY=xxxxxxxxxxxxxxxx /scripts/jobs.js
```

- `bash -n`: exit 0, no output.
- shellcheck v0.10.0 on the three scripts: exit 0, no findings (including the
  new orphan-runtime block in `failover.sh`).
- `make tf-fmt`: exit 0; `make tf-validate`: `Success! The configuration is
  valid.` for root and bootstrap.
- `k6 inspect`: exit 0; scenario `jobs` is `constant-arrival-rate`, `rate: 8`,
  `duration: 2m5s`, thresholds `iterations count==1000`.
- Before the fix, `API_URL=... API_KEY=... IMAGE=alpine ./scripts/failover.sh`
  aborted at `line 41: SSH_ARGS[@]: unbound variable`; after the fix it reaches
  the first `ssh arm1` call.
- `DATABASE_URL` against a temporary PostgreSQL 17 container, `go run
  ./cmd/migrate`: applied `001_init`, `002_queued_not_started`,
  `003_next_run_at`.
- `scripts/seed.sh` with an ssh/sudo/psql shim into that temp DB: first run
  `INSERT 0 1` for tenant and key, stored hash equals local SHA-256 of the
  test key, key absent from output; rerun `INSERT 0 0` twice; deleting
  `003_next_run_at` from `schema_migrations` made it exit 1 with `seed
  aborted: schema_migrations is missing: 003_next_run_at`. Temp container was
  removed afterwards.
- `curl -I` on the pinned gVisor release
  (`storage.googleapis.com/gvisor/releases/release/20260817.0/aarch64/runsc.sha512`):
  HTTP 200.

Not run: `make tf-init`, `make tf-plan`, `make tf-apply`, `scripts/deploy.sh`,
`scripts/failover.sh` on VMs, `make bench` against the LB — all need OCI
credentials, apply approval, and live ARM hosts.

## M3-T6/M3-T7 — self-hosted 2-node cluster: Terraform deploy, failover, k6 benchmark, evidence

Date: 2026-12-30. Measured on the two local laptops (`node-1` 192.168.1.16,
`node-2` 192.168.1.18) after `infra/local` Terraform (PR #19, `b34b25d`)
applied and the Mac-relayed bridge for node-2's Postgres access was in place.
The OCI ARM path and its cross-VM run remain unrun (no OCI credentials); every
number below is from these two hosts.

### Terraform deploy

- `terraform validate`/`plan`/`apply` in `infra/local`: `Apply complete!
  Resources: 4 added, 0 changed, 0 destroyed.` (`postgres`, `node[node-1]`,
  `node[node-2]`, `migrate_seed`), 56s. Binaries on both nodes replaced with
  builds from `b34b25d` (sha256 matches `dist/`); the three drifted systemd
  units rewritten to `/usr/lib/systemd/system`; `sandbox-reaper.timer`
  unchanged; `sandbox-postgres` untouched; `migrate` reported `no migrations
  applied`.
- Re-plan: `No changes. Your infrastructure matches the configuration.`
  (`-detailed-exitcode` exit 0).
- Post-apply e2e from the Mac via the relay (`http://127.0.0.1:18080`): job
  `8c5a458a-25a1-4e4a-8ca2-49ec35ca85c7` succeeded `exit_code=0`, `attempts=1`
  on `node2-worker`, proving node-2's relay DB path and the refreshed worker.
- Known gap: `GET /v1/jobs/<id>/logs` returns `logs_not_ready` because the
  local `/etc/sandbox/env` has no S3/objstore settings.

### Cross-host failover (node-1 ↔ node-2)

- Job `18bdebdf-becb-46a7-aba3-cabb7434ff15`: attempt 1 on `node2-worker`
  (orphan container runtime `runsc`), attempt 2 `succeeded` with
  `exit_code=0` on `node1-worker`; both nodes ended with 0
  `app=sandbox-runner` containers.
- An earlier proof (`f4bd6970-bd55-44ca-98af-fc25eab54f0e`) ran attempt 1 on
  `node1-worker`, attempt 2 on `node2-worker`, `status=succeeded`, `attempts=2`,
  `exit_code=0`. Postgres is on node-1's loopback, so node-2's `DATABASE_URL`
  points at the Mac relay (`192.168.1.19:15432`) until Wi-Fi AP client
  isolation is disabled.

### Worker concurrency before the benchmark

Both nodes had the SAND-30 systemd drop-in still in place
(`/etc/systemd/system/sandbox-worker.service.d/concurrency.conf`,
`Environment=WORKER_CONCURRENCY=4`). Worker startup logs confirmed the
effective values: `node-1 … "concurrency":4`, `node-2 … "concurrency":4`
(8 slots total across the cluster; 2 cores per node, node-2 has 1 GB RAM).

### k6 benchmark

Command (run on node-1 against node-1's loopback API; same `jobs.js` and
image as `make bench`, API key supplied from `~/sandbox-cluster.env` and not
recorded here):

```bash
docker run --rm --network host \
  -e BASE_URL=http://127.0.0.1:8080 -e API_KEY="$API_KEY" \
  -e IMAGE=alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc \
  -e ITERATIONS=1000 -e RATE=8 -e POLL_TIMEOUT_MS=120000 \
  -v /tmp/bench-k6:/scripts grafana/k6:0.54.0 run /scripts/jobs.js
```

Observed (exit 99, thresholds crossed at 2026-12-30T13:06:47Z):

```text
iterations.....................: 154    0.630652/s      (threshold count==1000 FAILED)
dropped_iterations.............: 847    3.468588/s
http_reqs......................: 131938 540.305264/s
http_req_failed................: 0.00%  0 out of 131938    (PASSED)
checks.........................: 99.92% 132045 out of 132149 (FAILED)
  ✓ POST /v1/jobs is 201
  ✓ GET /v1/jobs/{id} is 200
  ✗ job reaches a terminal status       37% (✓ 57 / ✗ 97)
  ✗ job status is succeeded             87% (✓ 50 / ✗ 7)
post_jobs_duration.............: p(50)=239.36ms p(90)=423.65ms p(95)=474.29ms p(99)=648.25ms
get_job_duration...............: p(50)=8.3ms     p(99)=66.81ms
queue_to_marked_running........: p(50)=45.69s    p(90)=1m33s p(95)=1m41s p(99)=1m45s max=1m46s
```

DB outcome for the query window (created 12:54:42–13:04:46Z): 155 rows — 144
`succeeded`, 7 `failed/timed_out`, 4 `failed/sandbox_error` (sums to 155);
claim split `node1-worker` 58, `node2-worker` 97 (also sums to 155). k6
executed 154 iterations, so the window captured one adjacent boundary job from
nearby cluster activity in addition to this run's 154 jobs; that single row is
not separated out in the query, so the run's own row-by-row totals differ from
these aggregates by that one boundary row.

Comparison with the pre-bridge SAND-30 run (157/1000 iterations, 8 rps, two
2-core hosts): the bottleneck is worker job throughput (~0.63 completed
iterations/s here, ~1 job/s then), not API latency — `POST` stays ~239 ms p50
and `GET` 8.3 ms p50, `http_req_failed` is 0, and queue wait grows to
p50 45.7 s / p99 1m45s because jobs back up behind the runners. With
`WORKER_CONCURRENCY=4` already effective on both nodes (8 slots total) and no
gain over the earlier run, raising concurrency further is not the fix on
2-core hosts: each gVisor container start/finish is CPU-bound, and node-2 adds
a soft-fail risk (it has 1 GB RAM; 4 of the run's failures were
`sandbox_error` on that node). Reaching 1,000 iterations at 8 rps
(~8 jobs/s) needs more cores, not more slots: roughly an 8x increase in
worker CPU capacity (e.g. the OCI ARM workers) or a reduced benchmark rate for
the two-laptop cluster. `WORKER_CONCURRENCY` remained 4 on both nodes; unit
files were not hand-edited because the units are Terraform-managed.

### Step 8 evidence

`node-1`:

```text
runsc version release-20260817.0 (spec: 1.2.1)
docker info --format '{{json .Runtimes}}' → contains "runsc":{"path":"/usr/local/bin/runsc"}
docker ps -aq --filter 'label=app=sandbox-runner' → 0 lines
systemctl is-active sandbox-worker sandbox-reaper.timer → active, active
systemctl is-active sandbox-api → active
schema_migrations → 001_init, 002_queued_not_started, 003_next_run_at
OOM over-limit job: d598fd7a-5139-43d9-927f-69c90351550e → status=failed,
  attempts=1, failure_reason=oom_killed, exit_code null, worker_id=node1-worker
```

`node-2`:

```text
runsc version release-20260817.0 (spec: 1.2.1)
docker info --format '{{json .Runtimes}}' → contains "runsc":{"path":"/usr/local/bin/runsc"}
docker ps -aq --filter 'label=app=sandbox-runner' → 0 lines
systemctl is-active sandbox-worker sandbox-reaper.timer → active, active
```

Not exercised: OCI Terraform apply, seed on ARM-1, cross-VM failover on the
ARM workers, and the 1,000-iteration k6 benchmark on the ARM workers (no OCI
credentials in this environment).

## Worker concurrency sweep — WORKER_CONCURRENCY 1/2/4/8 with per-stage timings

Date: 2026-12-30. Self-hosted two-node cluster: node-1 (Ubuntu 26.04, 2 vCPU,
Postgres 17 + sandbox-api + sandbox-worker) and node-2 (Debian, 2 vCPU,
sandbox-worker), both running job containers under gVisor `runsc` in systrap
mode (no `/dev/kvm`). Motivated by the 1,000-iteration k6 run at 8 rps that
completed 154 iterations (0.63 jobs/s, `queue_to_marked_running` p50 45 s).

### Instrumentation added

Before this change a claim exposed only the worker histogram
`sandbox_job_duration_seconds` (whole `execute`) and the job row timestamps
(`created_at`, `started_at`, `finished_at`); nothing inside a claim or inside
`sandbox.Runner.Run` was timed. Added without changing behaviour or the HTTP
surface:

- `sandbox.Result.Stages` (`map[string]time.Duration`, `internal/sandbox/result.go`)
  with `image_inspect`, `create`, `attach`, `start`, `wait`, `stop`, `inspect`,
  `drain`, `stdin`, `remove` laps recorded in `internal/sandbox/runner.go`.
- Worker histogram `sandbox_job_stage_duration_seconds{stage}`
  (`internal/worker/metrics.go`) observing the runner laps as `sandbox_*` plus
  worker-side `claim_sweep`, `mark_running`, `sandbox_run`, `log_upload`,
  `complete`. Documented in `docs/spec.md` §11.
- One structured log line per attempt: `msg="job stages"` with `job_id`,
  `attempt`, `worker_id`, `status` and `stage_ms` (milliseconds per stage). No
  tenant, payload, env value, or secret is logged.

### Method

Instrumented worker built from this branch was installed on both nodes
(`/opt/sandbox/bin/worker`). Each round: set `WORKER_CONCURRENCY` in the
systemd drop-in on both nodes, `daemon-reload`, restart `sandbox-worker`,
confirm the `worker started` line reports the new concurrency, drain the
cluster to zero queued/running jobs and zero sandbox containers, then submit a
burst of 20 identical `alpine` `sh -c true` jobs (`timeout_seconds=30`,
`max_attempts=1`) with fresh idempotency keys through the API on node-1 and
wait until every job reached `succeeded`. Timings come from the `jobs` row
(`created_at`, `started_at`, `finished_at`) and the worker `job stages` lines.
Two rounds per concurrency (40 jobs each, all succeeded), concurrency restored
to 4 afterwards.

Commands (SSH key auth; the operator key was passed via `API_KEY` and is not
recorded):

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o worker-linux-amd64 ./cmd/worker
scp worker-linux-amd64 node-1:/tmp/worker-sweep   # and node-2
ssh node-1 'sudo install -m 0755 /tmp/worker-sweep /opt/sandbox/bin/worker'   # and node-2

# per concurrency N in 1,2,4,8, per node node-1/node-2:
ssh $node "sudo sh -c 'printf \"[Service]\nEnvironment=WORKER_CONCURRENCY=N\n\" > \
  /etc/systemd/system/sandbox-worker.service.d/concurrency.conf' && \
  sudo systemctl daemon-reload && sudo systemctl restart sandbox-worker"
ssh $node 'sudo journalctl -u sandbox-worker -n 4 --no-pager -o cat | grep "worker started"'

# per round (two rounds each; SSH tunnel 127.0.0.1:18080 -> node-1:8080):
API_KEY=... python3 harness.py --n 20 --label cNrR --out round-cNrR.json
```

### Results

`queue→running` is `started_at − created_at`; `sandbox_run` is the wall time of
one `Runner.Run` (image inspect + create + attach + start + wait + inspect +
drain + remove) per job. Values are milliseconds over the 40 jobs unless noted.

| WORKER_CONCURRENCY (node / cluster slots) | jobs/s r1 | r2 | pooled | queue→running p50 | p99 | sandbox_run p50 | p99 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 / 2 | 0.445 | 0.442 | 0.444 | 18965 | 39508 | 3393 | 5669 |
| 2 / 4 | 0.610 | 0.604 | 0.607 | 14080 | 27375 | 5607 | 7671 |
| 4 / 8 | 0.664 | 0.697 | 0.680 | 9083 | 20558 | 10200 | 13330 |
| 8 / 16 | 0.642 | 0.665 | 0.653 | 786 | 21121 | 18516 | 26223 |

Per-stage p50 / p99 (ms):

| stage | c=1 p50 / p99 | c=2 p50 / p99 | c=4 p50 / p99 | c=8 p50 / p99 |
| --- | --- | --- | --- | --- |
| image_inspect | 77 / 119 | 78 / 143 | 84 / 193 | 96 / 290 |
| create | 1092 / 1526 | 1829 / 2459 | 3069 / 4732 | 4292 / 6813 |
| attach | 1 / 4 | 2 / 5 | 3 / 34 | 6 / 122 |
| start | 921 / 3308 | 1416 / 4236 | 2632 / 7098 | 6531 / 15006 |
| wait | 902 / 1197 | 1676 / 2039 | 2596 / 4148 | 4945 / 9531 |
| remove | 213 / 261 | 366 / 512 | 579 / 2262 | 660 / 6048 |
| sandbox_run | 3393 / 5669 | 5607 / 7671 | 10200 / 13330 | 18516 / 26223 |
| mark_running | 10 / 347 | 21 / 349 | 60 / 457 | 125 / 447 |
| complete | 12 / 237 | 22 / 411 | 50 / 357 | 91 / 335 |
| claim_sweep | 1 / 3 | 2 / 21 | 3 / 49 | 11 / 293 |
| log_upload | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |

`stop`, `drain`, `stdin`, `inspect` were 0–4 ms throughout (`stop` only runs on
timeout/kill paths). `log_upload` is 0 because S3 is not configured on these
nodes (the worker runs without a `LogSink`); log upload latency was not
measured.

### Interpretation

The bottleneck is container lifecycle work under gVisor systrap on 2 saturated
vCPUs per node, not queueing or Postgres: `mark_running`, `complete`,
`claim_sweep`, `attach` and the HTTP side stay in the single-digit to low-tens
of milliseconds, while `sandbox_run` dominates and accounts for essentially all
of the per-job wall time. At concurrency 1 a trivial `sh -c true` job already
costs 3.4 s: ~1.1 s container create, ~0.9 s start, ~0.9 s process wait, ~0.2 s
remove, ~0.08 s image inspect. Increasing concurrency only adds CPU contention:
per-job `sandbox_run` grows from 3.4 s (c=1) to 18.5 s (c=8) while aggregate
throughput rises 0.44 → 0.61 → 0.68 → 0.65 jobs/s, so the knee is 4 per node
(8 slots cluster-wide) where throughput saturates at ~0.68 jobs/s (≈0.34
jobs/s/node), matching the 0.63 jobs/s seen in the k6 saturation run. Past the
knee, extra slots only stretch create/start/wait (create p50 3.1 → 4.3 s, start
2.6 → 6.5 s, wait 2.6 → 4.9 s) and raise p99 remove to 6 s; queue wait falls
(c=1 p50 19 s → c=8 p50 0.8 s) simply because more slots pull work out of the
queue immediately, not because capacity grew. Recommendation: keep
`WORKER_CONCURRENCY=4` per node (the restored value); going higher buys no
throughput on this hardware and doubles in-flight memory/CPU per job.

Not measured: S3 log-upload latency (S3 disabled on the nodes), KVM-backed
gVisor (hardware has no `/dev/kvm`), and per-node shares in the stage tables
(the `job stages` log lines carry `worker_id` for that split).
