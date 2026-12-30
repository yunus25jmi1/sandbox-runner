# Graph Report - sandbox-runner  (2026-12-30)

## Corpus Check
- 167 files · ~138,670 words
- Verdict: corpus is large enough that graph structure adds value.
- Unclassified: 22 file(s) not represented in the graph (top: .tftpl 6, .example 5, (none) 5)

## Summary
- 1158 nodes · 3192 edges · 87 communities (62 shown, 25 thin omitted)
- Extraction: 91% EXTRACTED · 9% INFERRED · 0% AMBIGUOUS · INFERRED: 284 edges (avg confidence: 0.84)
- Token cost: 0 input · 0 output

## Graph Freshness
- Built from commit: `89ea00f6`
- Run `git rev-parse HEAD` and compare to check if the graph is stale.
- Run `graphify update .` after code changes (no API cost).

## Community Hubs (Navigation)
- worker_test.go
- Server
- testing.T
- TestWorkerSIGKILLLeaseFailover
- api_test.go
- minio
- common.sh
- speckit-analyze command
- steps
- config.go
- markdown_sections.py
- Spec
- normalizeAndValidate
- .Run
- ContainerRef
- Worker
- M2 Production-Paranoia Review
- test
- reviews
- client.go
- s3.go
- context.Context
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
- Contributing
- Contributor Covenant Code of Conduct
- captureLog
- bug_report.md
- feature_request.md
- PULL_REQUEST_TEMPLATE.md
- Verification log
- api-key-hash.sh
- gen-self-signed-cert.sh
- datasources
- self-hosted-runbook.md
- Self-hosted 2-node runbook
- providers
- sandbox-runner
- count
- global
- Local cluster monitoring (Prometheus + Grafana)
- demux
- deploy-monitoring.sh
- .CompleteJob
- install-node-exporter.sh

## God Nodes (most connected - your core abstractions)
1. `NewDB()` - 49 edges
2. `Store` - 29 edges
3. `SeedTenant()` - 26 edges
4. `SeedJobs()` - 26 edges
5. `Server` - 25 edges
6. `newFixture()` - 24 edges
7. `newTestWorker()` - 20 edges
8. `Worker` - 19 edges
9. `startWorker()` - 18 edges
10. `newFakeRunner()` - 17 edges

## Surprising Connections (you probably didn't know these)
- `3. Isolation` --references--> `NewRunner()`  [INFERRED]
  docs/architecture.md → internal/sandbox/runner.go
- `3. Isolation` --references--> `RequireRuntime()`  [INFERRED]
  docs/architecture.md → internal/sandbox/runtime.go
- `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` --references--> `BenchmarkClaimJobs()`  [INFERRED]
  docs/architecture.md → internal/store/bench_test.go
- `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` --references--> `SeedJobs()`  [INFERRED]
  docs/architecture.md → internal/testutil/db.go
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

## Communities (87 total, 25 thin omitted)

### Community 0 - "worker_test.go"
Cohesion: 0.15
Nodes (7): tenantContextKey, prefixAllowed(), repoWithoutTag(), validateImage(), validRepo(), deref(), TestResultPrecedence()

### Community 1 - "Server"
Cohesion: 0.06
Nodes (39): apiMetrics, errorBody, Server, testEnvelope, main(), run(), tenantFrom(), errorEnvelope (+31 more)

