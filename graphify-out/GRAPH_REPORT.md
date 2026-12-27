# Graph Report - sandbox-runner  (2026-12-27)

## Corpus Check
- 126 files · ~108,728 words
- Verdict: corpus is large enough that graph structure adds value.
- Unclassified: 9 file(s) not represented in the graph (top: .example 4, (none) 3, .service 2)

## Summary
- 857 nodes · 2574 edges · 64 communities (43 shown, 21 thin omitted)
- Extraction: 91% EXTRACTED · 9% INFERRED · 0% AMBIGUOUS · INFERRED: 242 edges (avg confidence: 0.84)
- Token cost: 192,254 input · 0 output

## Graph Freshness
- Built from commit: `d938684a`
- Run `git rev-parse HEAD` and compare to check if the graph is stale.
- Run `graphify update .` after code changes (no API cost).

## Community Hubs (Navigation)
- Entrypoints & Build Tooling
- API Server & Handlers
- Test Fixtures & Auth
- eventCollector
- HTTP Test Harness
- Docker Compose Topology
- Spec Kit Bash Scripts
- speckit-analyze command
- CI Workflows
- Config & Worker Entry
- Markdown Section Script
- Job
- API Request Decoding
- Docker Isolation Config Tests
- Container Reap & Sweep
- Worker
- M2 Isolation & Review Docs
- Log Demux & Streaming
- Log Capture & Budget
- Project Documentation Set
- Log Presigner & Sink
- router_errors_test.go
- Log Storage Contract
- M3 Deployment & Benchmark
- Test Main & Scratch DB
- Lease Protocol Docs
- Data Model & Job Lifecycle
- M1 Audit Fixes
- create-new-feature.sh script
- Milestone & Topology Docs
- Rate Limiting & Metrics
- Project Rules & Plan
- Design Decisions
- OOM & Fork-Bomb Proofs
- Repository Conventions
- Graphify Exploration Rule
- Milestone 1 Verification
- Known Limitations & Non-Goals
- Request Pipeline & Submission
- Tenancy & Auth Security
- API Contract & Errors
- Idempotency & Payload Hash
- Helper Script x.sh
- M1-T1 Bootstrap Verification
- M1-T2 Store Verification
- M1-T4 API Core Verification
- M1-T5 Rate Limit Verification
- Project Root
- speckit-tasks command
- speckit-constitution command
- speckit-checklist command
- speckit-specify command
- OCI Always Free infrastructure (M3)
- failover.sh
- write_files
- write_files
- write_files
- deploy.sh
- demux
- Store
- .CompleteJob

## God Nodes (most connected - your core abstractions)
1. `NewDB()` - 44 edges
2. `Store` - 28 edges
3. `Server` - 25 edges
4. `SeedTenant()` - 24 edges
5. `SeedJobs()` - 23 edges
6. `newFixture()` - 23 edges
7. `Worker` - 19 edges
8. `newTestWorker()` - 18 edges
9. `startWorker()` - 17 edges
10. `TestWorkerSIGKILLLeaseFailover()` - 17 edges

## Surprising Connections (you probably didn't know these)
- `Docker job isolation flags` --semantically_similar_to--> `Sandbox isolation contract (network none, read-only rootfs, cap-drop ALL, ...)`  [INFERRED] [semantically similar]
  AGENTS.md → docs/spec.md
- `Postgres source of truth; execution is at-least-once` --semantically_similar_to--> `Lease protocol (claim, heartbeat, completion, reclaim)`  [INFERRED] [semantically similar]
  AGENTS.md → docs/spec.md
- `Contract-change protocol (blast-radius substitute)` --semantically_similar_to--> `Run blast-radius before contract edits`  [INFERRED] [semantically similar]
  docs/plan.md → AGENTS.md
- `Failure protocol (root-cause substitute)` --semantically_similar_to--> `Root-cause discipline: never patch symptoms, no sleeps or timeout raises`  [INFERRED] [semantically similar]
  docs/plan.md → AGENTS.md
- `speckit-analyze command` --references--> `Project Constitution Template Placeholders`  [EXTRACTED]
  .claude/skills/speckit-analyze/SKILL.md → .specify/memory/constitution.md

