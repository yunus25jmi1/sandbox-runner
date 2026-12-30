# sandbox-runner — Architecture

This document explains the design decisions behind sandbox-runner and cites the
measurements that back them. Behavior is specified in [`docs/spec.md`](spec.md);
raw evidence lives in [`docs/verification.md`](verification.md). Every number in this
file comes from that verification log.

**Deployment target.** The cluster is two self-hosted nodes: node-1 runs PostgreSQL 17,
the API, and a worker; node-2 runs a second worker pointed at node-1's PostgreSQL over the
LAN. The OCI Terraform in `infra/oci` is an optional/legacy deployment path and is not on
the critical path; clean-host steps are in
[`docs/self-hosted-runbook.md`](self-hosted-runbook.md).

## 1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`

Postgres is both the source of truth and the queue. A worker claims jobs with a single
atomic CTE: `SELECT ... FROM jobs WHERE status = 'queued' AND attempts < max_attempts
AND next_run_at <= now() ORDER BY next_run_at, created_at, id ... FOR UPDATE SKIP
LOCKED`, then sets `status = 'leased'`, `attempts = attempts + 1`, `worker_id`, and
`lease_expires_at = now() + lease_ttl` in the same statement. The ordering is served by
the partial index `jobs_claim_idx (next_run_at, created_at, id) WHERE status = 'queued'`;
`SKIP LOCKED` lets
concurrent workers walk past rows another claim already holds, so no row is handed to
two workers and no worker blocks on a peer's claim.

Why this queue and not a broker:

- **One datastore.** Enqueue (`POST /v1/jobs`), idempotency conflict handling, claim,
  heartbeat, `MarkRunning`, completion, and reclaim are all guarded SQL statements
  against `jobs`. There is no dual-write between a broker and Postgres, so a crash
  cannot leave a job queued in one system and absent or duplicated in the other. The
  database is the arbiter: every state transition is a guarded `UPDATE`/CTE, and the
  schema's check constraints reject inconsistent lifecycle rows.
- **Zero extra operations cost on OCI Always Free.** PostgreSQL 17 runs on ARM-1 inside
  the Always Free allowance. Redis or Kafka would add a managed service or another VM
  to run, patch, monitor, and pay for beyond the free tier.
- **What a broker would have bought:** higher in-memory claim throughput, native
  consumer groups, retention/replay, and delayed delivery. None of those is the binding
  constraint at this scale, which the M4-T0 measurement shows directly.

**Measured claim throughput — M4-T0 (`BenchmarkClaimJobs`, recorded in
`docs/verification.md`).** Conditions: a fresh 10,000-job queue per operation seeded
with `testutil.SeedJobs` into a fresh tenant; batch size 100
(`ClaimJobs(ctx, workerID, 100, 60s)` with a 60s lease TTL longer than the drain); one
worker claims 100 batches sequentially, and 8 goroutines with distinct worker IDs claim
concurrently until the queue is empty; the drain asserts the claimed set equals the
seeded set. Host and Postgres context: Darwin 24.6.0 (macOS) amd64, 13th Gen Intel
Core i5-13450HX, Go 1.27.5, Docker CLI context `colima` (x86_64 VM), Postgres image
`postgres:17-alpine`. The benchmark ran against the already-running compose Postgres 17
instance at the standard `TEST_DATABASE_URL` DSN because port 5432 was already held by
that container in the same Colima context.

| Case | jobs/s (3 runs) | Approx. per-batch claim latency (3 runs) |
| --- | --- | --- |
| `workers=1` | 4870, 5722, 5605 (mean ~5399) | 20.53, 17.48, 17.84 ms/batch |
| `workers=8` | 16932, 16464, 19458 (mean ~17618, ~3.1x single worker) | 5.70, 5.87, 4.99 ms/batch aggregate; 45.58, 46.92, 39.95 ms/worker-batch wall-clock |

Even the single-worker case sustains roughly 5,400 claims/second and 8 workers reach
~17,600 claims/second on a local laptop-class Postgres. That is orders of magnitude
above the request rates the k6 script drives (8 rps default, 5 rps in the local smoke)
and above the ~0.68 jobs/s the two-node cluster actually completes (§4), so a broker's
higher claim ceiling would not move the system's limiting factor.

## 2. At-least-once execution and idempotency

