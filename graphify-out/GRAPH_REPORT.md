# Graph Report - sandbox-runner  (2026-12-30)

## Corpus Check
- 153 files · ~130,358 words
- Verdict: corpus is large enough that graph structure adds value.
- Unclassified: 13 file(s) not represented in the graph (top: (none) 5, .example 4, .service 3)

## Summary
- 1084 nodes · 3108 edges · 84 communities (62 shown, 22 thin omitted)
- Extraction: 91% EXTRACTED · 9% INFERRED · 0% AMBIGUOUS · INFERRED: 282 edges (avg confidence: 0.84)
- Token cost: 0 input · 0 output

## Graph Freshness
- Built from commit: `3bcb126b`
- Run `git rev-parse HEAD` and compare to check if the graph is stale.
- Run `graphify update .` after code changes (no API cost).

## Community Hubs (Navigation)
- helpers_test.go
- Server
- worker_test.go
- testing.T
- api_test.go
- minio
- common.sh
- speckit-analyze command
- steps
- config.go
- markdown_sections.py
- newTestDockerClient
- api/jobs.go
- .Run
- ContainerRef
- context.Context
- M2 Production-Paranoia Review
- NewDB
- test
- client.go
- time.Duration
- ClaimedJob
- M2-T3 verification (object storage and real log endpoints)
- M3-T4 release artifacts, systemd units, deploy.sh and failover.sh
- ScratchDatabase
- Lease protocol (claim, heartbeat, completion, reclaim)
- Job state machine (queued -> leased -> running -> succeeded/failed)
- M1 post-gate audit gap fixes (10 root-cause fixes)
- create-new-feature.sh script
- Milestone 3 — OCI Always Free Terraform + multi-node benchmark
- Rate limiting and observability implementation
- Hard rules
- Locked design decisions (#1-#26)
- M2-T5 verification (OOM and fork-bomb isolation proofs)
- Repository conventions (Go stdlib + chi, pgx/v5, SQL only in store)
- graphify knowledge-graph-first exploration rule
- Milestone 1 — API + PostgreSQL lease queue (local)
- Known accepted limitations
- Request pipeline (metrics, RequestID/Recoverer, auth, rate limit, handlers)
- Security decisions
- API contract and error codes
- Idempotent submission scoped by (tenant_id, idempotency_key)
- eval/main.go
- M1-T1 verification (bootstrap, compose, migration runner)
- M1-T2 verification (store pool, tenant auth, submit, get)
- M1-T4 verification (API core: submit, get, logs stub, health)
- M1-T5 verification (rate limit, Prometheus metrics, dev seed)
- sandbox-runner
- speckit-tasks command
- speckit-constitution command
- speckit-checklist command
- speckit-specify command
- Runbook
- failover.sh
- write_files
- write_files
- write_files
- deploy.sh
- setup-local-host.sh
- jobs.js
- seed.sh
- reviews
- deadlineNewWorker
- New
- Store
- metrics_test.go
- Contributor Covenant Code of Conduct
- Verification log
- Contributing
- sandbox-runner — Architecture
- Self-hosted 2-node runbook
- bug_report.md
- sandbox-runner
- eventCollector
- feature_request.md
- PULL_REQUEST_TEMPLATE.md
- clientFromEnv
- api-key-hash.sh
- gen-self-signed-cert.sh

## God Nodes (most connected - your core abstractions)
1. `NewDB()` - 49 edges
2. `Store` - 29 edges
3. `SeedTenant()` - 26 edges
4. `SeedJobs()` - 26 edges
5. `Server` - 25 edges
6. `newFixture()` - 23 edges
7. `newTestWorker()` - 20 edges
8. `Worker` - 19 edges
9. `startWorker()` - 18 edges
10. `newFakeRunner()` - 17 edges

## Surprising Connections (you probably didn't know these)
- `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` --references--> `SeedJobs()`  [INFERRED]
  docs/architecture.md → internal/testutil/db.go
- `3. Isolation` --references--> `NewRunner()`  [INFERRED]
  docs/architecture.md → internal/sandbox/runner.go
- `3. Isolation` --references--> `RequireRuntime()`  [INFERRED]
  docs/architecture.md → internal/sandbox/runtime.go
- `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` --references--> `BenchmarkClaimJobs()`  [INFERRED]
  docs/architecture.md → internal/store/bench_test.go
- `Docker job isolation flags` --semantically_similar_to--> `Sandbox isolation contract (network none, read-only rootfs, cap-drop ALL, ...)`  [INFERRED] [semantically similar]
  AGENTS.md → docs/spec.md

## Import Cycles
- 2-file cycle: `internal/store/bench_test.go -> internal/store/jobs_test.go -> internal/store/bench_test.go`
- 2-file cycle: `internal/store/bench_test.go -> internal/store/lease_test.go -> internal/store/bench_test.go`
- 2-file cycle: `internal/store/bench_test.go -> internal/store/store_test.go -> internal/store/bench_test.go`
- 2-file cycle: `internal/store/bench_test.go -> internal/store/tenants_test.go -> internal/store/bench_test.go`
- 2-file cycle: `internal/store/bench_test.go -> internal/testutil/db.go -> internal/store/bench_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/store/store_test.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/store/tenants_test.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/lease_test.go -> internal/store/store_test.go -> internal/store/lease_test.go`
- 2-file cycle: `internal/store/lease_test.go -> internal/store/tenants_test.go -> internal/store/lease_test.go`
- 2-file cycle: `internal/store/lease_test.go -> internal/testutil/db.go -> internal/store/lease_test.go`
- 2-file cycle: `internal/store/main_test.go -> internal/testutil/db.go -> internal/store/main_test.go`
- 2-file cycle: `internal/store/store_test.go -> internal/store/tenants_test.go -> internal/store/store_test.go`
- 2-file cycle: `internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/tenants_test.go`
- 3-file cycle: `internal/store/bench_test.go -> internal/store/jobs_test.go -> internal/testutil/db.go -> internal/store/bench_test.go`
- 3-file cycle: `internal/store/bench_test.go -> internal/store/lease_test.go -> internal/testutil/db.go -> internal/store/bench_test.go`
- 3-file cycle: `internal/store/bench_test.go -> internal/store/main_test.go -> internal/testutil/db.go -> internal/store/bench_test.go`
- 3-file cycle: `internal/store/bench_test.go -> internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/bench_test.go`
- 3-file cycle: `internal/store/bench_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go -> internal/store/bench_test.go`

## Hyperedges (group relationships)
- **M2 production-paranoia review checklist items** — docs_reviews_m2_production_paranoia_review, docs_reviews_m2_production_paranoia_guarded_completion, docs_reviews_m2_production_paranoia_docker_call_deadline, docs_reviews_m2_production_paranoia_reaping_split, docs_reviews_m2_production_paranoia_heartbeat_outlives_upload, docs_reviews_m2_production_paranoia_log_budget_includes_marker, docs_reviews_m2_production_paranoia_malformed_uuid_404, docs_reviews_m2_production_paranoia_bounded_metric_labels, docs_reviews_m2_production_paranoia_pre_pulled_images [EXTRACTED 1.00]
- **Spec Kit Artifact Templates** — specify_templates_constitution_template_constitution_template, specify_templates_spec_template_spec_template, specify_templates_plan_template_plan_template, specify_templates_tasks_template_tasks_template, specify_templates_checklist_template_checklist_template [EXTRACTED 1.00]
- **Spec Kit Feature Workflow Chain** — claude_skills_speckit_constitution_skill_speckit_constitution, claude_skills_speckit_specify_skill_speckit_specify, claude_skills_speckit_clarify_skill_speckit_clarify, claude_skills_speckit_plan_skill_speckit_plan, claude_skills_speckit_tasks_skill_speckit_tasks, claude_skills_speckit_analyze_skill_speckit_analyze, claude_skills_speckit_implement_skill_speckit_implement, claude_skills_speckit_converge_skill_speckit_converge [EXTRACTED 1.00]
- **Job lifecycle and lease protocol concepts** — docs_spec_job_state_machine, docs_spec_lease_protocol, docs_project_context_job_lifecycle, docs_project_context_lease_protocol, docs_reviews_m2_production_paranoia_guarded_completion, docs_plan_locked_decisions [INFERRED 0.85]
- **Milestone 1-2 verification gates and failure proofs** — docs_verification_m0_lifecycle_proof, docs_verification_m1_t6, docs_verification_m2_t4, docs_verification_m2_t5, docs_verification_m2_t6, docs_plan_m1_api_queue, docs_plan_m2_sandbox_proofs [INFERRED 0.85]
- **Requirements Quality Checklist and Field Citation Controls** — claude_skills_speckit_checklist_skill_unit_tests_for_requirements, claude_skills_speckit_checklist_skill_reviewer_owned_checklist_lifecycle, claude_skills_speckit_implement_skill_checklist_gate, claude_skills_speckit_clarify_skill_requirements_checklist_revalidation, claude_skills_speckit_specify_skill_spec_quality_checklist [INFERRED 0.85]

## Communities (84 total, 22 thin omitted)

### Community 0 - "helpers_test.go"
Cohesion: 0.14
Nodes (3): tenantContextKey, deref(), TestResultPrecedence()

### Community 1 - "Server"
Cohesion: 0.09
Nodes (22): apiMetrics, errorBody, Server, tenantFrom(), errorEnvelope, fieldDetail, writeError(), writeInternal() (+14 more)

### Community 2 - "worker_test.go"
Cohesion: 0.19
Nodes (32): SeedJobs(), assertRemovedContainers(), claimOneOf(), getJob(), newFakeRunner(), newTestWorker(), pollUntil(), reclaimOutcome() (+24 more)

### Community 3 - "testing.T"
Cohesion: 0.18
Nodes (24): lockedBuffer, testBinaries, alpineDigest(), assertNoSandboxContainers(), buildBinaries(), freePort(), mergeEnv(), newDockerClient() (+16 more)

### Community 4 - "api_test.go"
Cohesion: 0.18
Nodes (25): assertJobResponse(), decodeError(), errorEnvelope, fieldDetail, jobBody(), makeArgv(), makeEnv(), newFixture() (+17 more)

### Community 5 - "minio"
Cohesion: 0.06
Nodes (38): command, depends_on, entrypoint, environment, image, restart, minio, MINIO_ROOT_PASSWORD (+30 more)

### Community 6 - "common.sh"
Cohesion: 0.19
Nodes (21): check-prerequisites.sh script, check_dir(), check_file(), find_specify_root(), format_speckit_command(), get_current_branch(), get_feature_paths(), get_invoke_separator() (+13 more)

### Community 7 - "speckit-analyze command"
Cohesion: 0.18
Nodes (12): Constrained-Field Citation Coverage, Extension Hooks (.specify/extensions.yml), Specification Analysis Report, speckit-analyze command, Ambiguity and Coverage Scan Taxonomy, Requirements Checklist Re-Validation, speckit-clarify command, Plan Phase 0: Outline & Research (+4 more)

### Community 8 - "steps"
Cohesion: 0.05
Nodes (37): args, inputs, integration, spec, speckit_review_plan_verdict, speckit_review_spec_verdict, default, prompt (+29 more)

### Community 9 - "config.go"
Cohesion: 0.14
Nodes (24): main(), run(), Config, S3Config, WorkerConfig, DatabaseURL(), getbool(), getduration() (+16 more)

### Community 10 - "markdown_sections.py"
Cohesion: 0.13
Nodes (8): _anchor(), _link_labels(), _main(), replace_section(), SectionCandidate, SectionDiagnostic, SectionReplacementError, validate_section_selector()

### Community 11 - "newTestDockerClient"
Cohesion: 0.09
Nodes (26): main(), run(), main(), reap(), run(), 3. Isolation, New(), parseEndpoint() (+18 more)

### Community 12 - "api/jobs.go"
Cohesion: 0.16
Nodes (20): canonicalSpec, optionalInt, submitRequest, argvBytes(), argvHasNUL(), decodeArgv(), decodeEnv(), decodeIssue() (+12 more)

### Community 13 - ".Run"
Cohesion: 0.16
Nodes (13): drainWait(), TestConfigDeadlineLabel(), TestConfigIsolation(), TestConfigIsPure(), TestDrainWaitReleasesBlockedResultSend(), testSpec(), config(), effectiveTimeout() (+5 more)

### Community 14 - "ContainerRef"
Cohesion: 0.11
Nodes (19): JobResponse, isDockerNotFound(), sweep(), TestDeadlineExpired(), TestDockerListContainersMalformedAttemptLabel(), TestReapExpiredLoop(), TestReapExpiredRemoveErrorStops(), TestRemoveContainerNotFoundClass() (+11 more)

### Community 15 - "context.Context"
Cohesion: 0.28
Nodes (4): cleanupContext(), TestCleanupContextSurvivesCancelledParent(), ReclaimResult, Worker

### Community 16 - "M2 Production-Paranoia Review"
Cohesion: 0.20
Nodes (10): Docker job isolation flags, Milestone 2 — Docker sandbox + failure-injection proofs (local), Isolation contract summary and residual kernel risk, Reaping split by outcome (claim-path, reclaim-exhausted, startup/periodic sweep), M2 Production-Paranoia Review, Sandbox isolation contract (network none, read-only rootfs, cap-drop ALL, ...), EXPLAIN evidence for claim and reclaim queries, M2-T1 verification (sandbox runner: spec, lifecycle, logs, sweep) (+2 more)

### Community 17 - "NewDB"
Cohesion: 0.15
Nodes (31): newMultiTenantFixture(), TestAuthStoreErrorWithNilLogger(), TestLogsEndpointRedirectsToMinIO(), newParams(), TestGetJob(), TestGetJobByID(), TestQueuedStartedAtConstraint(), TestSubmitJob() (+23 more)

### Community 18 - "test"
Cohesion: 0.06
Nodes (30): DATABASE_URL, POSTGRES_DB, POSTGRES_PASSWORD, POSTGRES_USER, TEST_DATABASE_URL, jobs, test, name (+22 more)

### Community 19 - "client.go"
Cohesion: 0.16
Nodes (14): NewClient(), TestChatCompletionsBaseURLWithV1Suffix(), TestChatCompletionsNon2xxMapping(), TestChatCompletionsRequestShape(), TestChatCompletionsTimeout(), TestChatCompletionsValidation(), upstreamError(), ChatRequest (+6 more)

### Community 20 - "time.Duration"
Cohesion: 0.25
Nodes (5): fakePresigner, New(), Config, deadlineHandle, Runner

### Community 21 - "ClaimedJob"
Cohesion: 0.40
Nodes (4): drainQueue(), scanClaimed(), specFor(), ClaimedJob

### Community 22 - "M2-T3 verification (object storage and real log endpoints)"
Cohesion: 0.29
Nodes (7): Log storage key shape and 4 MiB capture budget, Heartbeat outlives log upload and stops after CompleteJob, 4 MiB log budget includes truncation marker (head + marker + tail), Log capture and storage (4 MiB cap, marker inside budget, presigned GET), M2-T3 verification (object storage and real log endpoints), Entry 2 — M2-T3 object storage and log endpoints metrics, Entry 2 — M2-T3 object storage and log endpoints metrics

### Community 23 - "M3-T4 release artifacts, systemd units, deploy.sh and failover.sh"
Cohesion: 0.33
Nodes (6): M3-T4 release artifacts, systemd units, deploy.sh and failover.sh, M3-T6 apply, seed, cross-VM failover, k6 benchmark, deploy.sh secret-privacy accepted risk deferred to M3-T4, M2-T4 verification (SIGKILL lease failover proof), Entry 3 — M2-T4 SIGKILL lease failover proof metrics, Entry 3 — M2-T4 SIGKILL lease failover proof metrics

### Community 24 - "ScratchDatabase"
Cohesion: 0.47
Nodes (5): TestMain(), ScratchDatabase(), TestMain(), resolveDockerHost(), TestMain()

### Community 25 - "Lease protocol (claim, heartbeat, completion, reclaim)"
Cohesion: 0.40
Nodes (4): Lease protocol defaults (lease TTL 60s, heartbeat 15s, reclaim 20s), Guarded completion (id + worker + attempt + status), Lease protocol (claim, heartbeat, completion, reclaim), M1-T3 verification (lease claim, heartbeat, completion, reclaim)

### Community 26 - "Job state machine (queued -> leased -> running -> succeeded/failed)"
Cohesion: 0.40
Nodes (5): Data model (tenants, api_keys, jobs, schema_migrations, claim and lease-expiry indexes), Job lifecycle transitions and guarded state changes, Failure reasons (lease_exhausted, oom_killed, timed_out, nonzero_exit, sandbox_error), Job state machine (queued -> leased -> running -> succeeded/failed), M0 schema lifecycle proof (db/validation/001_lifecycle.sql)

### Community 27 - "M1 post-gate audit gap fixes (10 root-cause fixes)"
Cohesion: 0.40
Nodes (4): Malformed path UUID returns 404 not_found on every route, M1 post-gate audit gap fixes (10 root-cause fixes), Entry 1 — Milestone 1 audit gap fixes metrics, Entry 1 — Milestone 1 audit gap fixes metrics

### Community 28 - "create-new-feature.sh script"
Cohesion: 0.41
Nodes (11): branch_byte_count(), clean_branch_name(), contains_non_ascii(), fit_branch_name(), generate_branch_name(), get_highest_from_specs(), is_feature_number_in_range(), create-new-feature.sh script (+3 more)

### Community 29 - "Milestone 3 — OCI Always Free Terraform + multi-node benchmark"
Cohesion: 0.50
Nodes (4): Milestone 3 — OCI Always Free Terraform + multi-node benchmark, Milestone 4 — Architecture doc + optional Wiro eval client, Local topology (compose PostgreSQL, API and worker on host, MinIO), OCI Always Free topology (10 Mbps LB, API VM, two ARM workers, ~141 GB boot volumes)

### Community 30 - "Rate limiting and observability implementation"
Cohesion: 0.50
Nodes (4): Rate limiting and observability implementation, Bounded metric labels (route pattern, closed method set, no tenant/job), Observability metrics (sandbox_ prefix, bounded labels, no tenant/job), Per-tenant token bucket rate limiting on POST /v1/jobs

### Community 33 - "M2-T5 verification (OOM and fork-bomb isolation proofs)"
Cohesion: 0.67
Nodes (3): M2-T5 verification (OOM and fork-bomb isolation proofs), Entry 4 — M2-T5 OOM and fork-bomb isolation proof metrics, Entry 4 — M2-T5 OOM and fork-bomb isolation proof metrics

### Community 45 - "eval/main.go"
Cohesion: 0.08
Nodes (23): loadTrajectory(), main(), newIdempotencyKey(), run(), submit(), writePreview(), previewBody, trajectory (+15 more)

### Community 51 - "speckit-tasks command"
Cohesion: 0.27
Nodes (9): Convergence Append-Only Contract, Convergence Gap Classification, speckit-converge command, Ignore File Verification, speckit-implement command, speckit-tasks command, Task Checklist Format, User Story Phase Organization (+1 more)

### Community 52 - "speckit-constitution command"
Cohesion: 0.33
Nodes (7): Constitution Scope Guard, Constitution SemVer Amendment Policy, speckit-constitution command, Sync Impact Report, Project Constitution Template Placeholders, Constitution Template, Constitution Version / Ratified / Last Amended Line

### Community 53 - "speckit-checklist command"
Cohesion: 0.47
Nodes (4): Reviewer-Owned Checklist Lifecycle, speckit-checklist command, Checklist Status Gate, Checklist Template

### Community 54 - "speckit-specify command"
Cohesion: 0.50
Nodes (5): Feature Directory Resolution, NEEDS CLARIFICATION Marker Limit, Spec Quality Checklist (requirements.md), speckit-specify command, Spec Template

### Community 55 - "Runbook"
Cohesion: 0.17
Nodes (11): 1. Bootstrap (local state only), 2. Backend and variables, 3. Validate and plan, 4. TLS certificate: two passes, 5. Apply (needs explicit approval), 6. Sandbox runtime (gVisor), Layout, OCI Always Free infrastructure (optional/legacy) (+3 more)

### Community 56 - "failover.sh"
Cohesion: 0.49
Nodes (9): arm2_container_count(), arm2_state(), assert_arm2_frozen(), cleanup(), duration_seconds(), job_row(), remote(), sandbox_container_count() (+1 more)

### Community 57 - "write_files"
Cohesion: 0.22
Nodes (8): package_update, packages, runcmd, write_files, content, owner, path, permissions

### Community 58 - "write_files"
Cohesion: 0.22
Nodes (8): package_update, packages, runcmd, write_files, content, owner, path, permissions

### Community 59 - "write_files"
Cohesion: 0.22
Nodes (8): package_update, packages, runcmd, write_files, content, owner, path, permissions

### Community 60 - "deploy.sh"
Cohesion: 0.44
Nodes (8): deploy_file(), harden_env(), install_unit(), preflight_runsc(), remote(), deploy.sh script, sha_for(), tf_run()

### Community 61 - "setup-local-host.sh"
Cohesion: 0.60
Nodes (4): DEBIAN_FRONTEND, fail(), log(), setup-local-host.sh script

### Community 62 - "jobs.js"
Cohesion: 0.14
Nodes (10): BASE_URL, body, getDuration, ITERATIONS, options, POLL_INTERVAL_MS, POLL_TIMEOUT_MS, postDuration (+2 more)

### Community 63 - "seed.sh"
Cohesion: 0.50
Nodes (3): LC_ALL, remote(), seed.sh script

### Community 66 - "reviews"
Cohesion: 0.08
Nodes (25): enabled, auto_incremental_review, drafts, enabled, chat, auto_reply, enable_free_tier, enabled (+17 more)

### Community 67 - "deadlineNewWorker"
Cohesion: 0.23
Nodes (16): deadlineClaimSeeded(), deadlineNewWorker(), deadlinePoll(), deadlineSeedJob(), deadlineTestConfig(), lockJobsTable(), newDeadlineRunner(), startDeadlineWorker() (+8 more)

### Community 68 - "New"
Cohesion: 0.18
Nodes (13): fixture, LogPresigner, Option, testEnvelope, newFixtureServer(), newFixtureWithPresigner(), containsString(), decodeTestEnvelope() (+5 more)

### Community 69 - "Store"
Cohesion: 0.21
Nodes (11): TestValidUUID(), ValidUUID(), scanJob(), scanJobWith(), validateCompletion(), Completion, Job, Store (+3 more)

### Community 70 - "metrics_test.go"
Cohesion: 0.35
Nodes (11): metricSample, labelsMatch(), parseSample(), parseSamples(), scrapeMetrics(), TestMetricsHTTPRequestLabels(), TestMetricsJobsSubmitted(), TestMetricsNotMountedOnPublicRouter() (+3 more)

### Community 71 - "Contributor Covenant Code of Conduct"
Cohesion: 0.15
Nodes (12): 1. Correction, 2. Warning, 3. Temporary Ban, 4. Permanent Ban, Attribution, Contributor Covenant Code of Conduct, Enforcement, Enforcement Guidelines (+4 more)

### Community 72 - "Verification log"
Cohesion: 0.40
Nodes (8): sandbox-runner AGENTS.md project guide, sandbox-runner CLAUDE.md project guide, Implementation Plan — sandbox-runner, Project Context, Architecture, and Work Status, sandbox-runner v1 Specification, Verification log, Metrics — Engineered Solutions Delivered (metrices.md), Metrics — Engineered Solutions Delivered (metrics.md)

### Community 73 - "Contributing"
Cohesion: 0.18
Nodes (9): Build, lint, and test, Contributing, Pull requests and commits, Reporting bugs and vulnerabilities, Rules every PR must respect, Reporting a vulnerability, Scope and hardening context, Security Policy (+1 more)

### Community 74 - "sandbox-runner — Architecture"
Cohesion: 0.25
Nodes (8): 1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`, 2. At-least-once execution and idempotency, 4. Measured numbers, 5. 10x bottlenecks, ranked, 6. Reaping and heartbeats, sandbox-runner — Architecture, BenchmarkClaimJobs(), verifyDrained()

### Community 75 - "Self-hosted 2-node runbook"
Cohesion: 0.22
Nodes (9): 1. Prepare both nodes, 2. PostgreSQL 17 on node-1, 3. Build and install release artifacts, 4. Migrate and seed on node-1, 5. Service environment and systemd units, 6. Cross-node failover, 7. k6 benchmark, 8. Collect the evidence (+1 more)

### Community 76 - "bug_report.md"
Cohesion: 0.29
Nodes (6): Environment, Expected behaviour, Logs, Security, Steps to reproduce, What happened

### Community 77 - "sandbox-runner"
Cohesion: 0.29
Nodes (7): Architecture, Development, Docs, License, Quickstart, Repository layout, sandbox-runner

### Community 78 - "eventCollector"
Cohesion: 0.53
Nodes (4): dockerEvent, eventCollector, eventIndex(), removalIndex()

### Community 79 - "feature_request.md"
Cohesion: 0.40
Nodes (4): Alternatives considered, Problem, Proposed solution, Scope check

### Community 80 - "PULL_REQUEST_TEMPLATE.md"
Cohesion: 0.40
Nodes (4): Changes, Checklist, Summary, Verification

### Community 81 - "clientFromEnv"
Cohesion: 0.40
Nodes (5): LogKey(), clientFromEnv(), envOr(), TestLogKey(), TestPutLogPresignRoundTrip()

## Knowledge Gaps
- **65 isolated node(s):** `sandbox-runner`, `LC_ALL`, `LC_ALL`, `DEBIAN_FRONTEND`, `Docker job isolation flags` (+60 more)
  These have ≤1 connection - possible missing edges or undocumented components. (Counts symbols only; 313 node(s) total have ≤1 connection when file, concept and rationale nodes are included.)
- **22 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **Why does `sandbox-runner — Architecture` connect `sandbox-runner — Architecture` to `newTestDockerClient`, `Verification log`?**
  _High betweenness centrality (0.051) - this node is a cross-community bridge._
- **What connects `sandbox-runner`, `LC_ALL`, `LC_ALL` to the rest of the system?**
  _65 weakly-connected nodes found - possible documentation gaps or missing edges._
- **Should `helpers_test.go` be split into smaller, more focused modules?**
  _Cohesion score 0.1370851370851371 - nodes in this community are weakly interconnected._
- **Why does `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` connect `sandbox-runner — Architecture` to `worker_test.go`?**
  _High betweenness centrality (0.026) - this node is a cross-community bridge._
- **Should `Server` be split into smaller, more focused modules?**
  _Cohesion score 0.09090909090909091 - nodes in this community are weakly interconnected._
- **Why does `Store` connect `Store` to `helpers_test.go`, `Server`, `worker_test.go`, `newTestDockerClient`, `context.Context`, `NewDB`, `time.Duration`, `ClaimedJob`, `deadlineNewWorker`, `New`?**
  _High betweenness centrality (0.021) - this node is a cross-community bridge._
- **Should `minio` be split into smaller, more focused modules?**
  _Cohesion score 0.06072874493927125 - nodes in this community are weakly interconnected._