## Import Cycles
- 2-file cycle: `internal/store/jobs_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/jobs_test.go -> internal/store/tenants_test.go -> internal/store/jobs_test.go`
- 2-file cycle: `internal/store/lease_test.go -> internal/testutil/db.go -> internal/store/lease_test.go`
- 2-file cycle: `internal/store/lease_test.go -> internal/store/tenants_test.go -> internal/store/lease_test.go`
- 2-file cycle: `internal/store/main_test.go -> internal/testutil/db.go -> internal/store/main_test.go`
- 2-file cycle: `internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/tenants_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/store/main_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/testutil/db.go -> internal/store/lease_test.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/lease_test.go -> internal/store/main_test.go -> internal/testutil/db.go -> internal/store/lease_test.go`
- 3-file cycle: `internal/store/lease_test.go -> internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/lease_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/testutil/db.go -> internal/store/tenants_test.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/lease_test.go -> internal/testutil/db.go -> internal/store/tenants_test.go -> internal/store/lease_test.go`
- 3-file cycle: `internal/store/main_test.go -> internal/testutil/db.go -> internal/store/tenants_test.go -> internal/store/main_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/store/tenants_test.go -> internal/store/lease_test.go -> internal/store/jobs_test.go`
- 3-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/store/tenants_test.go -> internal/store/jobs_test.go`
- 4-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/store/main_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`
- 4-file cycle: `internal/store/jobs_test.go -> internal/store/lease_test.go -> internal/store/tenants_test.go -> internal/testutil/db.go -> internal/store/jobs_test.go`

## Hyperedges (group relationships)
- **M2 production-paranoia review checklist items** — docs_reviews_m2_production_paranoia_review, docs_reviews_m2_production_paranoia_guarded_completion, docs_reviews_m2_production_paranoia_docker_call_deadline, docs_reviews_m2_production_paranoia_reaping_split, docs_reviews_m2_production_paranoia_heartbeat_outlives_upload, docs_reviews_m2_production_paranoia_log_budget_includes_marker, docs_reviews_m2_production_paranoia_malformed_uuid_404, docs_reviews_m2_production_paranoia_bounded_metric_labels, docs_reviews_m2_production_paranoia_pre_pulled_images [EXTRACTED 1.00]
- **Spec Kit Artifact Templates** — specify_templates_constitution_template_constitution_template, specify_templates_spec_template_spec_template, specify_templates_plan_template_plan_template, specify_templates_tasks_template_tasks_template, specify_templates_checklist_template_checklist_template [EXTRACTED 1.00]
- **Spec Kit Feature Workflow Chain** — claude_skills_speckit_constitution_skill_speckit_constitution, claude_skills_speckit_specify_skill_speckit_specify, claude_skills_speckit_clarify_skill_speckit_clarify, claude_skills_speckit_plan_skill_speckit_plan, claude_skills_speckit_tasks_skill_speckit_tasks, claude_skills_speckit_analyze_skill_speckit_analyze, claude_skills_speckit_implement_skill_speckit_implement, claude_skills_speckit_converge_skill_speckit_converge [EXTRACTED 1.00]
- **Job lifecycle and lease protocol concepts** — docs_spec_job_state_machine, docs_spec_lease_protocol, docs_project_context_job_lifecycle, docs_project_context_lease_protocol, docs_reviews_m2_production_paranoia_guarded_completion, docs_plan_locked_decisions [INFERRED 0.85]
- **Milestone 1-2 verification gates and failure proofs** — docs_verification_m0_lifecycle_proof, docs_verification_m1_t6, docs_verification_m2_t4, docs_verification_m2_t5, docs_verification_m2_t6, docs_plan_m1_api_queue, docs_plan_m2_sandbox_proofs [INFERRED 0.85]
- **Requirements Quality Checklist and Field Citation Controls** — claude_skills_speckit_checklist_skill_unit_tests_for_requirements, claude_skills_speckit_checklist_skill_reviewer_owned_checklist_lifecycle, claude_skills_speckit_implement_skill_checklist_gate, claude_skills_speckit_clarify_skill_requirements_checklist_revalidation, claude_skills_speckit_specify_skill_spec_quality_checklist [INFERRED 0.85]

