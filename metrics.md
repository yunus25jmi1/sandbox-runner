# Metrics — Engineered Solutions Delivered

This file records the numerical results and the engineering changes delivered in this
repository from the Milestone 1 audit follow-up onward. All figures are measured from the
working tree and verification commands; benchmark and sweep numbers are taken verbatim
from the runs recorded in [`docs/verification.md`](docs/verification.md).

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

## Entry 2 — 2026-12-17: M2-T3 object storage and real log endpoints

### Summary

| Metric | Result |
|---|---:|
| M2-T3 scope items delivered | 10 / 10 files in the task plan |
| New files added | 2 (`internal/objstore/s3.go`, `s3_test.go`) |
| Modified tracked files | 15 |
| Total files changed or added | 17 |
| Lines added (tracked + new files) | 1,147 |
| Lines removed | 28 |
| Net lines added | 1,119 |
| New pin dependency | 1 (`github.com/minio/minio-go/v7@v7.4.1`) |
| New S3/config env vars | 7 (plus `LOG_UPLOAD_TIMEOUT` wired into worker) |
| Compose services added | 2 (`minio`, `createbuckets`) |
| Compose volumes added | 1 (`miniodata`) |
| New test functions | 10 |
| New test PASS entries | 18 |
| Full suite with `-tags=integration` + S3 | 219 PASS, 0 FAIL, 0 SKIP |
| Packages passing | 7 / 7 test packages |
| MinIO object round-trip | 1 / 1 byte-for-byte via plain `http.Get` |
| End-to-end API 302 → MinIO body match | 1 / 1 |
| Worker upload scenarios tested | 4 / 4 (success, failure, timeout, heartbeat alive) |
| Logs endpoint outcomes tested | 5 / 5 (302, 409 no key, 409 no presigner, 404, 500) |
| Targeted `-count=10 -race` runs | 10 / 10 passed (worker + API log tests) |

### Delivered engineering

| Area | Engineering solution | Numerical outcome |
|---|---|---|
| Object store | New `internal/objstore` path-style minio-go client with `PutLog` and `PresignGet`, canonical `logs/{tenant}/{job}.log` key | 1 client package, 2 public methods, wrapped errors |
| Local S3 stand-in | Compose `minio` + one-shot idempotent `createbuckets` using pinned mirror image | 1 bucket created; one-shot exit 0; server healthy |
| Configuration | Shared `S3Config` for API/worker; empty `S3_ENDPOINT` disables storage; bucket/region/TLS/presign defaults | 7 env vars parsed; 5 invalid-config cases rejected in tests |
| API log endpoint | Optional `LogPresigner`; `302 Location` presigned URL when key + presigner exist, else `409 logs_not_ready` | 3 success/error presign subtests + real MinIO redirect test |
| Worker upload | Optional one-method `LogSink`; upload bounded by `LOG_UPLOAD_TIMEOUT` while heartbeat alive, stop heartbeat after `CompleteJob` | 4 upload scenarios; failed/timeout upload still yields `succeeded` with null log key |
| Failure isolation | Upload error logged at Warn, never fails job; heartbeat loss during upload discards result | 1 failure path + 1 timeout path + 1 heartbeat-advance regression test |
| Integration target | `make integration` starts Postgres/MinIO, ensures bucket, runs tagged suite with S3 defaults | 1 command → full integration suite green |

### Verification snapshot

```text
docker compose up -d
  postgres healthy, minio healthy, createbuckets exited 0

go test -race -count=1 ./internal/objstore/ ./internal/api/
  ok sandbox-runner/internal/api

go test -race -count=1 -tags=integration ./internal/objstore/
  ok sandbox-runner/internal/objstore (TestLogKey, TestNewRejectsInvalidConfig,
     TestPutLogPresignRoundTrip, TestLogsEndpointRedirectsToMinIO)

make integration
  all 7 test packages passed; objstore round-trip + 302 test passed

go test -race -count=1 -tags=integration ./...   # with S3_ENDPOINT set
  219 PASS entries, 0 FAIL, 0 SKIP

test -z "$(gofmt -l .)" && go vet ./...
  exit 0
```

