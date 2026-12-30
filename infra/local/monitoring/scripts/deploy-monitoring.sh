#!/usr/bin/env bash
# Deploy the self-contained Prometheus + Grafana + exporters stack on node-1.
# Run as root from a checkout (or staged copy) of infra/local/monitoring:
#   sudo bash scripts/deploy-monitoring.sh [source-dir]
# Idempotent: re-running syncs config and recreates containers; persistent
# volumes (monitoring-prometheus-data, monitoring-grafana-data) are kept.
set -euo pipefail

SRC="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
DEST="${MONITORING_DIR:-/opt/monitoring}"

PROM_IMAGE="${PROM_IMAGE:-prom/prometheus:v3.2.1@sha256:6927e0919a144aa7616fd0137d4816816d42f6b816de3af269ab065250859a62}"
GRAFANA_IMAGE="${GRAFANA_IMAGE:-grafana/grafana:11.5.2@sha256:8b37a2f028f164ce7b9889e1765b9d6ee23fec80f871d156fbf436d6198d32b7}"
PG_EXPORTER_IMAGE="${PG_EXPORTER_IMAGE:-quay.io/prometheuscommunity/postgres-exporter:v0.17.1@sha256:38606faa38c54787525fb0ff2fd6b41b4cfb75d455c1df294927c5f611699b17}"
NODE_EXPORTER_IMAGE="${NODE_EXPORTER_IMAGE:-prom/node-exporter:v1.8.2@sha256:4032c6d5bfd752342c3e631c2f1de93ba6b86c41db6b167b9a35372c139e7706}"

if [[ "$(id -u)" -ne 0 ]]; then
  echo "run as root (sudo)" >&2
  exit 1
fi

if [[ ! -f "$SRC/prometheus/prometheus.yml" ]]; then
  echo "source dir $SRC does not look like infra/local/monitoring" >&2
  exit 1
fi

install -d -m 755 "$DEST" "$DEST/prometheus" "$DEST/grafana/provisioning/datasources" \
  "$DEST/grafana/provisioning/dashboards" "$DEST/grafana/dashboards" \
  "$DEST/postgres-exporter" "$DEST/scripts"

install -m 644 "$SRC/prometheus/prometheus.yml" "$DEST/prometheus/prometheus.yml"
install -m 644 "$SRC/postgres-exporter/queries.yaml" "$DEST/postgres-exporter/queries.yaml"
install -m 644 "$SRC/grafana/provisioning/datasources/datasources.yml" \
  "$DEST/grafana/provisioning/datasources/datasources.yml"
install -m 644 "$SRC/grafana/provisioning/dashboards/dashboards.yml" \
  "$DEST/grafana/provisioning/dashboards/dashboards.yml"