## Communities (64 total, 21 thin omitted)

### Community 0 - "Entrypoints & Build Tooling"
Cohesion: 0.14
Nodes (7): tenantContextKey, prefixAllowed(), repoWithoutTag(), validateImage(), validRepo(), deref(), TestResultPrecedence()

### Community 1 - "API Server & Handlers"
Cohesion: 0.08
Nodes (23): apiMetrics, errorBody, JobResponse, Server, tenantFrom(), errorEnvelope, fieldDetail, writeError() (+15 more)

### Community 2 - "Test Fixtures & Auth"
Cohesion: 0.08
Nodes (91): Option, testBinaries, newFixtureServer(), newMultiTenantFixture(), TestAuthStoreErrorWithNilLogger(), TestRateLimitIsPerTenant(), New(), TestLogsEndpointRedirectsToMinIO() (+83 more)

### Community 3 - "eventCollector"
Cohesion: 0.08
Nodes (20): dockerEvent, eventCollector, lockedBuffer, NewClient(), TestDockerListContainersMalformedAttemptLabel(), newDeadlineRecorder(), newTestDockerClient(), TestRunImageInspectHasDeadline() (+12 more)

### Community 4 - "HTTP Test Harness"
Cohesion: 0.11
Nodes (39): fixture, LogPresigner, metricSample, assertJobResponse(), decodeError(), errorEnvelope, fieldDetail, jobBody() (+31 more)

### Community 5 - "Docker Compose Topology"
Cohesion: 0.06
Nodes (38): command, depends_on, entrypoint, environment, image, restart, minio, MINIO_ROOT_PASSWORD (+30 more)

### Community 6 - "Spec Kit Bash Scripts"
Cohesion: 0.19
Nodes (21): check-prerequisites.sh script, check_dir(), check_file(), find_specify_root(), format_speckit_command(), get_current_branch(), get_feature_paths(), get_invoke_separator() (+13 more)

### Community 7 - "speckit-analyze command"
Cohesion: 0.18
Nodes (12): Constrained-Field Citation Coverage, Extension Hooks (.specify/extensions.yml), Specification Analysis Report, speckit-analyze command, Ambiguity and Coverage Scan Taxonomy, Requirements Checklist Re-Validation, speckit-clarify command, Plan Phase 0: Outline & Research (+4 more)

### Community 8 - "CI Workflows"
Cohesion: 0.05
Nodes (37): args, inputs, integration, spec, speckit_review_plan_verdict, speckit_review_spec_verdict, default, prompt (+29 more)

### Community 9 - "Config & Worker Entry"
Cohesion: 0.14
Nodes (24): main(), run(), Config, S3Config, WorkerConfig, DatabaseURL(), getbool(), getduration() (+16 more)

### Community 10 - "Markdown Section Script"
Cohesion: 0.13
Nodes (8): _anchor(), _link_labels(), _main(), replace_section(), SectionCandidate, SectionDiagnostic, SectionReplacementError, validate_section_selector()

### Community 11 - "Job"
Cohesion: 0.33
Nodes (7): TestValidUUID(), ValidUUID(), scanJob(), scanJobWith(), Job, SubmitParams, submitIsolationJob()

### Community 12 - "API Request Decoding"
Cohesion: 0.17
Nodes (14): canonicalSpec, optionalInt, submitRequest, argvBytes(), argvHasNUL(), decodeArgv(), decodeEnv(), decodeJSONString() (+6 more)

### Community 13 - "Docker Isolation Config Tests"
Cohesion: 0.15
Nodes (12): TestConfigIsolation(), TestConfigIsPure(), testSpec(), config(), deadlineWaitStarted(), completionFor(), Result, Spec (+4 more)

### Community 14 - "Container Reap & Sweep"
Cohesion: 0.25
Nodes (8): sweep(), TestSweepKeep(), TestSweepKeepErrorStopsSweep(), dockerCallContext(), containerLister, ContainerRef, fakeContainers, Runner

### Community 15 - "Worker"
Cohesion: 0.30
Nodes (4): cleanupContext(), TestCleanupContextSurvivesCancelledParent(), Runner, Worker

