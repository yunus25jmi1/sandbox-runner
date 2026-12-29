# M2 Production-Paranoia Review

Date: 2026-12-17. Scope: M2 codebase at M2-T6 (`docs/plan.md` checklist).
Status values: `pass`, `fixed in <commit>`, or `accepted risk`. No open `fail` rows.

| # | Checklist item | Status | Evidence / notes |
|---:|---|---|---|
| 1 | Every completion is guarded by id + worker + attempt + status | pass | `store.CompleteJob` updates only `where id = $1::uuid and worker_id = $2 and attempts = $3 and status in ('leased','running')`; validated by `TestCompleteJob` stale worker/attempt and terminal replay cases plus `TestWorkerLeaseLostCompletionNoOp`. |
| 2 | A stale worker can never overwrite a re-claimed job | pass | Guarded completion above; `TestCompleteJob` rejects stale worker/attempt, `TestWorkerLeaseLostCompletionNoOp` proves a late completion after reclaim changes nothing, and `TestWorkerSIGKILLLeaseFailover` covers the live failover path. |
| 3 | Reclaim cannot double-requeue a row | pass | `store.ReclaimExpired` is one `UPDATE` with `where status in ('leased','running') and lease_expires_at < now()` that clears the lease/owner in the same statement; `TestReclaimExpired` calls it again and gets zero rows. |
| 4 | `attempts` is incremented exactly once per claim | pass | `ClaimJobs` updates `attempts = j.attempts + 1` inside the same `FOR UPDATE SKIP LOCKED` statement; `TestClaimConcurrent` (16 workers × 5 batches) asserts every seeded job is claimed exactly once, and `TestReclaimExpired` asserts the next claim is attempt 2. |
| 5 | Every Docker call takes a context with a deadline | fixed in 973a412 | Found: `ImageInspect` used the caller context (worker passes `WithoutCancel`), and `Sweep` forwarded unbounded caller contexts to `ContainerList`/`ContainerRemove`. Fixed in `internal/sandbox/runner.go` and `internal/sandbox/container.go`: per-call `dockerCallContext` (10s) bounds inspect/list/remove; `Run` always derives a deadlined `runCtx` (`spec.Timeout`, max API timeout fallback) for create/attach/start/wait; cleanup paths already use `cleanupContext`. Regression tests `TestRunImageInspectHasDeadline` and `TestSweepDockerCallsHaveDeadline` fail pre-fix and pass post-fix. |
| 6 | Worker SIGTERM waits for in-flight runs and stops claiming | pass | `Worker.Run` exits the claim loop on `ctx.Done()`, then drains every inflight job before returning; `TestWorkerShutdownWaitsForInflightRun` verifies `Run` does not return until the blocked run is released and records its result. SIGTERM end-to-end is checked in `TestOOMKilled`, `TestForkBombIsolated`, `TestConcurrentJobUnaffected`, and `TestWorkerSIGKILLLeaseFailover`. |
| 7 | Containers are removed on success, failure, timeout, and heartbeat loss | pass | `Runner.Run` removes in a deferred `cleanupContext` path after `ContainerCreate` succeeds, covering normal exit, failure, timeout, attach/start errors, and cancellation; heartbeat loss cancels `runCtx` (`TestWorkerHeartbeatLossCancelsRun`). Integration OOM/fork-bomb/healthy/failover tests each assert zero `app=sandbox-runner` containers remain. |
| 8 | No goroutine leak after loop exit | pass | `Worker.Run` waits for reclaim/sweep helpers and drains job goroutines; `Runner.Run` joins demux/stdin goroutines and bounds both drains; `TestWorkerNoGoroutineLeak` asserts goroutine count returns to baseline after cancellation. |
| 9 | Isolation flags verified by test, not by comment | pass | `TestConfigIsolation` table-asserts every `docs/spec.md` §9 control: network none, read-only rootfs, cap-drop ALL, no-new-privileges, non-root uid, memory/swap, NanoCPUs, PIDs, tmpfs `/tmp`, init, log driver none, no mounts/binds/devices/ports/privileged, plus all three sweep labels. |
| 10 | No secrets, API keys, env values, or full payloads in logs | pass | Audited every `slog` call site in `cmd/` and `internal/`: request log emits only method, route pattern, status, duration, request_id; errors log wrapped store/Docker/S3 errors and IDs, never Authorization headers, API keys, env map/values, stdin, argv, payload bodies, DSN, or S3 secrets. Pgx `PgError.Error()` omits server `Detail`/`Where`, and `api.JobResponse` has no secret fields. |
| 11 | Log capture capped at 4 MiB and marked truncated | pass | `internal/sandbox/logs.go` caps capture at `MaxLogBytes = 4<<20` and inserts `\n[truncated]\n` only when bytes are dropped; `TestLogCap`, `TestLogCapture`, and `TestLogCaptureSplitWrites` assert cap, marker, total byte count, and boundary writes. |
| 12 | Image digest regex and allowlist enforced server-side | pass | `validateImage` requires `@sha256:[0-9a-f]{64}` and repository allowlist on whole path segments; enforced in `POST /v1/jobs` before SQL. Covered by `TestSubmitValidation` and `TestImageAllowlist` (tag, bad digest, evil/sibling prefix, traversal segments, empty allowlist). |
| 13 | Claim query uses `jobs_claim_idx`; no seq scan on `jobs` | pass | `EXPLAIN (ANALYZE, BUFFERS)` with 20,000 queued + 2,000 leased rows: inner plan is `Index Scan using jobs_claim_idx on jobs ... Filter: ((attempts < max_attempts) AND (status = 'queued'::text))`; update lookup uses `jobs_pkey`. No `Seq Scan` on `jobs`. |
| 14 | Reclaim query uses `jobs_lease_expiry_idx` | pass | Same `EXPLAIN (ANALYZE, BUFFERS)` run: `Index Scan using jobs_lease_expiry_idx on jobs ... Index Cond: (lease_expires_at < now()) Filter: (status = ANY ('{leased,running}'::text[]))`. No `Seq Scan` on `jobs`. |
| 15 | Metric labels are bounded (route pattern, not path; no tenant/job) | pass | API metrics use chi `RoutePattern()` (or `unmatched`), normalized method `GET|POST|HEAD|OTHER`, fixed result/reason/outcome sets; worker metrics have only `failure_reason` and `outcome`. `TestMetricsHTTPRequestLabels` checks route patterns, closed method set, and absence of tenant/job labels; `TestMetricsJobsSubmitted` checks result label set. |
| 16 | `/metrics` is not reachable from the public listener | pass | Public `api.Handler()` router has no `/metrics` route and returns 404 (`TestMetricsNotMountedOnPublicRouter`); `cmd/api` serves `MetricsHandler` on a separate `METRICS_ADDR` listener and `cmd/worker` on `WORKER_METRICS_ADDR`. |
| 17 | Malformed path UUID returns `404 not_found` on every route and never 500 | pass | Both `{id}` routes (`GET /v1/jobs/{id}`, `GET /v1/jobs/{id}/logs`) call `jobIDParam`, which rejects non-canonical UUIDs before the store; `TestGetJobAndLogs` malformed job id covers `/v1/jobs/not-a-uuid`, `/v1/jobs/not-a-uuid/logs`, and uppercase UUID, all 404 `not_found`. `TestErrorEnvelopeHasEmptyDetailsArray` also covers malformed UUID. |
| 18 | 4 MiB log budget includes the truncation marker (head + marker + tail) | pass | `logHeadBytes = MaxLogBytes/2`, `logTailBytes = MaxLogBytes - logHeadBytes - len(marker)`, so truncated output is exactly 4 MiB; `TestLogCap` asserts `len(head)+len(marker)+len(tail) == MaxLogBytes`. |
| 19 | Reaping is split by outcome: claim-path sweep, reclaim-exhausted sweep, startup/periodic sweep | pass | Three distinct call sites: `Worker.execute` claim-path sweep (only stale attempts of this job), `Worker.reclaimLoop` sweeps only exhausted jobs, and `sweepOnce`/`sweepLoop` startup+periodic sweep of terminal/orphan/old-attempt containers. Verified by `TestWorkerClaimPathSweep`, `TestWorkerReclaimSweepsExhaustedOnly`, and `TestWorkerStartupSweep`. |
| 20 | The heartbeat outlives the log upload and is stopped after `CompleteJob` | pass | `Worker.execute` starts heartbeat before `Run`, uploads logs with a bounded upload context while heartbeat continues, writes `CompleteJob`, then calls `stopHeartbeat`; `TestWorkerHeartbeatStaysAliveDuringUpload` proves lease renewals continue during a blocked upload. |
| 21 | Images are pre-pulled and inspected; `Run` never pulls | pass | `Runner.Run` calls only `ImageInspect` (missing image returns `sandbox_error`) and never calls `ImagePull`; integration tests pull in setup via `pullImage`. |
| 22 | Every test image uses a multi-arch manifest-list digest | pass | Integration tests resolve `alpine:3.20` via `docker buildx imagetools inspect --format '{{.Manifest.Digest}}'` (`alpineDigest`), validate `^sha256:[0-9a-f]{64}$`, and only execute `alpine@<manifest-list digest>`. Synthetic digest-shaped strings in unit tests (`api_test.go`, `sandbox/runner_test.go`, `store/jobs_test.go`, `objstore/s3_test.go`) are validation/config fixtures only and never touch Docker. |
| 23 | `deploy.sh` never prints secrets or PAR URLs | accepted risk | `deploy.sh` does not exist in M2; it is scheduled for M3-T4 (`docs/project-context.md`), where PAR URLs go to mode-600 `dist/pars.env` and only the path is printed. No deploy script or secret-printing artifact ships in M2; this item must be re-verified in M3-T4 when the script is created. |