### Deviations recorded

- Upstream `minio/minio` and `minio/mc` Docker Hub images were withdrawn in
  September 2026; compose pins `bitnamilegacy/minio:2025.7.23-debian-12-r5`
  (server + `mc`) as the dev stand-in. `S3_ENDPOINT` and the S3 API contract are
  unchanged; M3 production storage remains OCI Object Storage.
- No schema edits (`db/` untouched), no store signature changes, and no job DTO
  changes. `api.New` accepts variadic options; existing callers stay compatible.

## Entry 3 — 2026-12-17: M2-T4 SIGKILL lease failover proof

### Summary

| Metric | Result |
|---|---:|
| Files added | 2 (`tests/integration/helpers_test.go`, `lease_failover_test.go`) |
| Lines added | 650 |
| Test functions added | 1 (`TestWorkerSIGKILLLeaseFailover`) |
| Integration helpers added | 9 (`buildBinaries`, `startWorker`, `waitForJob`, `freePort`, `assertNoSandboxContainers`, `alpineDigest`, `pullImage`, Docker event collector, scratch `TestMain`) |
| Consecutive `-count=1 -race` runs passed | 3 / 3 |
| Pass durations | 32.58s, 31.58s, 31.22s |
| Attempts executed for the single job | 2 (attempt 1 SIGKILLed, attempt 2 succeeded) |
| Containers left after runs | 0 |
| `DATA RACE` reports in Worker 2 stderr | 0 |
| Full tagged package suite | all packages pass |

### Delivered engineering

| Area | Engineering solution | Numerical outcome |
|---|---|---|
| Binary harness | Builds `api` and `worker` with `go build -race` into `t.TempDir()` | 2 race-enabled binaries per test |
| Process harness | `startWorker` launches worker with explicit env + stderr buffer; SIGKILL for Worker 1, SIGTERM drain for Worker 2 | 1 SIGKILL, 1 graceful stop |
| Polling | Store job predicates and Docker container/event conditions polled with hard 30s deadlines; no sleeps | 0 sleeps |
| Image pinning | Resolves `alpine:3.20` multi-arch manifest-list digest via `docker buildx imagetools inspect`; pulls once before test | 1 digest resolved, 1 image pull |
| Lifecycle assertion | Docker event stream proves attempt-1 destroy precedes attempt-2 create; DB proves `running/attempts=2` then `succeeded/exit_code=0/finished_at` | 1 ordering assertion, 1 terminal state |
| Isolation from parallel packages | Integration `TestMain` creates its own scratch database | 1 scratch DB created/dropped |
| Cleanup proof | `assertNoSandboxContainers` after Worker 2 exits | 0 containers |

### Verification snapshot

```text
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run TestWorkerSIGKILLLeaseFailover -v
  run 1: PASS (32.58s)
  run 2: PASS (31.58s)
  run 3: PASS (31.22s)

go test -race -count=1 ./...
  all 7 unit packages pass

go test -race -count=1 -tags=integration ./...
  all packages pass, including tests/integration (33.324s)

go build ./... && test -z "$(gofmt -l .)" && go vet ./...
  exit 0
```

## Entry 4 — 2026-12-17: M2-T5 OOM and fork-bomb isolation proofs

### Summary

| Metric | Result |
|---|---:|
| Files added | 1 (`tests/integration/isolation_test.go`) |
| New test functions | 3 (`TestOOMKilled`, `TestForkBombIsolated`, `TestConcurrentJobUnaffected`) |
| Bomb jobs exercised per verify run | 4 (2 OOM, 2 fork bomb; concurrent test runs 1 OOM + 1 fork bomb alongside healthy) |
| Healthy jobs exercised | 1 (concurrent run alongside OOM and fork bomb) |
| OOM assertions | `failed` + `oom_killed` in both single and concurrent runs |
| Fork-bomb assertions | `failed` + `timed_out` (no alternate needed) |
| Concurrent healthy assertion | `succeeded`, `attempts=1`, `exit_code=0`, `finished_at` set |
| Worker `/metrics` checks | 3 / 3 tests (claimed counter + failure-reason labels) |
| `DATA RACE` reports | 0 |
| Containers left after runs | 0 |
| Verify package duration | 67.892s |