**Execution is at-least-once, never exactly-once.** A worker can lose its lease while
its container is still running — a SIGKILL, a network partition, or a rejected
heartbeat — and the reclaim loop returns the job to `queued` when
`attempts < max_attempts` (default 2, range 1–5), with `next_run_at` set to a jittered
exponential backoff (`min(60, 2^attempts)` seconds, ±10%) so a failing job cannot
hot-loop. The next claim past `next_run_at` increments `attempts`
and runs the job again. Guards on `MarkRunning` and `CompleteJob` (`id`, `worker_id`,
`attempts`, active status) prevent a stale worker from double-completing a row, but
nothing prevents the container from executing twice.

**Duplicate suppression is the client's `Idempotency-Key`.** `POST /v1/jobs` requires
the header (1–128 printable ASCII). The API applies defaults, validates, and hashes
the canonical normalized spec (including sorted `env` keys) into `payload_hash`; the
raw body is never stored. The `jobs_idempotency_unique` index on
`(tenant_id, idempotency_key)` plus `INSERT ... ON CONFLICT DO NOTHING` makes
idempotency per-tenant and resolves concurrent inserts to exactly one row:

- New key: insert and return `201`, job queued.
- Same key, same `payload_hash`: return `200` with the existing job (any status).
- Same key, different `payload_hash`: return `409 idempotency_conflict` rather than
  silently replaying the wrong body.

Idempotency applies to **submission**, not execution. Because a job can run twice, user
code must tolerate re-execution: side effects on external systems (database writes,
messages, file uploads, third-party API calls) must be idempotent or deduplicated by an
application-supplied key, and a job must be safe to re-run from the start. The row's
final `exit_code` and logs describe the last attempt, and `attempts` shows how many
times it was claimed.

## 3. Isolation

The container configuration is built in `internal/sandbox/spec.go` and matches
`docs/spec.md` §9. The runtime name is an explicit constructor argument to
`NewRunner`; there is no default and no fallback to `runc`.

| Control | Exact value | What it blocks |
| --- | --- | --- |
| Runtime | gVisor `runsc` | Job syscalls are served by a userspace kernel instead of the host kernel, so a kernel-surface escape in one container cannot reach the node or another tenant. `RequireRuntime` checks Docker Info before the first claim; a worker with no registered `runsc` exits 1 (`runtime "runsc" is not registered`) instead of running under `runc`. |
| Network | `NetworkMode: "none"` | No network interfaces; no exfiltration or lateral access to the VPC. |
| Root filesystem | `ReadonlyRootfs: true` | No persistent writes to the container image; only `/tmp` is writable. |
| Capabilities | `CapDrop: ["ALL"]` | No Linux capabilities remain in the container. |
| Privilege escalation | `no-new-privileges:true` | Blocks setuid/setgid and capability gains through exec. |
| User | `65534:65534` | Runs non-root; no root inside the container. |
| Memory | `Memory = memory_mb`, `MemorySwap = memory_mb` | Bounds memory and disables swap so the limit cannot be bypassed; a breakout hits OOM kill. |
| CPU | `NanoCPUs = cpu_millis * 1_000_000` | Caps CPU time share. |
| PIDs | `PidsLimit = pids_limit` | Blocks fork bombs. |
| Writable scratch | tmpfs `/tmp`, `rw,noexec,nosuid,size=64m` | The only writable path; `noexec` blocks running dropped binaries, `nosuid` blocks setuid files. |
| Init | `Init: true` | Reaps zombies and forwards signals. |
| Mounts / devices | none; not privileged; no bind mounts | No host filesystem or device access. |
| Auto-remove | `AutoRemove: false` | The worker inspects `OOMKilled` and removes the container explicitly. |
| Log driver | `none` | Output is captured over the attach stream and capped at 4 MiB, not stored by the daemon. |
| Timeout | `context.WithTimeout(timeout_seconds)`, then SIGKILL | Hard wall-clock bound on every run. |
| Image | digest-pinned; runner never pulls | Missing image is `failed(sandbox_error)`; no tag drift or in-job image download. |

Labels `app=sandbox-runner`, `sandbox.job_id=<id>`, and `sandbox.attempt=<n>` let the
sweeps identify containers by job and attempt.

**Residual risk.** The isolation boundary is the gVisor userspace kernel, not the
Linux syscall ABI. What remains shared is the Docker daemon and the cgroup boundary:
the worker talks to the VM's Docker Engine API, so a compromise of the daemon or worker
process reaches the containers on that VM, and the host kernel still performs cgroup
accounting, scheduling, and process teardown. Firecracker and Kata were rejected because
both require KVM, which the OCI VM shapes do not expose. M3-T5b validated the
fail-closed startup locally (the macOS/Colima daemon has no `runsc`, and the tagged
integration worker names `runc` explicitly); the `runsc` job path — cross-node failover,
container inspect evidence, OOM under `runsc`, the k6 benchmark, and the concurrency
sweep — is recorded on the self-hosted two-node run in `docs/verification.md` under
`runsc` systrap (the hosts have no `/dev/kvm`). KVM-backed `runsc` has not been measured,
and the optional OCI ARM cloud run has not happened.

