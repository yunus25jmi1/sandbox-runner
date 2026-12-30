# Local cluster monitoring (Prometheus + Grafana)

Self-contained monitoring for the two-node `sandbox-runner` cluster. It lives
outside the Terraform state (`infra/local/main.tf` owns only the app), so
re-applying Terraform never touches it. Everything runs on the nodes or the Mac;
no cloud spend.

## Topology

```
Mac (192.168.1.19)                                  node-1 (192.168.1.16)                         node-2 (192.168.1.18)
┌──────────────────────────────────────┐            ┌──────────────────────────────────────┐      ┌──────────────────────────┐
│ LaunchAgent com.sandbox.cluster-bridge│  ssh -L   │ Prometheus 127.0.0.1:9095             │      │ node_exporter 127.0.0.1:9100 │
│   13000 -> node-1:3000 (Grafana)      ├───────────►│   scrape 127.0.0.1:9090 sandbox-api  │      │ sandbox-worker 127.0.0.1:9091│
│   15432 -> node-1:5432                │            │   scrape 127.0.0.1:9091 worker       │      └────────────┬─────────────┘
│   18080 -> node-1:8080                │            │   scrape 127.0.0.1:9100 node_exporter│                   │
│   -R 19100/19101 -> Mac local ports   │            │   scrape 127.0.0.1:9187 pg_exporter  │                   │
│ LaunchAgent com.sandbox.node2-metrics │            │   scrape 127.0.0.1:19100/19101 (node-2)│                 │
│   -L 19100 -> node-2:9100             ├────────────┤ Grafana 127.0.0.1:3000               │      │                   │
│   -L 19101 -> node-2:9091             │  ssh -L    │   datasource -> 127.0.0.1:9095        │      │                   │
└──────────────────────────────────────┘            └──────────────────────────────────────┘      └──────────────────────────┘
```

The Wi-Fi AP isolates node-1 from node-2, so node-2 targets are scraped through
two chained SSH forwards on the Mac: node-1's Prometheus dials its own
`127.0.0.1:19100`/`19101`, which the cluster-bridge reverse-forward routes to the
Mac, where the node-2 bridge serves `127.0.0.1:19100`/`19101` from node-2's
loopback-only exporters. If the Mac sleeps or leaves the network, node-2 panels
show `up == 0` until it returns.

Port choices avoid the app's existing listeners: sandbox-api metrics `9090`,
worker metrics `9091`, node_exporter `9100`. Prometheus listens on `9095`, and
Grafana on loopback-only `3000`.

## Files

- `prometheus/prometheus.yml` — scrape jobs (node, sandbox-api, sandbox-worker, postgres).
- `postgres-exporter/queries.yaml` — custom query exposing job counts by status
  (`pg_sandbox_jobs_count{status=...}`) for queue/in-flight panels.
- `grafana/provisioning/` — Prometheus datasource and file-based dashboard provider.
- `grafana/dashboards/sandbox-nodes.json` — CPU/memory/disk/network/uptime, node-1 and node-2.
- `grafana/dashboards/sandbox-jobs.json` — submitted/claimed/finished/failed,
  queue/in-flight, durations, API rate/latency.
- `scripts/install-node-exporter.sh` — idempotent node_exporter container (run on each node).
- `scripts/deploy-monitoring.sh` — node-1 stack install (Prometheus, Grafana,
  postgres_exporter, node_exporter); run as root.
- `mac/*.plist` — reference LaunchAgents for the Mac tunnels.

## Deploy / re-run

Copy the directory to the node and run the scripts:

```bash
# node-1: all exporters + Prometheus + Grafana
scp -r infra/local/monitoring node-1:/tmp/sandbox-monitoring
ssh node-1 'sudo bash /tmp/sandbox-monitoring/scripts/deploy-monitoring.sh /tmp/sandbox-monitoring'

# node-2: node_exporter only
scp infra/local/monitoring/scripts/install-node-exporter.sh node-2:/tmp/install-node-exporter.sh
ssh node-2 'sudo bash /tmp/install-node-exporter.sh'
```

Both scripts use `docker rm -f` + `docker run --restart=unless-stopped`, so they
are safe to re-run and keep the persistent volumes `monitoring-prometheus-data`
and `monitoring-grafana-data`.

Config and credentials land under `/opt/monitoring/` on node-1:

- `/opt/monitoring/grafana.env` (root-only `600`): generated admin password.
- `/opt/monitoring/postgres-exporter.env` (root-only `600`): derived from
  `/etc/sandbox/env`'s `DATABASE_URL`.
- `/opt/monitoring/prometheus/prometheus.yml`, `/opt/monitoring/grafana/...`.

Copy the generated Grafana credentials to the Mac once (never commit them):

```bash
ssh node-1 'sudo cat /opt/monitoring/grafana.env' > ~/sandbox-monitoring.env
chmod 600 ~/sandbox-monitoring.env
```

## Mac bridge

Install the two LaunchAgents (reference copies in `mac/`), then load them:

```bash
cp infra/local/monitoring/mac/com.sandbox.cluster-bridge.plist ~/Library/LaunchAgents/
cp infra/local/monitoring/mac/com.sandbox.node2-metrics-bridge.plist ~/Library/LaunchAgents/
launchctl bootout gui/$(id -u)/com.sandbox.cluster-bridge 2>/dev/null || true
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.sandbox.cluster-bridge.plist
launchctl bootout gui/$(id -u)/com.sandbox.node2-metrics-bridge 2>/dev/null || true
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.sandbox.node2-metrics-bridge.plist
```

Open Grafana at <http://127.0.0.1:13000> (admin + password from
`~/sandbox-monitoring.env`). Dashboards are in the **Sandbox** folder.

The bridge binds the Docker relay on the Mac to `192.168.1.19:15432` so node-2
can reach Postgres on node-1 through the Mac. That is the Mac's LAN IP: change
it in the plist if the Mac's address differs, and note the relay is only
reachable on the home LAN. The API (`18080`) and Grafana (`13000`) forwards bind
to `127.0.0.1` only. LaunchAgent logs go to `/tmp/sandbox-cluster-bridge*.log`
and `/tmp/sandbox-node2-metrics-bridge*.log`.

## Verify without a browser

```bash
curl -fsS http://127.0.0.1:13000/api/health
# prometheus targets via grafana proxy (admin basic auth)
source ~/sandbox-monitoring.env
curl -fsS -u "admin:$GF_SECURITY_ADMIN_PASSWORD" \
  'http://127.0.0.1:13000/api/datasources/proxy/uid/prometheus/api/v1/query?query=up'
curl -fsS -u "admin:$GF_SECURITY_ADMIN_PASSWORD" \
  'http://127.0.0.1:13000/api/search?type=dash-db'
```

## Caveats

- The Mac is part of the scrape path for node-2 while AP client isolation is on;
  node-1's local targets stay unaffected. The durable fix is disabling client
  isolation on the router, then node-1 can scrape node-2 directly.
- The app's API metrics expose submit/claimed/failures but no queue depth or
  in-flight gauge, so those two panels come from Postgres via `postgres_exporter`
  (`jobs.status` counts), not from the API process.
- The JSON API is only bound to `127.0.0.1` on node-1; Grafana and Prometheus
  are loopback-only and reached through the SSH tunnel. Do not expose them on
  the LAN without adding authentication/TLS.
- `sandbox_job_duration_seconds_count` counts every claimed attempt that finished
  (success or failure); use `sandbox_job_failures_total` for the failure split.