### Delivered engineering

| Area | Engineering solution | Numerical outcome |
|---|---|---|
| OOM injection | 64 MiB cgroup limit with awk heap-growth loop; asserts daemon `oom_killed` mapping | 1 OOM path per OOM test |
| PIDs bomb | 32-PID cgroup limit, self-piping shell function, `exec sleep 60` PID-1 keeper, 5s deadline | 1 pids-bomb path per fork-bomb test |
| Concurrency isolation | Worker concurrency 3; healthy job confirmed running before both bombs submitted | 3 concurrent jobs, healthy unaffected |
| Worker liveness | Allocates a free port with `freePort()`, polls `/metrics` until failure labels and claim count appear, signal-0 liveness check | 3 / 3 live-worker checks |
| Cleanup | Graceful SIGTERM, stderr race scan, zero-container assertion | 0 leaked containers |

### Verification snapshot

```text
go test -race -count=1 -tags=integration ./tests/integration/ \
  -run 'TestOOMKilled|TestForkBomb|TestConcurrentJobUnaffected' -v
  TestOOMKilled                PASS (25.75s)
  TestForkBombIsolated         PASS (20.28s)
  TestConcurrentJobUnaffected  PASS (20.52s)
  ok sandbox-runner/tests/integration 67.892s

go test -race -count=1 -tags=integration ./...
  all packages pass, including tests/integration (89.856s)

go test -race -count=1 ./...
  all 7 unit packages pass

go build ./... && test -z "$(gofmt -l .)" && go vet ./...
  exit 0
```

## Entry 5 — 2026-12-30: Self-hosted 2-node k6 benchmark (1,000 iterations / 8 rps, PR #20)

Source: `docs/verification.md`, section "M3-T6/M3-T7 — self-hosted 2-node cluster".

### Summary

| Metric | Result |
|---|---:|
| Iterations completed | 154 / 1000 (0.630652/s) |
| Iterations threshold | `count==1000` **FAILED** (k6 exit 99) |
| Dropped iterations | 847 (3.468588/s) |
| HTTP requests | 131,938 (540.305264/s) |
| `http_req_failed` | 0 / 131,938 = 0.00% |
| Checks | 132,045 / 132,149 = 99.92% |
| POST `/v1/jobs` (`post_jobs_duration`) | p50 239.36 ms, p99 648.25 ms |
| GET `/v1/jobs/{id}` (`get_job_duration`) | p50 8.3 ms, p99 66.81 ms |
| `queue_to_marked_running` | p50 45.69 s, p99 1m45s |
| Completed throughput | 0.63 jobs/s |
| DB outcome in query window | 155 rows: 144 `succeeded`, 7 `failed/timed_out`, 4 `failed/sandbox_error` |
| Claim split | `node2-worker` 97, `node1-worker` 58 |
| Worker concurrency | `WORKER_CONCURRENCY=4` on both nodes |
| Host shape | 2 cores per node; no `/dev/kvm`, gVisor `runsc` in systrap mode |

### Results

| Metric | Observed |
|---|---:|
| `iterations` | 154 (0.630652/s) |
| `dropped_iterations` | 847 (3.468588/s) |
| `http_reqs` | 131,938 (540.305264/s) |
| `http_req_failed` | 0.00% (0 out of 131,938, PASSED) |
| `checks` | 99.92% (132,045 out of 132,149, FAILED) |
| `post_jobs_duration` | p(50)=239.36ms p(90)=423.65ms p(95)=474.29ms p(99)=648.25ms |
| `get_job_duration` | p(50)=8.3ms p(99)=66.81ms |
| `queue_to_marked_running` | p(50)=45.69s p(90)=1m33s p(95)=1m41s p(99)=1m45s max=1m46s |

