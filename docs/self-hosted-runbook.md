# Self-hosted 2-node runbook

Steps from two clean hosts to the M3-T6 evidence recorded in
[`verification.md`](verification.md). The target topology is two self-hosted nodes:

- **node-1**: PostgreSQL 17, `cmd/api`, and one `cmd/worker`.
- **node-2**: one `cmd/worker` pointed at node-1's PostgreSQL over the LAN.

Both nodes run the gVisor `runsc` Docker runtime. The OCI Terraform under `infra/oci` is
optional/legacy and is not used here.

The runbook assumes SSH aliases `node-1` and `node-2` with sudo access (matching the
host-side helper scripts) and a LAN address for node-1 that node-2 and the k6 host can
reach. Commands below run from the repository root unless they say `node-1`/`node-2`.

## 1. Prepare both nodes

Run the host bootstrap on each node (Ubuntu 24.04 or Debian; x86_64 or aarch64). It
installs `docker.io`, installs and registers gVisor `runsc` 20260817.0, asserts the
runtime is listed by Docker, and pre-pulls the pinned multi-arch `alpine:3.20` digest used
by the benchmark.

```bash
sudo ./scripts/setup-local-host.sh   # on node-1
sudo ./scripts/setup-local-host.sh   # on node-2
```

Confirm the runtime on both nodes:

```bash
ssh node-1 'runsc --version && docker info --format "{{json .Runtimes}}"'
ssh node-2 'runsc --version && docker info --format "{{json .Runtimes}}"'
```

## 2. PostgreSQL 17 on node-1

Start the pinned Postgres 17 container on node-1. The `sandbox` user needs a
strong password (at least 16 characters; never the legacy `sandbox` default).
Supply it from your environment so it never lands in shell history or on the
`docker run` argv, and publish the port only where node-2 can reach it — loopback
when node-2 connects through an SSH relay, node-1's LAN IP only for direct LAN
access:

```bash
read -rs -p 'Postgres password: ' POSTGRES_PASSWORD; echo
printf '%s\n' "$POSTGRES_PASSWORD" | ssh node-1 'set -e
  IFS= read -r POSTGRES_PASSWORD; export POSTGRES_PASSWORD
  docker run -d --name sandbox-postgres --restart unless-stopped \
    -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=sandbox \
    -e POSTGRES_PASSWORD \
    -e POSTGRES_DB=sandbox \
    -v sandbox-pgdata:/var/lib/postgresql/data \
    postgres:17-alpine'
unset POSTGRES_PASSWORD
```

The password travels over SSH stdin, and `-e POSTGRES_PASSWORD` (no `=value`)
reads it from the remote shell's environment, so it never appears in `docker run`
process arguments or the `ssh` command line. The
`infra/local` Terraform module manages the same container from
`TF_VAR_postgres_password` and reconciles the role password with `ALTER USER` on
existing data volumes.

If node-2 reaches Postgres over the LAN (directly or through the Mac SSH relay)
and Postgres TLS is not enabled, restrict port 5432 at the network layer to the
relay host / node-2, for example on node-1:

```bash
sudo ufw allow from <relay-or-node-2-ip> to any port 5432 proto tcp
sudo ufw deny 5432/tcp
```

With `sslmode=disable` this firewall rule is the only thing protecting the
cleartext session; see the TLS note in section 5. `docker compose up -d postgres`
from the repository on node-1 is for local development only (it uses the
throwaway `sandbox`/`sandbox` credentials) and must not be exposed on a LAN.

## 3. Build and install release artifacts

Build the three binaries for the cluster's architecture. This workspace's
`Makefile` `release` target still emits the old OCI mix (amd64 API, arm64
worker/migrate); for the verified x86_64 laptops build all three for `linux/amd64` with
the same flags:

```bash
for cmd in api worker migrate; do
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-X main.version=dev" -o "dist/${cmd}-linux-amd64" "./cmd/${cmd}"
done
```

For arm64 nodes use `GOARCH=arm64` instead. Copy the binaries to the nodes:

```bash
scp dist/api-linux-amd64 dist/migrate-linux-amd64 dist/worker-linux-amd64 node-1:/tmp/
scp dist/worker-linux-amd64 node-2:/tmp/
ssh node-1 'sudo install -d -m 0755 -o root -g root /opt/sandbox/bin &&
  sudo install -m 0755 /tmp/api-linux-amd64 /opt/sandbox/bin/api &&
  sudo install -m 0755 /tmp/migrate-linux-amd64 /opt/sandbox/bin/migrate &&
  sudo install -m 0755 /tmp/worker-linux-amd64 /opt/sandbox/bin/worker'
ssh node-2 'sudo install -d -m 0755 -o root -g root /opt/sandbox/bin &&
  sudo install -m 0755 /tmp/worker-linux-amd64 /opt/sandbox/bin/worker'
```