## Review findings fixed

- **Docker call deadlines (row 5).** `Runner.Run` inspected images with the caller
  context before creating any timeout, and `Runner.Sweep` forwarded the caller context
  directly to `ContainerList`/`ContainerRemove`. The worker passes `WithoutCancel` for
  claim-path sweeps and long-lived signal contexts for startup/periodic/reclaim sweeps,
  so a wedged Docker daemon could block `Run` or `Sweep` indefinitely. Fixed at the
  sandbox boundary and covered by `internal/sandbox/docker_context_test.go`; root cause
  recorded in `docs/verification.md` under M2-T6 §0.4.

## Gate result

- Unit and tagged integration suites passed under `-race -count=1` with the exact M2-T6
  Verify environment (`docs/verification.md`).
- `gofmt -l .` empty, `go vet ./...` clean.
- `docker ps -a --filter label=app=sandbox-runner` has zero containers (only the header
  line is printed).
- Checklist: 21 `pass`, 1 `fixed in 973a412`, 1 `accepted risk`
  (deferred `deploy.sh` in M3-T4); 0 open `fail` rows.

## Post-M2-T6 doc-audit checklist additions (2026-12-21)

A post-M2-T6 documentation audit added two items to the `docs/plan.md` M2-T6 review
checklist and §5.4 checklist, with the matching error contract in `docs/spec.md` §8.
These two items were open follow-ups at the time of the addendum and are now closed.
The original M2-T6 rows above and the gate result remain as recorded on 2026-12-17.

