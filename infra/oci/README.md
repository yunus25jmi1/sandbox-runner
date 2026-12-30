# OCI Always Free infrastructure (optional/legacy)

> Since revision 5 (2026-12-30) the deployment target is a self-hosted 2-node cluster
> ([`docs/self-hosted-runbook.md`](../../docs/self-hosted-runbook.md)); this Terraform is
> an optional/legacy path and is not part of the M3-T6/M3-T7 critical path.

Terraform for the sandbox-runner topology: one AMD API VM, two ARM workers
(ARM-1 also runs PostgreSQL 17), a 10 Mbps flexible load balancer, and OCI
Bastion for operator SSH. No private VM has a public IP.

## Prerequisites

- OCI API key and `~/.oci/config`-style values for the operator user.
- Terraform `1.9.8` is used through Docker (`hashicorp/terraform:1.9.8@sha256:18f9986038bbaf02cf49db9c09261c778161c51dcc7fb7e355ae8938459428cd`); no
  local install is needed.
- The `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` environment variables for
  the Object Storage S3-compatible API (the customer secret key pair).

## Runbook

All commands run from the repository root.

### 1. Bootstrap (local state only)

Creates the state bucket, the app IAM user/group, a policy scoped to the logs
bucket, and a customer secret key.

```bash
cp infra/oci/bootstrap/terraform.tfvars.example infra/oci/bootstrap/terraform.tfvars
$EDITOR infra/oci/bootstrap/terraform.tfvars

TF="docker run --rm --user $(id -u):$(id -g) -e HOME=/tmp \
  -v $PWD/infra/oci/bootstrap:/work -v $HOME/.oci:/oci:ro \
  -w /work hashicorp/terraform:1.9.8@sha256:18f9986038bbaf02cf49db9c09261c778161c51dcc7fb7e355ae8938459428cd"
$TF init
$TF plan
$TF apply
$TF output object_storage_namespace
$TF output app_customer_secret_key_id
$TF output -raw app_customer_secret_key   # write to a password manager, never a repo
```

`bootstrap/terraform.tfstate` is gitignored (`*.tfstate*`). Keep it safe: it
holds the secret key value.

Set `private_key_path = "/oci/oci_api_key.pem"` in the bootstrap tfvars so the
PEM is visible inside the container (the host path is not mounted).

### 2. Backend and variables

```bash
cp infra/oci/backend.hcl.example infra/oci/backend.hcl
cp infra/oci/terraform.tfvars.example infra/oci/terraform.tfvars
$EDITOR infra/oci/backend.hcl infra/oci/terraform.tfvars
export AWS_ACCESS_KEY_ID=<operator_state_key_id>
export AWS_SECRET_ACCESS_KEY=<operator_state_secret>
```

The bootstrap policy scopes the app key (`app_customer_secret_key_id` / `app_customer_secret_key`)
to `sandbox-logs` only, so it cannot read or write `sandbox-tfstate`. Use a separate
operator customer-secret key that has access to the state bucket for the S3 backend,
and never reuse the app key stored in `/etc/sandbox/env` on the VMs.

The Makefile mounts `~/.oci` read-only at `/oci` inside the Terraform
container, so set `private_key_path = "/oci/oci_api_key.pem"` (or pass a
different host directory with `TF_KEY_DIR=/path/to/keys make tf-plan`). Do not
copy the PEM under `infra/oci/`; `*.pem`, `terraform.tfvars`, `backend.hcl`
and `*.tfstate*` are gitignored regardless.

