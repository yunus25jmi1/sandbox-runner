# OCI Always Free infrastructure (M3)

Terraform for the sandbox-runner topology: one AMD API VM, two ARM workers
(ARM-1 also runs PostgreSQL 17), a 10 Mbps flexible load balancer, and OCI
Bastion for operator SSH. No private VM has a public IP.

## Prerequisites

- OCI API key and `~/.oci/config`-style values for the operator user.
- Terraform `1.9.8` is used through Docker (`hashicorp/terraform:1.9.8`); no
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
  -v $PWD/infra/oci/bootstrap:/work -w /work hashicorp/terraform:1.9.8"
$TF init
$TF plan
$TF apply
$TF output object_storage_namespace
$TF output app_customer_secret_key_id
$TF output -raw app_customer_secret_key   # write to a password manager, never a repo
```

`bootstrap/terraform.tfstate` is gitignored (`*.tfstate*`). Keep it safe: it
holds the secret key value.

### 2. Backend and variables

```bash
cp infra/oci/backend.hcl.example infra/oci/backend.hcl
cp infra/oci/terraform.tfvars.example infra/oci/terraform.tfvars
$EDITOR infra/oci/backend.hcl infra/oci/terraform.tfvars
export AWS_ACCESS_KEY_ID=<app_customer_secret_key_id>
export AWS_SECRET_ACCESS_KEY=<app_customer_secret_key>
```

### 3. Validate and plan

```bash
make tf-validate   # fmt check + validate, no backend, no credentials
make tf-init       # connects the S3-compatible backend
make tf-plan
```

### 4. Apply (needs explicit approval)

```bash
make tf-apply
```

`apply` can create billable resources if the tenancy leaves the Always Free
limits. Review `make tf-plan` first and get explicit approval before apply.

### 5. Sandbox runtime (gVisor)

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

## Single-operator rule

The S3-compatible backend has **no state locking**. Exactly one operator runs
`tf-apply` at a time. Do not run apply from two machines or two terminals.

## Layout

| File | Contents |
| --- | --- |
| `versions.tf`, `providers.tf`, `backend.tf` | Terraform/provider pins, OCI provider, S3-compatible state |
| `variables.tf`, `terraform.tfvars.example` | Inputs (credentials-free in git) |
| `network.tf`, `security.tf`, `bastion.tf`, `logging.tf`, `storage.tf` | VCN, subnets, gateways, NSGs, flow logs, buckets |
| `compute.tf`, `cloud-init/` | Three private VMs; cloud-init templates (Docker and gVisor `runsc` on the workers) |
| `lb.tf`, `iam.tf` | Flexible LB with TLS; state/logs buckets and lifecycle rules |
| `outputs.tf` | LB address and resource OCIDs |
| `bootstrap/` | One-time IAM and state bucket module (local state) |
