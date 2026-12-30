# Security Policy

## Reporting a vulnerability

Please report security issues **privately** using GitHub Security Advisories:

<https://github.com/yunus25jmi1/sandbox-runner/security/advisories/new>

Do not open a public issue, discussion, or pull request for a suspected vulnerability.
Include the affected component (API, worker, sandbox runner, store, object store), a
reproduction or proof of concept, and the impact you believe applies. You will get an
acknowledgement and updates through the advisory thread.

## Supported versions

The project is pre-1.0. Security fixes land on the `main` branch; there are no maintained
release branches yet. Please test against the latest `main` before reporting.

## Scope and hardening context

sandbox-runner executes untrusted commands, so job containers are hardened by design:

- gVisor (`runsc`) runtime, never a fallback to `runc`
- `--network=none`
- read-only root filesystem
- `cap-drop ALL`
- `no-new-privileges`
- non-root user inside the container
- explicit CPU, memory, and PID limits, plus a hard timeout
- no bind mounts and log driver `none`
- captured logs capped at 4 MiB

Reports that bypass these controls (for example, escaping the sandbox, reading another
tenant's job or logs, lease/duplicate-execution bugs that break tenant isolation, or
unauthenticated data exposure) are in scope. Reports about the local development setup
(default compose credentials such as `sandbox`/`sandbox` and the dev key
`dev-key-change-me`) are not vulnerabilities — those values are documented as local-only.