The DB query window (12:54:42–13:04:46Z) held 155 rows — 144 `succeeded`, 7
`failed/timed_out`, 4 `failed/sandbox_error`; claim split `node1-worker` 58,
`node2-worker` 97. k6 executed 154 iterations, so the window includes one boundary job
from nearby cluster activity.

### Verification snapshot

```text
iterations.....................: 154    0.630652/s      (threshold count==1000 FAILED)
dropped_iterations.............: 847    3.468588/s
http_reqs......................: 131938 540.305264/s
http_req_failed................: 0.00%  0 out of 131938    (PASSED)
checks.........................: 99.92% 132045 out of 132149 (FAILED)
post_jobs_duration.............: p(50)=239.36ms p(99)=648.25ms
get_job_duration...............: p(50)=8.3ms     p(99)=66.81ms
queue_to_marked_running........: p(50)=45.69s    p(99)=1m45s max=1m46s
```

## Entry 6 — 2026-12-30: WORKER_CONCURRENCY 1/2/4/8 sweep (PR #23)

Source: `docs/verification.md`, section "Worker concurrency sweep — WORKER_CONCURRENCY
1/2/4/8 with per-stage timings".

### Instrumentation added

| Area | Engineering change | Numerical outcome |
|---|---|---|
| Sandbox stages | `sandbox.Result.Stages` (`map[string]time.Duration`) with `image_inspect`, `create`, `attach`, `start`, `wait`, `stop`, `inspect`, `drain`, `stdin`, `remove` laps in `internal/sandbox/runner.go` | 10 runner laps per `Runner.Run` |
| Worker histogram | `sandbox_job_stage_duration_seconds{stage}` for the runner laps plus `claim_sweep`, `mark_running`, `sandbox_run`, `log_upload`, `complete` (documented in `docs/spec.md` §11) | 1 histogram; all 10 runner laps + 5 worker-side stages |
| Attempt log line | `msg="job stages"` with `job_id`, `attempt`, `worker_id`, `status`, `stage_ms` | 1 line per attempt; no tenant, payload, env value, or secret |

### Results

`queue→running` is `started_at − created_at`; `sandbox_run` is the wall time of one
`Runner.Run` per job. Values are milliseconds over 40 jobs unless noted.

| WORKER_CONCURRENCY (node / cluster slots) | jobs/s r1 | r2 | pooled | queue→running p50 | p99 | sandbox_run p50 | p99 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 / 2 | 0.445 | 0.442 | 0.444 | 18965 | 39508 | 3393 | 5669 |
| 2 / 4 | 0.610 | 0.604 | 0.607 | 14080 | 27375 | 5607 | 7671 |
| 4 / 8 | 0.664 | 0.697 | 0.680 | 9083 | 20558 | 10200 | 13330 |
| 8 / 16 | 0.642 | 0.665 | 0.653 | 786 | 21121 | 18516 | 26223 |

### Conclusion

The bottleneck is container lifecycle work under gVisor systrap on 2 saturated vCPUs per
node: `mark_running`, `complete`, `claim_sweep`, `attach` and the HTTP side stay in the
single-digit to low-tens of milliseconds, while `create` + `start` + `wait` dominate
`sandbox_run` (3.4 s at c=1, 18.5 s at c=8). Throughput rises 0.44 → 0.61 → 0.68 → 0.65
jobs/s, so the knee is 4 per node (8 slots cluster-wide) at ~0.68 jobs/s pooled, matching
the 0.63 jobs/s saturated k6 run (Entry 5). Recommendation: keep
`WORKER_CONCURRENCY=4` per node; higher buys no throughput on this hardware.

Not measured in the sweep: S3 log-upload latency (S3 disabled on the nodes), KVM-backed
gVisor (hosts have no `/dev/kvm`), and per-node shares in the stage tables.