## 4. Measured numbers

**Self-hosted two-node k6 benchmark (`docs/verification.md`, section "M3-T6/M3-T7 —
self-hosted 2-node cluster").** Two local x86_64 hosts (2 cores per node, no `/dev/kvm`,
gVisor `runsc` in systrap mode), `WORKER_CONCURRENCY=4` on both nodes (8 slots total),
1,000 iterations at 8 rps against node-1's API. The run completed **154 / 1000
iterations** (`count==1000` threshold failed, 847 dropped) at **0.63 jobs/s** with
`http_req_failed` 0/131,938 = 0.00%; the DB window shows 144 `succeeded`, 7
`failed/timed_out`, 4 `failed/sandbox_error`, claimed 97 by `node2-worker` and 58 by
`node1-worker`.

| Metric | Observed |
| --- | --- |
| Run shape | 154 / 1000 iterations (0.630652/s), 847 dropped, exit 99; checks 99.92% (132,045 / 132,149) |
| POST `/v1/jobs` (`post_jobs_duration`) | p(50) = 239.36 ms, p(99) = 648.25 ms |
| GET `/v1/jobs/{id}` (`get_job_duration`) | p(50) = 8.3 ms, p(99) = 66.81 ms |
| `queue_to_marked_running` | p(50) = 45.69 s, p(99) = 1m45s (max 1m46s) |