### Community 16 - "M2 Isolation & Review Docs"
Cohesion: 0.20
Nodes (10): Docker job isolation flags, Milestone 2 — Docker sandbox + failure-injection proofs (local), Isolation contract summary and residual kernel risk, Reaping split by outcome (claim-path, reclaim-exhausted, startup/periodic sweep), M2 Production-Paranoia Review, Sandbox isolation contract (network none, read-only rootfs, cap-drop ALL, ...), EXPLAIN evidence for claim and reclaim queries, M2-T1 verification (sandbox runner: spec, lifecycle, logs, sweep) (+2 more)

### Community 17 - "Log Demux & Streaming"
Cohesion: 0.32
Nodes (3): oneByteReader, Config, LogSink

### Community 18 - "Log Capture & Budget"
Cohesion: 0.25
Nodes (7): captureLog(), newLogCapture(), TestLogCap(), TestLogCapture(), TestLogCaptureSplitWrites(), logCapture, LogResult

### Community 19 - "Project Documentation Set"
Cohesion: 0.43
Nodes (8): sandbox-runner AGENTS.md project guide, sandbox-runner CLAUDE.md project guide, Implementation Plan — sandbox-runner, Project Context, Architecture, and Work Status, sandbox-runner v1 Specification, Verification log, Metrics — Engineered Solutions Delivered (metrices.md), Metrics — Engineered Solutions Delivered (metrics.md)

### Community 21 - "router_errors_test.go"
Cohesion: 0.09
Nodes (24): testEnvelope, main(), run(), main(), run(), limitersFromEnv(), nonNegativeIntEnv(), containsString() (+16 more)

### Community 22 - "Log Storage Contract"
Cohesion: 0.29
Nodes (7): Log storage key shape and 4 MiB capture budget, Heartbeat outlives log upload and stops after CompleteJob, 4 MiB log budget includes truncation marker (head + marker + tail), Log capture and storage (4 MiB cap, marker inside budget, presigned GET), M2-T3 verification (object storage and real log endpoints), Entry 2 — M2-T3 object storage and log endpoints metrics, Entry 2 — M2-T3 object storage and log endpoints metrics

### Community 23 - "M3 Deployment & Benchmark"
Cohesion: 0.33
Nodes (6): M3-T4 release artifacts, systemd units, deploy.sh and failover.sh, M3-T6 apply, seed, cross-VM failover, k6 benchmark, deploy.sh secret-privacy accepted risk deferred to M3-T4, M2-T4 verification (SIGKILL lease failover proof), Entry 3 — M2-T4 SIGKILL lease failover proof metrics, Entry 3 — M2-T4 SIGKILL lease failover proof metrics

### Community 24 - "Test Main & Scratch DB"
Cohesion: 0.47
Nodes (5): TestMain(), ScratchDatabase(), TestMain(), resolveDockerHost(), TestMain()

### Community 25 - "Lease Protocol Docs"
Cohesion: 0.40
Nodes (4): Lease protocol defaults (lease TTL 60s, heartbeat 15s, reclaim 20s), Guarded completion (id + worker + attempt + status), Lease protocol (claim, heartbeat, completion, reclaim), M1-T3 verification (lease claim, heartbeat, completion, reclaim)

### Community 26 - "Data Model & Job Lifecycle"
Cohesion: 0.40
Nodes (5): Data model (tenants, api_keys, jobs, schema_migrations, claim and lease-expiry indexes), Job lifecycle transitions and guarded state changes, Failure reasons (lease_exhausted, oom_killed, timed_out, nonzero_exit, sandbox_error), Job state machine (queued -> leased -> running -> succeeded/failed), M0 schema lifecycle proof (db/validation/001_lifecycle.sql)

### Community 27 - "M1 Audit Fixes"
Cohesion: 0.40
Nodes (4): Malformed path UUID returns 404 not_found on every route, M1 post-gate audit gap fixes (10 root-cause fixes), Entry 1 — Milestone 1 audit gap fixes metrics, Entry 1 — Milestone 1 audit gap fixes metrics

### Community 28 - "create-new-feature.sh script"
Cohesion: 0.41
Nodes (11): branch_byte_count(), clean_branch_name(), contains_non_ascii(), fit_branch_name(), generate_branch_name(), get_highest_from_specs(), is_feature_number_in_range(), create-new-feature.sh script (+3 more)