install -m 644 "$SRC"/grafana/dashboards/*.json "$DEST/grafana/dashboards/"
install -m 755 "$SRC/scripts/install-node-exporter.sh" "$DEST/scripts/install-node-exporter.sh"

# Grafana admin credentials: generated once, stored root-only, never committed.
if [[ ! -f "$DEST/grafana.env" ]]; then
  if command -v openssl >/dev/null 2>&1; then
    password="$(openssl rand -hex 16)"
  else
    password="$(head -c 64 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-32)"
  fi
  umask 077
  cat >"$DEST/grafana.env" <<EOF
GF_SECURITY_ADMIN_USER=admin
GF_SECURITY_ADMIN_PASSWORD=$password
GF_SERVER_HTTP_ADDR=127.0.0.1
GF_SERVER_HTTP_PORT=3000
GF_SERVER_ROOT_URL=http://127.0.0.1:13000/
GF_USERS_ALLOW_SIGN_UP=false
GF_ANALYTICS_REPORTING_ENABLED=false
GF_ANALYTICS_CHECK_FOR_UPDATES=false
GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false
EOF
  chmod 600 "$DEST/grafana.env"
  echo "generated $DEST/grafana.env (root-only)"
fi

# postgres_exporter datasource comes from the app's existing node-1 env file;
# regenerate on every deploy so a rotated DATABASE_URL is picked up.
db_url=""
if [[ -f /etc/sandbox/env ]]; then
  db_url="$(grep -m1 '^DATABASE_URL=' /etc/sandbox/env | cut -d= -f2- || true)"
fi
if [[ -z "$db_url" ]]; then
  echo "could not read DATABASE_URL from /etc/sandbox/env" >&2
  exit 1
fi
umask 077
printf 'DATA_SOURCE_NAME=%s\n' "$db_url" >"$DEST/postgres-exporter.env"
chmod 600 "$DEST/postgres-exporter.env"
echo "generated $DEST/postgres-exporter.env (root-only)"

for image in "$PROM_IMAGE" "$GRAFANA_IMAGE" "$PG_EXPORTER_IMAGE" "$NODE_EXPORTER_IMAGE"; do
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    docker pull "$image" >/dev/null
  fi
done

# node_exporter for node-1 itself.
NODE_EXPORTER_IMAGE="$NODE_EXPORTER_IMAGE" bash "$DEST/scripts/install-node-exporter.sh"

# postgres_exporter: status counts for queue/in-flight panels.
docker rm -f monitoring-postgres-exporter >/dev/null 2>&1 || true
docker run -d \
  --name monitoring-postgres-exporter \
  --restart=unless-stopped \
  --net=host \
  --env-file "$DEST/postgres-exporter.env" \
  -v "$DEST/postgres-exporter/queries.yaml:/etc/postgres-exporter/queries.yaml:ro" \
  "$PG_EXPORTER_IMAGE" \
  --extend.query-path=/etc/postgres-exporter/queries.yaml \
  --web.listen-address=127.0.0.1:9187 \
  >/dev/null

# Prometheus: host network so it can scrape the loopback-bound app metrics
# (api :9090, workers :9091, node_exporter :9100) and the node-2 tunnel ports
# (:19100, :19101) injected by the Mac bridge LaunchAgents.
docker volume create monitoring-prometheus-data >/dev/null
docker rm -f monitoring-prometheus >/dev/null 2>&1 || true
docker run -d \
  --name monitoring-prometheus \
  --restart=unless-stopped \
  --net=host \
  -v "$DEST/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro" \
  -v monitoring-prometheus-data:/prometheus \
  "$PROM_IMAGE" \
  --config.file=/etc/prometheus/prometheus.yml \
  --storage.tsdb.path=/prometheus \
  --storage.tsdb.retention.time=15d \
  --web.listen-address=127.0.0.1:9095 \
  >/dev/null

# Grafana: loopback-only :3000; the Mac opens it through the 13000 bridge forward.
docker volume create monitoring-grafana-data >/dev/null
docker rm -f monitoring-grafana >/dev/null 2>&1 || true
docker run -d \
  --name monitoring-grafana \
  --restart=unless-stopped \
  --net=host \
  --env-file "$DEST/grafana.env" \
  -v "$DEST/grafana/provisioning:/etc/grafana/provisioning:ro" \
  -v "$DEST/grafana/dashboards:/var/lib/grafana/dashboards:ro" \
  -v monitoring-grafana-data:/var/lib/grafana \
  "$GRAFANA_IMAGE" \
  >/dev/null

wait_for() {
  local name="$1" url="$2" tries="${3:-60}"
  for _ in $(seq 1 "$tries"); do
    if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
      echo "$name ready"
      return 0
    fi
    sleep 1
  done
  echo "$name failed to become ready at $url" >&2
  return 1
}

wait_for "prometheus" "http://127.0.0.1:9095/-/ready"
wait_for "postgres_exporter" "http://127.0.0.1:9187/metrics"
# Grafana's first boot downloads bundled apps; allow a few minutes.
wait_for "grafana" "http://127.0.0.1:3000/api/health" 180

echo "monitoring stack up on node-1 (prometheus :9095, grafana :3000, node_exporter :9100, postgres_exporter :9187)"