## 4. Migrate and seed on node-1

Apply the embedded migrations (`001_init`, `002_queued_not_started`,
`003_next_run_at`) against node-1's Postgres:

```bash
ssh node-1 'DATABASE_URL="postgres://sandbox:<postgres-password>@localhost:5432/sandbox?sslmode=disable" \
  /opt/sandbox/bin/migrate'
ssh node-1 'docker exec -i sandbox-postgres psql -U sandbox -d sandbox -Atc \
  "select version from schema_migrations order by version"'
```

The query must list `001_init`, `002_queued_not_started`, and `003_next_run_at`.

Seed an operator tenant with an operator-supplied API key (`API_KEY`, 16–128 printable
ASCII; the script hashes it and never prints it):

```bash
export API_KEY='<operator key>'
ARM1_HOST=node-1 ./scripts/seed.sh
```

`scripts/seed.sh` reads `schema_migrations` and writes the tenant/key with
`sudo -u postgres psql -d sandbox` over SSH. If node-1 runs PostgreSQL in the container,
that OS-level `postgres` role is absent. In that case seed the dev tenant with
`db/seed_dev.sql` (`docker exec -i sandbox-postgres psql -U sandbox -d sandbox -f - < db/seed_dev.sql`
on node-1) or apply the same tenant/key SQL from `scripts/seed.sh` through
`docker exec -i sandbox-postgres psql -U sandbox -d sandbox` using the hash printed by
`./scripts/api-key-hash.sh`.

## 5. Service environment and systemd units

Create the unprivileged `sandbox` service user (a member of the `docker` group) on both
nodes, install the units, and write each node's environment file (mode `0600`,
root-owned). Never commit an environment file.

```bash
# On both nodes:
sudo useradd --system --no-create-home --shell /usr/sbin/nologin --groups docker sandbox
sudo install -d -m 0750 -o root -g sandbox /etc/sandbox
sudo install -m 0600 -o root -g root /dev/null /etc/sandbox/env
sudo install -m 0644 systemd/sandbox-api.service systemd/sandbox-worker.service \
  systemd/sandbox-reaper.service systemd/sandbox-reaper.timer /etc/systemd/system/
```

Use the same strong password in both `DATABASE_URL`s (percent-encode any URL
reserved characters in the password). node-1 `/etc/sandbox/env`:

```dotenv
DATABASE_URL=postgres://sandbox:<postgres-password>@localhost:5432/sandbox?sslmode=disable
LISTEN_ADDR=:8080
METRICS_ADDR=127.0.0.1:9090
ALLOWED_IMAGE_PREFIXES=alpine
WORKER_ID=node1-worker
WORKER_METRICS_ADDR=127.0.0.1:9091
```

node-2 `/etc/sandbox/env` — point `DATABASE_URL` at the endpoint node-2 can
reach: the relay's forwarded port (for example `192.168.1.19:15432`) while the
Wi-Fi AP isolates clients, otherwise node-1's LAN address:

```dotenv
DATABASE_URL=postgres://sandbox:<postgres-password>@<relay-or-node-1-lan-ip>:<port>/sandbox?sslmode=disable
ALLOWED_IMAGE_PREFIXES=alpine
WORKER_ID=node2-worker
WORKER_METRICS_ADDR=127.0.0.1:9091
```

**Database network exposure and TLS.** node-2's DSN travels the LAN in cleartext
while `sslmode=disable`. Restrict port 5432 on node-1 (or on the relay host) to
only the peer that needs it — for the Mac relay that is the Mac's LAN IP
(`192.168.1.19`), for direct LAN access it is node-2 — with a `ufw` rule such as
`sudo ufw allow from 192.168.1.19 to any port 5432 proto tcp && sudo ufw deny 5432/tcp`,
or the nftables equivalent. Enabling TLS (`ssl=on` with a server certificate that
carries a SAN for the host node-2 dials, the CA installed on node-2, and
`sslmode=verify-full`) is recommended once the relay/firewall is in place; the
`infra/local` module does not provision certificates yet, so it documents this as
a follow-up rather than automating it.