**`WORKER_CONCURRENCY` sweep (`docs/verification.md`, section "Worker concurrency sweep —
WORKER_CONCURRENCY 1/2/4/8 with per-stage timings").** 20-job bursts per round, two
rounds per concurrency on the same two 2-core nodes:

| WORKER_CONCURRENCY (node / cluster slots) | pooled jobs/s | queue→running p50 (ms) | sandbox_run p50 (ms) |
| --- | --- | --- | --- |
| 1 / 2 | 0.444 | 18965 | 3393 |
| 2 / 4 | 0.607 | 14080 | 5607 |
| 4 / 8 | 0.680 | 9083 | 10200 |
| 8 / 16 | 0.653 | 786 | 18516 |

Throughput saturates at the knee of 4 per node (8 slots cluster-wide) at **~0.68 jobs/s
pooled**, matching the 0.63 jobs/s saturated k6 run. The worker is CPU-bound in
container lifecycle work: at concurrency 1 a trivial `sh -c true` job costs 3.4 s
(`image_inspect` 77 ms, `create` 1092 ms, `start` 921 ms, `wait` 902 ms, `remove`
213 ms p50), and past the knee extra slots only stretch `create`/`start`/`wait`
(create p50 3.1 → 4.3 s, start 2.6 → 6.5 s, wait 2.6 → 4.9 s at c=8). Recommendation:
keep `WORKER_CONCURRENCY=4` per node; see §5 item 3 and item 7.

`queue_to_marked_running` is `started_at - created_at`, where `started_at` is the
`MarkRunning` timestamp: it measures queue wait plus claim and `MarkRunning` overhead,
**not** container create/start (which happen after `MarkRunning`).

**Still unmeasured.** The optional OCI cloud path has not been applied (no OCI
credentials and no apply approval), so there are **no OCI throughput numbers, no
10 Mbps load-balancer results, and no cross-VM ARM failover numbers**; none are claimed
here. S3 log-upload latency was not measured (S3 disabled on the self-hosted nodes) and
neither was KVM-backed `runsc`. The earlier local 10-iteration M3-T6 smoke
(`ITERATIONS=10`, `RATE=5`, `WORKER_CONCURRENCY=4` on macOS/Colima: POST p50 18.77 ms /
p99 159.34 ms, GET p50 11.73 ms / p99 149.88 ms, `queue_to_marked_running` p50 1.24 s /
p99 1.99 s) remains functional evidence that the bench artifact works, not a capacity
number; the M4-T0 claim numbers in §1 are also local (macOS/Colima host against Postgres
17).

## 5. 10x bottlenecks, ranked

Each entry names the first metric that would expose it and the cheapest fix.

1. **Single Postgres writer.** node-1 runs the only PostgreSQL 17 primary (and a worker),
   so every submit, claim, heartbeat, `MarkRunning`, completion, and reclaim is a write
   to one database; there is no replica. First metric:
   `sandbox_http_request_duration_seconds{route="/v1/jobs"}` p99 rising alongside
   `sandbox_jobs_submitted_total`, plus Postgres commit rate (WAL/CPU) on ARM-1.
   Cheapest fix: lower write amplification first (raise `HEARTBEAT_INTERVAL` within
   its `< LEASE_TTL` constraint, keep completion a single guarded UPDATE) and stop
   co-locating a worker on ARM-1 so it does not compete for CPU; only then scale the
   ARM shape within the Always Free Ampere A1 allowance.
2. **Claim-query contention and connection count.** `SKIP LOCKED` avoids blocking, but
   rows and index entries still serialize under concurrent claims, and each worker
   holds a pooled connection per in-flight claim. M4-T0 already shows the curve: 8
   workers reach ~17,618 jobs/s versus ~5,399 for one (~3.1x, not 8x). First metric:
   claim latency (`ms/batch`) and `sandbox_jobs_claimed_total` against queue depth,
   `queue_to_marked_running` p99 rising, and `pg_stat_activity` active/connection
   counts. Cheapest fix: keep the batch size at 100 and the existing partial index
   `jobs_claim_idx`; reduce poll churn before adding workers or raising pool size.
3. **Docker create/start latency, including gVisor startup.** Every attempt pays image
   inspect (no pull), `ContainerCreate`, attach, start, wait, inspect, and remove;
   `runsc` adds startup cost over `runc`, and a missing image fails the attempt. First
   metric: `sandbox_job_duration_seconds` p99 for short jobs minus process runtime,
   `sandbox_job_stage_duration_seconds{stage}` p99 for `create`/`start`/`wait`, and the
   gap between `queue_to_marked_running` and `sandbox_job_duration_seconds`; Docker
   call timings. The sweep in §4 shows this is the actual ceiling on the 2-core non-KVM
   hosts: throughput saturates at `WORKER_CONCURRENCY=4` (~0.68 jobs/s pooled) and extra
   concurrency only lengthens `create`/`start`/`wait`. Cheapest fix: ensure images are
   pre-pulled on each worker VM by the deploy scripts (already done), keep concurrency
   at the measured knee, and add cores rather than slots to raise throughput.
4. **Log upload bandwidth.** The worker uploads up to 4 MiB per job to S3-compatible
   storage before `CompleteJob`, while the heartbeat must keep the lease alive. First
   metric: `sandbox_job_duration_seconds` p99 on chatty jobs, `PutLog` latency, and
   "log upload failed" warnings; `sandbox_job_failures_total` if uploads outlast the
   lease. Cheapest fix: shrink the capture cap for verbose jobs and keep log bytes on
   the Object Storage service-gateway path (the API returns a 302 presigned URL, so
   logs never cross the LB).
5. **The 10 Mbps load balancer.** The Flexible LB in front of the API is capped at
   10 Mbps and carries all request/response bodies (128 KiB body cap) and polling
   traffic; log downloads bypass it via the presigned redirect. First metric: LB
   throughput near 10 Mbps and `sandbox_http_requests_total` times average response
   size; k6 request duration creeping up as poll concurrency rises. Cheapest fix: poll
   less often per job (the k6 script polls `GET /v1/jobs/{id}` until terminal) and keep
   response payloads small — both are free, while extra LB bandwidth is paid beyond
   Always Free.
6. **No HA / failover.** There is one API VM and one PostgreSQL primary; no replica or
   automated failover, and `scripts/failover.sh` is an operator-run worker-kill proof,
   not a control-plane HA mechanism. First metric: `GET /healthz` returning `503`
   (`SELECT 1` failing), `sandbox_http_requests_total` with 5xx status, and a stalled
   queue with stale `lease_expires_at` and flat `sandbox_leases_reclaimed_total`.
   Cheapest fix: schedule periodic `pg_dump` backups to Object Storage and document
   the manual recovery path; a standby is out of scope for Always Free v1.
7. **Per-node CPU for container lifecycle.** The default `WORKER_CONCURRENCY=1` gives
   one slot per worker; the recorded sweep (§4) puts the knee at 4 per node (8 slots
   cluster-wide), where pooled throughput saturates at ~0.68 jobs/s on two 2-core hosts
   (0.444 → 0.607 → 0.680 → 0.653 jobs/s for 1/2/4/8 per node) because `create`,
   `start`, and `wait` under gVisor systrap dominate and scale with CPU contention.
   First metric: queued job count / `queue_to_marked_running` p99 growing while
   `sandbox_jobs_claimed_total` stays flat, and `sandbox_job_stage_duration_seconds`
   `create`/`start`/`wait` p99 rising with concurrency. Cheapest fix: set
   `WORKER_CONCURRENCY=4` per node on 2-core hosts and stop there; raising it further
   buys no throughput, and reaching 8 jobs/s needs more worker CPU (cores/ARM workers,
   which remain unmeasured).

## 6. Reaping and heartbeats

A container is identified by the labels `app=sandbox-runner`, `sandbox.job_id`, and
`sandbox.attempt`. The worker runs three `Sweep` modes, each with a different keep
predicate over the local Docker daemon:

1. **Claim-path sweep** (`Worker.execute`, before `MarkRunning`): keep a container
   when `ref.JobID != job.ID || ref.Attempt == job.Attempts`. It removes stale
   attempts of the just-claimed job and leaves every other job's containers untouched,
   since those belong to other concurrently running claims. A sweep failure is logged
   and does not strand the claim; `Runner.Run` still removes its own container and the
   next sweep retries.
2. **Reclaim-path sweep** (`reclaimLoop`, after `ReclaimExpired`): for each result
   whose `outcome == "exhausted"`, remove every container of that job with keep
   predicate `ref.JobID != result.JobID`. Requeued jobs are left to the next claimant's
   claim-path sweep; other jobs' containers are never touched.
3. **Startup and periodic sweep** (`sweepOnce` at startup, then every `SweepInterval`):
   look up the job for each container's `sandbox.job_id` and keep it only when the job
   exists, its status is `leased` or `running`, and `ref.Attempt == job.Attempts`.
   It removes containers whose job row is gone, is terminal, is `queued` (no live
   attempt), or has advanced past that attempt.

**Why `Run` removes its container before returning.** `Runner.Run` installs a deferred
forced `ContainerRemove` immediately after `ContainerCreate` succeeds, so the container
is gone on every return path — success, non-zero exit, timeout, start/attach failure,
or run-context cancellation — and the removal itself uses a detached 10s cleanup
context so it still runs after the run deadline. Auto-remove is disabled specifically so
the worker can inspect `OOMKilled` before deleting. Removing before returning means a
recorded attempt never leaves a container behind to keep executing or consume
resources.

**Heartbeats.** After `MarkRunning`, `startHeartbeat` renews the lease every
`HeartbeatInterval` (default 15s against a 60s `LeaseTTL`), guarded on `id`,
`worker_id`, `attempts`, and active status. The heartbeat stays alive through the
log upload (`PutLog` is bounded by `LogUploadTimeout`) and through `CompleteJob`, and
`stopHeartbeat` runs only after the guarded completion write returns — so a slow object
store or slow completion cannot let the lease expire mid-write. Conversely, if a
renewal fails, the worker closes the `lost` channel, cancels the run context, and
discards the result (`CompleteJob` would be a no-op anyway); a completion guarded to
zero rows likewise means the lease was lost and the result is dropped.

**Cross-VM reaping is local-only.** `Sweep` lists and removes containers only on the
Docker daemon of the VM the worker runs on. A peer VM cannot remove containers on
another daemon: if a worker VM is killed, its container stays orphaned until that VM
restarts and its startup sweep sees the job is terminal, queued, or at a newer
attempt. `scripts/failover.sh` encodes exactly this: ARM-2's attempt-1 container is
reaped by ARM-2's own startup sweep after it is unmasked and started, not by ARM-1.

**Host deadline reaper.** Every sandbox container also carries `sandbox.deadline`, a
Unix epoch set at creation to creation time + the job timeout + a 30 s grace. Each
worker VM runs `sandbox-reaper.timer` every 30 s, which invokes the one-shot
`/opt/sandbox/bin/worker reap` subcommand in its own process, independent of the
worker. The subcommand lists `app=sandbox-runner` containers on the local Docker
daemon, force-removes any with a parseable `sandbox.deadline` at or before now, ignores
containers with a missing or invalid label, and treats Docker NotFound on remove as
success. It never contacts a remote Docker API, so a SIGKILLed worker can leave a
container running for at most its deadline plus the timer interval.

Restating the contract: execution is **at-least-once**. A crash or lease loss can run a
job twice; the guards above keep the database consistent, and duplicate-work
suppression belongs to the client's `Idempotency-Key` at submission time.
