#!/usr/bin/env bash
# Install/refresh node_exporter as a host-networked Docker container on one node.
# Idempotent: re-running replaces the container (no persistent state is lost).
set -euo pipefail

IMAGE="${NODE_EXPORTER_IMAGE:-prom/node-exporter:v1.8.2@sha256:4032c6d5bfd752342c3e631c2f1de93ba6b86c41db6b167b9a35372c139e7706}"
CONTAINER="${NODE_EXPORTER_CONTAINER:-monitoring-node-exporter}"
LISTEN_ADDR="${NODE_EXPORTER_LISTEN_ADDR:-127.0.0.1:9100}"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker is required on this node" >&2
  exit 1
fi

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  docker pull "$IMAGE"
fi

docker rm -f "$CONTAINER" >/dev/null 2>&1 || true

docker run -d \
  --name "$CONTAINER" \
  --restart=unless-stopped \
  --net=host \
  --pid=host \
  -v /:/host:ro,rslave \
  "$IMAGE" \
  --path.rootfs=/host \
  --web.listen-address="$LISTEN_ADDR" \
  --collector.filesystem.mount-points-exclude='^/(dev|proc|sys|run|var/lib/docker/.+|var/lib/containerd/.+)($|/)' \
  --collector.filesystem.fs-types-exclude='^(autofs|binfmt_misc|cgroup|configfs|debugfs|devpts|devtmpfs|fusectl|hugetlbfs|iso9660|mqueue|nsfs|overlay|proc|procfs|pstore|rpc_pipefs|securityfs|selinuxfs|squashfs|sysfs|tracefs)$' \
  >/dev/null

for _ in $(seq 1 20); do
  if curl -fsS "http://$LISTEN_ADDR/metrics" >/dev/null 2>&1; then
    echo "node_exporter ready on $LISTEN_ADDR ($CONTAINER)"
    exit 0
  fi
  sleep 0.5
done

echo "node_exporter failed to become ready on $LISTEN_ADDR" >&2
docker logs "$CONTAINER" >&2 || true
exit 1
