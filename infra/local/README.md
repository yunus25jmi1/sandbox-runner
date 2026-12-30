# Local 2-node self-hosted cluster (Terraform)

Terraform for the local `node-1`/`node-2` cluster described in
[`docs/self-hosted-runbook.md`](../../docs/self-hosted-runbook.md). The legacy OCI
Terraform under `infra/oci` is separate and untouched.

- **node-1**: `sandbox-postgres` container, `/opt/sandbox/bin/{api,migrate,worker}`,
  `sandbox` user, `/etc/sandbox/env`, systemd units in `/usr/lib/systemd/system`,
  migrations/optional seed, services `sandbox-api`, `sandbox-worker`,
  `sandbox-reaper.timer`.
- **node-2**: `/opt/sandbox/bin/worker`, `sandbox` user, `/etc/sandbox/env`,
  systemd units in `/usr/lib/systemd/system`, services `sandbox-worker`,
  `sandbox-reaper.timer`.

Provisioning uses only the built-in `terraform_data` resource with SSH connections
and local/remote provisioners, so no external Terraform providers are downloaded.

## Prerequisites

- Prebuilt linux/amd64 binaries at `dist/api-linux-amd64`, `dist/worker-linux-amd64`,
  `dist/migrate-linux-amd64` (see runbook step 3):

  ```bash
  mkdir -p dist
  for cmd in api worker migrate; do
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
      -ldflags "-X main.version=dev" -o "dist/${cmd}-linux-amd64" "./cmd/${cmd}"
  done
  ```

- Key-based SSH to both hosts as the configured user, with sudo access (password
  supplied as a sensitive variable).
- The expected SSH host public key of each node, set via `node_1_host_key` and
  `node_2_host_key`. Terraform verifies each node against these keys, rejecting
  MITM hosts. Collect all key types offered by the nodes (then compare against a
  trusted fingerprint):

  ```bash
  ssh-keyscan -t rsa,ecdsa,ed25519 192.168.1.16 | awk '{print $2, $3}'
  ssh-keyscan -t rsa,ecdsa,ed25519 192.168.1.18 | awk '{print $2, $3}'
  ```

  Pin the key Terraform negotiates. Its SSH client leaves `HostKeyAlgorithms`
  unset, so its default preference order is rsa-sha2-512 / rsa-sha2-256 / ssh-rsa,
  then ecdsa-sha2-nistp256/384/521, then ssh-ed25519. Pin the `ssh-rsa` key when
  the node offers it, otherwise ECDSA, otherwise Ed25519; pinning an Ed25519 key
  against a host that also offers RSA will fail the host key check.
- Host bootstrap (`docker`, `runsc`, pinned alpine image) is outside this module; run
  `scripts/setup-local-host.sh` on a clean node first.

## Usage

From `infra/local`:

```bash
cp terraform.tfvars.example terraform.tfvars   # edit hosts
export TF_VAR_sudo_password='<sudo password>'  # or put it in the gitignored terraform.tfvars
export TF_VAR_postgres_password='<16+ char password>'  # required; or put it in terraform.tfvars
terraform init
terraform validate
terraform plan
terraform apply
```

Or from the repository root with the pinned Terraform image:

```bash
cp infra/local/terraform.tfvars.example infra/local/terraform.tfvars
export TF_VAR_sudo_password='<sudo password>'
export TF_VAR_postgres_password='<16+ char password>'
make tf-local-validate
make tf-local-plan
```

`seed_operator_api_key_sha256` is optional; set it to the SHA-256 hex of the operator
API key (`./scripts/api-key-hash.sh`) to seed the tenant/key idempotently (the SQL
uses `ON CONFLICT DO NOTHING`).

## What it manages

- `terraform_data.postgres`: creates/runs the `sandbox-postgres` container on node-1
  with the `sandbox-pgdata` named volume and port 5432 bound to
  `postgres_bind_address` (loopback `127.0.0.1` by default, so only SSH-forwarded
  clients reach it). The required `postgres_password` variable (at least 16
  characters, not the legacy `sandbox` default) is passed to `docker run` through
  the environment (`-e POSTGRES_PASSWORD`), never on the docker/ssh argv, and the
  role password is reconciled on every apply with `ALTER USER` because
  `POSTGRES_PASSWORD` only takes effect when initdb initializes a fresh volume.
  If the container already exists with a different port binding (for example the
  earlier `-p 5432:5432` 0.0.0.0 mapping), it is recreated with the configured
  binding on the next apply while the `sandbox-pgdata` volume is kept; otherwise a
  stopped container is started. The volume is never deleted.