### Community 29 - "Milestone & Topology Docs"
Cohesion: 0.50
Nodes (4): Milestone 3 — OCI Always Free Terraform + multi-node benchmark, Milestone 4 — Architecture doc + optional Wiro eval client, Local topology (compose PostgreSQL, API and worker on host, MinIO), OCI Always Free topology (10 Mbps LB, API VM, two ARM workers, ~141 GB boot volumes)

### Community 30 - "Rate Limiting & Metrics"
Cohesion: 0.50
Nodes (4): Rate limiting and observability implementation, Bounded metric labels (route pattern, closed method set, no tenant/job), Observability metrics (sandbox_ prefix, bounded labels, no tenant/job), Per-tenant token bucket rate limiting on POST /v1/jobs

### Community 33 - "OOM & Fork-Bomb Proofs"
Cohesion: 0.67
Nodes (3): M2-T5 verification (OOM and fork-bomb isolation proofs), Entry 4 — M2-T5 OOM and fork-bomb isolation proof metrics, Entry 4 — M2-T5 OOM and fork-bomb isolation proof metrics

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

### Community 55 - "OCI Always Free infrastructure (M3)"
Cohesion: 0.20
Nodes (9): 1. Bootstrap (local state only), 2. Backend and variables, 3. Validate and plan, 4. Apply (needs explicit approval), Layout, OCI Always Free infrastructure (M3), Prerequisites, Runbook (+1 more)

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
Cohesion: 0.47
Nodes (7): deploy_file(), harden_env(), install_unit(), remote(), deploy.sh script, sha_for(), tf_run()

### Community 61 - "demux"
Cohesion: 0.50
Nodes (4): demux(), frame(), TestDemux(), TestDemuxTruncatedFrame()

### Community 62 - "Store"
Cohesion: 0.18
Nodes (7): scanClaimed(), deadlineClaimSeeded(), specFor(), claimOneOf(), ClaimedJob, ReclaimResult, Store

## Knowledge Gaps
- **62 isolated node(s):** `sandbox-runner`, `Docker job isolation flags`, `Isolation contract summary and residual kernel risk`, `Reaping split by outcome (claim-path, reclaim-exhausted, startup/periodic sweep)`, `EXPLAIN evidence for claim and reclaim queries` (+57 more)
  These have ≤1 connection - possible missing edges or undocumented components. (Counts symbols only; 203 node(s) total have ≤1 connection when file, concept and rationale nodes are included.)
- **21 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **Why does `Server` connect `API Server & Handlers` to `Entrypoints & Build Tooling`, `Test Fixtures & Auth`, `eventCollector`, `HTTP Test Harness`, `Log Presigner & Sink`, `router_errors_test.go`, `Store`?**
  _High betweenness centrality (0.018) - this node is a cross-community bridge._
- **What connects `sandbox-runner`, `Docker job isolation flags`, `Isolation contract summary and residual kernel risk` to the rest of the system?**
  _62 weakly-connected nodes found - possible documentation gaps or missing edges._
- **Should `Entrypoints & Build Tooling` be split into smaller, more focused modules?**
  _Cohesion score 0.14082397003745317 - nodes in this community are weakly interconnected._
- **Why does `Store` connect `Store` to `Entrypoints & Build Tooling`, `API Server & Handlers`, `Test Fixtures & Auth`, `Job`, `Worker`, `router_errors_test.go`, `.CompleteJob`?**
  _High betweenness centrality (0.015) - this node is a cross-community bridge._
- **Should `API Server & Handlers` be split into smaller, more focused modules?**
  _Cohesion score 0.08357685563997662 - nodes in this community are weakly interconnected._
- **Why does `Worker` connect `Worker` to `Entrypoints & Build Tooling`, `API Server & Handlers`, `Test Fixtures & Auth`, `Log Demux & Streaming`, `router_errors_test.go`, `Store`?**
  _High betweenness centrality (0.010) - this node is a cross-community bridge._
- **Should `Test Fixtures & Auth` be split into smaller, more focused modules?**
  _Cohesion score 0.07616161616161617 - nodes in this community are weakly interconnected._