### Community 2 - "testing.T"
Cohesion: 0.08
Nodes (84): 1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`, newMultiTenantFixture(), TestAuthStoreErrorWithNilLogger(), TestRateLimitIsPerTenant(), TestLogsEndpointRedirectsToMinIO(), BenchmarkClaimJobs(), drainQueue(), verifyDrained() (+76 more)

### Community 3 - "TestWorkerSIGKILLLeaseFailover"
Cohesion: 0.06
Nodes (51): main(), reap(), run(), 3. Isolation, dockerEvent, eventCollector, lockedBuffer, testBinaries (+43 more)

### Community 4 - "api_test.go"
Cohesion: 0.09
Nodes (43): fakePresigner, fixture, LogPresigner, metricSample, Option, assertJobResponse(), decodeError(), errorEnvelope (+35 more)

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

### Community 11 - "Spec"
Cohesion: 0.22
Nodes (8): deadlineWaitStarted(), completionFor(), Result, Spec, deadlineRunner, fakeRunner, runBlockMode, sweepRecord

### Community 12 - "normalizeAndValidate"
Cohesion: 0.17
Nodes (14): canonicalSpec, optionalInt, submitRequest, argvBytes(), argvHasNUL(), decodeArgv(), decodeEnv(), decodeJSONString() (+6 more)

### Community 13 - ".Run"
Cohesion: 0.12
Nodes (15): 2. At-least-once execution and idempotency, 4. Measured numbers, 5. 10x bottlenecks, ranked, 6. Reaping and heartbeats, sandbox-runner — Architecture, cleanupContext(), drainWait(), TestCleanupContextSurvivesCancelledParent() (+7 more)

### Community 14 - "ContainerRef"
Cohesion: 0.12
Nodes (18): JobResponse, isDockerNotFound(), sweep(), TestDeadlineExpired(), TestDockerListContainersMalformedAttemptLabel(), TestReapExpiredLoop(), TestReapExpiredRemoveErrorStops(), TestRemoveContainerNotFoundClass() (+10 more)

### Community 15 - "Worker"
Cohesion: 0.22
Nodes (6): scanClaimed(), specFor(), ClaimedJob, deadlineHandle, Runner, Worker

### Community 16 - "M2 Production-Paranoia Review"
Cohesion: 0.20
Nodes (10): Docker job isolation flags, Milestone 2 — Docker sandbox + failure-injection proofs (local), Isolation contract summary and residual kernel risk, Reaping split by outcome (claim-path, reclaim-exhausted, startup/periodic sweep), M2 Production-Paranoia Review, Sandbox isolation contract (network none, read-only rootfs, cap-drop ALL, ...), EXPLAIN evidence for claim and reclaim queries, M2-T1 verification (sandbox runner: spec, lifecycle, logs, sweep) (+2 more)

### Community 17 - "test"
Cohesion: 0.06
Nodes (31): DATABASE_URL, POSTGRES_DB, POSTGRES_PASSWORD, POSTGRES_USER, TEST_DATABASE_URL, jobs, test, name (+23 more)

### Community 18 - "reviews"
Cohesion: 0.08
Nodes (25): enabled, auto_incremental_review, drafts, enabled, chat, auto_reply, enable_free_tier, enabled (+17 more)

### Community 19 - "client.go"
Cohesion: 0.15
Nodes (14): NewClient(), TestChatCompletionsBaseURLWithV1Suffix(), TestChatCompletionsNon2xxMapping(), TestChatCompletionsRequestShape(), TestChatCompletionsTimeout(), TestChatCompletionsValidation(), upstreamError(), ChatRequest (+6 more)

### Community 20 - "s3.go"
Cohesion: 0.18
Nodes (10): LogKey(), New(), parseEndpoint(), clientFromEnv(), envOr(), TestLogKey(), TestNewRejectsInvalidConfig(), TestPutLogPresignRoundTrip() (+2 more)

### Community 21 - "context.Context"
Cohesion: 0.22
Nodes (3): dockerCallContext(), dockerContainers, oneByteReader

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
Cohesion: 0.15
Nodes (12): loadTrajectory(), main(), newIdempotencyKey(), run(), submit(), writePreview(), previewBody, trajectory (+4 more)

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
Cohesion: 0.18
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
Cohesion: 0.33
Nodes (10): AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, deploy_file(), harden_env(), install_unit(), preflight_runsc(), remote(), deploy.sh script (+2 more)

### Community 61 - "setup-local-host.sh"
Cohesion: 0.60
Nodes (4): DEBIAN_FRONTEND, fail(), log(), setup-local-host.sh script

### Community 62 - "jobs.js"
Cohesion: 0.14
Nodes (10): BASE_URL, body, getDuration, ITERATIONS, options, POLL_INTERVAL_MS, POLL_TIMEOUT_MS, postDuration (+2 more)

### Community 63 - "seed.sh"
Cohesion: 0.50
Nodes (3): LC_ALL, remote(), seed.sh script

### Community 66 - "Contributing"
Cohesion: 0.18
Nodes (9): Build, lint, and test, Contributing, Pull requests and commits, Reporting bugs and vulnerabilities, Rules every PR must respect, Reporting a vulnerability, Scope and hardening context, Security Policy (+1 more)

### Community 67 - "Contributor Covenant Code of Conduct"
Cohesion: 0.15
Nodes (12): 1. Correction, 2. Warning, 3. Temporary Ban, 4. Permanent Ban, Attribution, Contributor Covenant Code of Conduct, Enforcement, Enforcement Guidelines (+4 more)

### Community 68 - "captureLog"
Cohesion: 0.25
Nodes (7): captureLog(), newLogCapture(), TestLogCap(), TestLogCapture(), TestLogCaptureSplitWrites(), logCapture, LogResult

### Community 69 - "bug_report.md"
Cohesion: 0.29
Nodes (6): Environment, Expected behaviour, Logs, Security, Steps to reproduce, What happened

### Community 70 - "feature_request.md"
Cohesion: 0.40
Nodes (4): Alternatives considered, Problem, Proposed solution, Scope check

### Community 71 - "PULL_REQUEST_TEMPLATE.md"
Cohesion: 0.40
Nodes (4): Changes, Checklist, Summary, Verification

### Community 72 - "Verification log"
Cohesion: 0.42
Nodes (8): sandbox-runner AGENTS.md project guide, sandbox-runner CLAUDE.md project guide, Implementation Plan — sandbox-runner, Project Context, Architecture, and Work Status, sandbox-runner v1 Specification, Verification log, Metrics — Engineered Solutions Delivered (metrices.md), Metrics — Engineered Solutions Delivered (metrics.md)

### Community 75 - "datasources"
Cohesion: 0.15
Nodes (12): apiVersion, datasources, access, editable, isDefault, jsonData, name, type (+4 more)

### Community 76 - "self-hosted-runbook.md"
Cohesion: 0.22
Nodes (6): Known caveats, Local 2-node self-hosted cluster (Terraform), Prerequisites, State and secrets, Usage, What it manages

### Community 77 - "Self-hosted 2-node runbook"
Cohesion: 0.22
Nodes (9): 1. Prepare both nodes, 2. PostgreSQL 17 on node-1, 3. Build and install release artifacts, 4. Migrate and seed on node-1, 5. Service environment and systemd units, 6. Cross-node failover, 7. k6 benchmark, 8. Collect the evidence (+1 more)

### Community 78 - "providers"
Cohesion: 0.17
Nodes (11): apiVersion, path, providers, allowUiUpdates, disableDeletion, folder, name, options (+3 more)

### Community 79 - "sandbox-runner"
Cohesion: 0.29
Nodes (7): Architecture, Development, Docs, License, Quickstart, Repository layout, sandbox-runner

### Community 80 - "count"
Cohesion: 0.20
Nodes (9): description, usage, count, status, pg_sandbox_jobs, metrics, query, description (+1 more)

### Community 81 - "global"
Cohesion: 0.20
Nodes (9): global, evaluation_interval, scrape_interval, instance, scrape_configs, job_name, static_configs, labels (+1 more)

### Community 82 - "Local cluster monitoring (Prometheus + Grafana)"
Cohesion: 0.25
Nodes (7): Caveats, Deploy / re-run, Files, Local cluster monitoring (Prometheus + Grafana), Mac bridge, Topology, Verify without a browser

### Community 83 - "demux"
Cohesion: 0.47
Nodes (6): demux(), frame(), TestDemux(), TestDemuxTruncatedFrame(), drainCutoff(), TestDrainCutoffToleratesTruncatedStream()

## Knowledge Gaps
- **67 isolated node(s):** `sandbox-runner`, `LC_ALL`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `LC_ALL` (+62 more)
  These have ≤1 connection - possible missing edges or undocumented components. (Counts symbols only; 357 node(s) total have ≤1 connection when file, concept and rationale nodes are included.)
- **25 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **Why does `sandbox-runner — Architecture` connect `.Run` to `testing.T`, `TestWorkerSIGKILLLeaseFailover`, `Verification log`?**
  _High betweenness centrality (0.051) - this node is a cross-community bridge._
- **What connects `sandbox-runner`, `LC_ALL`, `AWS_ACCESS_KEY_ID` to the rest of the system?**
  _67 weakly-connected nodes found - possible documentation gaps or missing edges._
- **Should `Server` be split into smaller, more focused modules?**
  _Cohesion score 0.06442058496853018 - nodes in this community are weakly interconnected._
- **Why does `1. Queue choice: PostgreSQL `FOR UPDATE SKIP LOCKED`` connect `testing.T` to `.Run`?**
  _High betweenness centrality (0.024) - this node is a cross-community bridge._
- **Should `testing.T` be split into smaller, more focused modules?**
  _Cohesion score 0.08054123711340207 - nodes in this community are weakly interconnected._
- **Why does `SeedJobs()` connect `testing.T` to `worker_test.go`?**
  _High betweenness centrality (0.019) - this node is a cross-community bridge._
- **Should `TestWorkerSIGKILLLeaseFailover` be split into smaller, more focused modules?**
  _Cohesion score 0.05583972719522592 - nodes in this community are weakly interconnected._