- Both nodes' `DATABASE_URL` values are derived in Terraform from
  `postgres_password` plus the `node_1_database_*` / `node_2_database_*` host and
  port variables and `postgres_sslmode`; there are no separate URL variables to
  drift out of sync with the container password.
- `terraform_data.node["node-1"]` / `["node-2"]`: ensures the `sandbox` user, installs
  only changed binaries, writes `/etc/sandbox/env` only when changed, installs systemd
  units to `/usr/lib/systemd/system` (and removes stale copies from
  `/etc/systemd/system` so `systemctl mask` works during failover), runs
  `daemon-reload` only if units changed, enables services, and restarts a service only
  when it is active and its binary, env file, or unit changed.
- `terraform_data.migrate_seed`: runs `migrate` on node-1 and optionally seeds the
  operator tenant/API key.

Resource triggers are content hashes (binaries, env, units, hosts). A no-op plan
replaces nothing and runs no provisioners; re-applying against an already-matched node
does not restart healthy services.

## State and secrets

- State is local at `infra/local/terraform.tfstate` (gitignored via `*.tfstate*`).
- `terraform.tfvars`, `.terraform/`, and plan files are gitignored. Never commit the
  sudo password, Postgres password, API key, or a tfvars file. Prefer
  `TF_VAR_postgres_password` / `TF_VAR_sudo_password` over writing them to disk.
- Both the password and the derived `DATABASE_URL`s are sensitive values stored in
  the local state file and in each node's `/etc/sandbox/env` (mode `0600`).
- Keep the state file private; treat it like any other operational state.
- The node env (with `DATABASE_URL`) and sudo password are streamed over pinned SSH
  into `~/.sandbox-tf` (mode 0700, files 0600) and removed by a remote `trap` on
  both success and failure; the migration script is piped directly to `bash -s` on
  node-1. Nothing secret is staged in `/tmp`.
- Every SSH/SCP call, including the local-exec helpers that upload binaries, node
  provisioning, and migration, uses a temporary known_hosts file populated with
  `node_1_host_key` / `node_2_host_key` and `StrictHostKeyChecking=yes`. There is
  no trust-on-first-use `accept-new` path.

## Known caveats

- **Relay endpoint**: while the Wi-Fi AP isolates clients, node-2's `DATABASE_URL`
  points at the Mac SSH relay (`192.168.1.19:15432`). The host/port are variables
  (`node_2_database_host` / `node_2_database_port`), not hardcoded; switch them to
  node-1's LAN address and port 5432 once client isolation is disabled, and set
  `postgres_bind_address` to node-1's LAN IP at the same time (the loopback default
  only accepts the SSH relay).
- **LAN exposure**: a relayed or LAN-bound setup carries database traffic over the
  LAN with `sslmode=disable`. Restrict port 5432 at the network layer so only the
  relay host (the Mac's IP) — or node-2 when it connects directly — can reach it,
  for example on node-1:

  ```bash
  sudo ufw allow from 192.168.1.19 to any port 5432 proto tcp
  sudo ufw deny 5432/tcp
  ```

  The equivalent nftables rule is
  `nft add rule inet filter input tcp dport 5432 ip saddr != 192.168.1.19 drop`
  (adjust to your firewall table/chain). A strong `postgres_password` is required
  by validation; do not reuse the legacy `sandbox` password.
- **Postgres TLS**: this module does not provision certificates, so the DSNs keep
  `sslmode=disable`. To enable TLS, put `server.crt`/`server.key` (with a SAN for
  the host node-2 dials) on node-1, start Postgres with `ssl=on` plus the cert
  paths (`command: -c ssl=on -c ssl_cert_file=... -c ssl_key_file=...`), install
  the CA on node-2, and set `postgres_sslmode = "verify-full"` with a hostname in
  `node_2_database_host` that matches the certificate. Until then, rely on the
  firewall restriction above.
- **Existing drop-ins**: files under `/etc/systemd/system/*.service.d/` (for example
  node-1's `sandbox-worker.service.d/concurrency.conf` with `WORKER_CONCURRENCY=4`)
  are not managed or removed.
- **Binary refresh**: first apply on the live nodes will replace deployed binaries and
  units with the current repository versions and restart the affected services if the
  content hashes differ. Review `terraform plan` and the hashes before applying.
- **Fresh state**: with no prior state, `terraform plan` reports the resources as
  creates even when the nodes already match. The provisioner scripts are idempotent
  and will no-op per file, so the first apply only changes what differs.
- **Docker access**: the provisioning scripts run `docker` as the SSH user (expected
  to be in the `docker` group; use sudo fallback not included).
- **No destructive teardown**: there is no `terraform destroy` behavior that removes
  the Postgres volume or data; do not add one.