Optional values (`RATE_LIMIT_RPS`, `RATE_LIMIT_BURST`, `LEASE_TTL`,
`HEARTBEAT_INTERVAL`, `RECLAIM_INTERVAL`, `SWEEP_INTERVAL`, `WORKER_CONCURRENCY`, and the
`S3_*` log-upload settings) are documented in `.env.example`.

Start the services:

```bash
ssh node-1 'sudo systemctl daemon-reload &&
  sudo systemctl enable --now sandbox-api sandbox-worker sandbox-reaper.timer'
ssh node-2 'sudo systemctl daemon-reload &&
  sudo systemctl enable --now sandbox-worker sandbox-reaper.timer'
```

To run direct binaries instead of systemd (for example during a local test), export the
same environment file and invoke the binary as the docker-group user:

```bash
set -a && . /etc/sandbox/env && set +a
/opt/sandbox/bin/api    # node-1
/opt/sandbox/bin/worker # node-1 and node-2
```

The failover script below controls `sandbox-worker` with `systemctl`, so the systemd
units must be installed before running it.

## 6. Cross-node failover

`scripts/failover.sh` stops node-1's worker, submits a long job, expects node-2 to claim
attempt 1, masks and `SIGKILL`s node-2's worker, starts node-1's worker, and requires
node-1 to complete attempt 2. It checks the orphan container's Docker runtime before
unmasking node-2 and fails if it is not `runsc`.

```bash
API_URL="http://<node-1-lan-ip>:8080" \
API_KEY="$API_KEY" \
IMAGE="alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc" \
ARM1_HOST=node-1 ARM2_HOST=node-2 \
ARM1_WORKER_ID=node1-worker ARM2_WORKER_ID=node2-worker \
./scripts/failover.sh
```

The script also reads job rows with `sudo -u postgres psql -d sandbox` on node-1; the
containerized Postgres caveat from the seed step applies. The proof must end with
`attempts=2`, `succeeded`, `exit_code=0`, a different `worker_id` for attempt 2, and no
`sandbox-runner` containers left on either node.

## 7. k6 benchmark

Run the 1,000-iteration, 8 rps benchmark against node-1's API from a Linux host with
Docker (node-1 works; `make bench` uses `--network host`). `bench/k6/jobs.js` only
accepts localhost targets by default, so a deployed target requires
`ALLOW_NON_LOCAL=true`:

```bash
BASE_URL="http://<node-1-lan-ip>:8080" \
API_KEY="$API_KEY" \
IMAGE="alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc" \
ITERATIONS=1000 RATE=8 POLL_TIMEOUT_MS=120000 \
ALLOW_NON_LOCAL=true \
make bench
```

Record `iterations=1000`, `http_req_failed=0`, POST p50/p99, GET p50/p99, and
`queue_to_marked_running` p50/p99 in `docs/verification.md`. If queue latency bottlenecks
the target, raise `WORKER_CONCURRENCY` and record before/after numbers.

Recorded result on the two 2-core non-KVM hosts (see `docs/verification.md`): with
`WORKER_CONCURRENCY=4` on both nodes this exact 8 rps target completed **154 / 1000
iterations** (0.63 jobs/s, 847 dropped) with `http_req_failed` 0, POST p50 239.36 ms /
p99 648.25 ms, GET p50 8.3 ms / p99 66.81 ms, and `queue_to_marked_running` p50 45.69 s /
p99 1m45s — the cluster is CPU-bound on gVisor container lifecycle, not queueing. The
`WORKER_CONCURRENCY` 1/2/4/8 sweep put the knee at **4 per node** (8 slots cluster-wide,
~0.68 jobs/s pooled; higher concurrency only stretches create/start/wait), so keep
`WORKER_CONCURRENCY=4` and lower `RATE` for a passing run on this hardware instead of
rerunning 8 rps blindly; reaching 8 jobs/s needs more cores.

## 8. Collect the evidence

For the M3-T6/M3-T7 record, capture on both nodes:

```bash
runsc --version
docker info --format '{{json .Runtimes}}'
docker ps -aq --filter 'label=app=sandbox-runner'   # must be empty
systemctl is-active sandbox-worker sandbox-reaper.timer
```

On node-1 also check `systemctl is-active sandbox-api`, the OOM result of an over-limit
job (`failure_reason=oom_killed`), and the schema versions from step 4. Write the
commands, outputs, failover transcript, and k6 summary into `docs/verification.md`.