`db_password` is embedded in `DATABASE_URL` and must use only URL-safe
characters (`A-Z`, `a-z`, `0-9`, `.`, `_`, `~`, `-`); `openssl rand -hex 24`
works. Set `artifact_par_expires` to a few hours or days after the deploy (see
[Release artifact PARs](#release-artifact-pars)).

The operator API key is not a Terraform variable: `scripts/seed.sh` hashes
`API_KEY` on the host at seed time. `scripts/api-key-hash.sh` computes the same
SHA-256 hex offline (from `API_KEY`, a prompt, or stdin) without printing the key.

### 3. Validate and plan

```bash
make tf-validate   # fmt check + validate, no backend, no credentials
make tf-init       # connects the S3-compatible backend
make tf-plan
```

### 4. TLS certificate: two passes

The LB public IP, and therefore `lb_url` (`https://sandbox.<dashed-ip>.nip.io`),
is only known after the first apply, so the certificate is bootstrapped in two
passes:

1. Generate a placeholder self-signed certificate/key (no key material is
   printed; both files are gitignored) and paste them into `cert_pem` and
   `cert_key_pem` in `terraform.tfvars`:

   ```bash
   ./scripts/gen-self-signed-cert.sh            # writes infra/oci/tls/{cert,key}.pem
   ```

2. `make tf-apply`, then read `terraform output -raw lb_url`.
3. Issue a real certificate for that hostname (or replace it with a CA-issued
   certificate for the `lb_url` host, or your own domain pointing at the LB
   IP), update `cert_pem`/`cert_key_pem` in `terraform.tfvars`, and re-apply
   with `make tf-apply` (plan should show only the certificate change).

`curl -fsS` and k6 verify TLS, so steps after apply (deploy health checks,
failover, bench) need the real certificate, not the placeholder.

### 5. Apply (needs explicit approval)

```bash
make tf-apply
```

`apply` can create billable resources if the tenancy leaves the Always Free
limits. Review `make tf-plan` first and get explicit approval before apply.

If A1.Flex creation fails with `out of host capacity`, list the tenancy's
availability domains (`oci iam availability-domain list --compartment-id
<compartment_ocid>`) and set `availability_domain` in `terraform.tfvars` to a
different AD; leave it empty to use the first AD. The override is a tfvars
change, not a code change, and `make tf-plan` will show VM placement
replacement.

### 6. Sandbox runtime (gVisor)

Both ARM workers install gVisor `runsc` in cloud-init and register it with
Docker. The worker exits at startup when the daemon does not list it; it never
falls back to `runc`.

```bash
ssh arm1 'runsc --version && docker info --format "{{json .Runtimes}}"'
ssh arm2 'runsc --version && docker info --format "{{json .Runtimes}}"'
ssh arm1 'docker inspect --format "{{.HostConfig.Runtime}}" \
  $(docker ps -q --filter label=app=sandbox-runner)'
```

`scripts/deploy.sh` runs the same preflight before restarting a worker. gVisor
does not run on the macOS Docker daemon, so local tests pass `runc` explicitly.

## Release artifact PARs

`artifact_par_expires` is a required RFC3339 UTC timestamp; there is no long-lived
default. Set it to a few hours or days after each deploy, and re-apply the same
plan with a new expiry before the next deploy so the artifact PARs are
regenerated. Delete `dist/pars.env` as soon as the deploy finishes; it holds
live pre-authenticated URLs and should not outlive the rollout.

## Secrets (v1 accepted risk)

`db_password`, the S3 keys, and the TLS private key are stored in Terraform state
and rendered into cloud-init `user_data` for the VMs. That is an accepted v1 risk
for this legacy path; moving them to OCI Vault is follow-up work. Treat
`terraform.tfstate` as sensitive, and rotate the DB password, S3 customer secret
key, and TLS key on any operator change or suspected exposure by re-applying with
new values.

## Single-operator rule

The S3-compatible backend has **no state locking**. Exactly one operator runs
`tf-apply` at a time. Do not run apply from two machines or two terminals.

## Layout

| File | Contents |
| --- | --- |
| `versions.tf`, `providers.tf`, `backend.tf` | Terraform/provider pins, OCI provider, S3-compatible state |
| `variables.tf`, `terraform.tfvars.example` | Inputs (credentials-free in git) |
| `network.tf`, `security.tf`, `bastion.tf`, `logging.tf`, `storage.tf` | VCN, subnets, gateways, NSGs, OCI Bastion, flow logs, buckets, artifact PARs |
| `compute.tf`, `cloud-init/` | Three private VMs; cloud-init templates (Docker and gVisor `runsc` on the workers) |
| `lb.tf` | Flexible LB with TLS |
| `outputs.tf` | LB address and resource OCIDs |
| `bootstrap/` | One-time IAM and state bucket module (local state) |