| # | Checklist item | Status | Evidence / notes |
|---:|---|---|---|
| 24 | Every error response, including router-level 404/405 and recovered handler panics, uses the stable JSON error envelope | pass | `internal/api/router.go` installs custom `NotFound` (`404 not_found`) and `MethodNotAllowed` (`405 method_not_allowed` with `Allow`) handlers that call `writeError`, and a `recoverer` that logs the panic with request ID and writes the `500 internal` envelope; `method_not_allowed` added to `internal/api/errors.go`. `requestLog` now logs in a deferred call so a panicked request is still logged. Covered by `TestRouterNotFoundEnvelope`, `TestRouterMethodNotAllowedEnvelope`, and `TestRouterRecoveredPanicEnvelope` in `internal/api/router_errors_test.go`, which also check that the response body leaks no panic or stack text. |
| 25 | Every store/DB call (claim, reclaim, mark-running, heartbeat, complete) runs with a bounded context/deadline; a stalled DB cannot block worker shutdown or drain | pass | `internal/worker/worker.go` adds `Config.StoreCallTimeout` (default 10s) and `Worker.storeContext`, used around `ClaimJobs`, `MarkRunning`, `Heartbeat`, and `CompleteJob`; `internal/worker/reclaim.go` wraps `ReclaimExpired`. A heartbeat timeout takes the lease-loss path, and `stopHeartbeat` cancels the in-flight heartbeat call. Covered by `TestWorkerClaimStoreTimeout`, `TestWorkerMarkRunningStoreTimeout`, `TestWorkerHeartbeatStoreTimeoutCancelsRun`, `TestWorkerCompleteJobStoreTimeout`, `TestWorkerReclaimStoreTimeout`, and `TestWorkerStopHeartbeatWhileStoreBlocked` in `internal/worker/store_deadline_test.go`, all using a table lock to stall Postgres with bounded polling and no sleeps. |

Re-verified on 2026-12-27: `gofmt -l .` empty, `go vet ./...` clean, unit suite and
`-tags=integration` suite pass under `-race -count=1`, and zero `app=sandbox-runner`
containers remain. Details in `docs/verification.md` under "Post-M2-T6 follow-ups".
Two test assumptions about a context-timed-out query never committing were corrected
there by asserting lease-expiry recovery and final job state instead of a log line.
