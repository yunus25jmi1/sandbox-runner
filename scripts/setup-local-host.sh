#!/usr/bin/env bash
# Prepare an Ubuntu Server (24.04) or Debian host, x86_64 or aarch64, to run
# sandbox-runner workers and the local stack: Docker Engine (docker.io), the
# pinned gVisor runsc runtime 20260817.0, and the pinned alpine test image.
#
# Idempotent. Run as root or with sudo; a non-root invocation re-executes
# itself via sudo. Never prints secrets.
set -euo pipefail

RUNSC_VERSION="20260817.0"
RUNSC_BASE="https://storage.googleapis.com/gvisor/releases/release/${RUNSC_VERSION}"
# Pinned SHA-512 digests of the official runsc ${RUNSC_VERSION} release
# binaries, so the checksum is not trusted solely from the same origin as the
# binary. Update these together with RUNSC_VERSION.
RUNSC_SHA512_X86_64="84936438d583ec976800f464e75a83e1515f0890b451b9b4db219c4472b54ca9b106a6772ee683f1e64cce2128871d7637b14d800591f8451b8137f6c39fb2ef"
RUNSC_SHA512_AARCH64="6394fd161a4af0dc9a2c29f75c3016d05275a55744f124e12023fa7666a9f161c68d6ce3803ad49205c6a7b5bee0ad2ccf48edff340db344fdafec678c788aa4"
ALPINE_IMAGE="alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc"

log() {
  printf '==> %s\n' "$*"
}

fail() {
  printf 'setup-local-host: %s\n' "$*" >&2
  exit 1
}

if [[ "${EUID}" -ne 0 ]]; then
  if ! command -v sudo >/dev/null 2>&1; then
    fail "root or sudo is required"
  fi
  exec sudo -- bash "$0" "$@"
fi

if [[ ! -r /etc/os-release ]]; then
  fail "/etc/os-release not found; Ubuntu or Debian required"
fi
# shellcheck source=/dev/null
. /etc/os-release
case "${ID:-}" in
  ubuntu | debian) ;;
  *) fail "unsupported distribution '${ID:-unknown}'; Ubuntu (24.04) or Debian required" ;;
esac

case "$(uname -m)" in
  x86_64)
    ARCH="x86_64"
    RUNSC_SHA512="$RUNSC_SHA512_X86_64"
    ;;
  aarch64 | arm64)
    ARCH="aarch64"
    RUNSC_SHA512="$RUNSC_SHA512_AARCH64"
    ;;
  *) fail "unsupported architecture $(uname -m); x86_64 or aarch64 required" ;;
esac

export DEBIAN_FRONTEND=noninteractive

if command -v docker >/dev/null 2>&1; then
  log "docker already installed: $(docker --version)"
else
  log "installing docker.io via apt"
  apt-get update
  apt-get install -y --no-install-recommends docker.io ca-certificates curl
fi

if ! command -v curl >/dev/null 2>&1; then
  log "installing curl via apt"
  apt-get update
  apt-get install -y --no-install-recommends ca-certificates curl
fi

log "enabling and starting docker"
systemctl enable --now docker

TARGET_USER="${SUDO_USER:-}"
if [[ -n "$TARGET_USER" && "$TARGET_USER" != "root" ]] && id "$TARGET_USER" >/dev/null 2>&1; then
  if id -nG "$TARGET_USER" | grep -qw docker; then
    log "user ${TARGET_USER} already in docker group"
  else
    usermod -aG docker "$TARGET_USER"
    log "added user ${TARGET_USER} to docker group (log out and back in to take effect)"
  fi
fi

if [[ -x /usr/local/bin/runsc ]] &&
  /usr/local/bin/runsc --version 2>/dev/null | grep -q "release-${RUNSC_VERSION}"; then
  log "gVisor runsc ${RUNSC_VERSION} already installed"
else
  log "installing gVisor runsc ${RUNSC_VERSION} (${ARCH})"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL "${RUNSC_BASE}/${ARCH}/runsc" -o "$tmp/runsc"
  printf '%s  %s\n' "$RUNSC_SHA512" "$tmp/runsc" | sha512sum -c -
  install -m 0755 -o root -g root "$tmp/runsc" /usr/local/bin/runsc
fi

if ! docker info --format '{{json .Runtimes}}' 2>/dev/null | grep -q '"runsc"'; then
  log "registering runsc runtime and restarting docker"
  /usr/local/bin/runsc install
  systemctl restart docker
fi

if ! docker info --format '{{json .Runtimes}}' | grep -q '"runsc"'; then
  fail "runsc runtime is not registered with docker"
fi
log "docker runtimes: $(docker info --format '{{json .Runtimes}}')"

log "pulling pinned alpine image"
docker pull "$ALPINE_IMAGE"
docker image inspect "$ALPINE_IMAGE" >/dev/null

DOCKER_VERSION="$(docker version --format '{{.Server.Version}}')"
log "docker server version: ${DOCKER_VERSION}"

cat <<EOF

Host setup complete.

  docker:  ${DOCKER_VERSION}
  runsc:   /usr/local/bin/runsc (release-${RUNSC_VERSION})
  image:   ${ALPINE_IMAGE}

Next steps (as the docker-group user):
  1. Ensure docker group membership is active (log out and back in if just added).
  2. Export the worker/API environment. Required for the worker:
       DATABASE_URL=postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable
       ALLOWED_IMAGE_PREFIXES=alpine
       WORKER_ID=worker-1
     Optional object storage (log upload; omit or leave S3_ENDPOINT empty to disable):
       S3_ENDPOINT, S3_ACCESS_KEY, S3_SECRET_KEY, S3_BUCKET, S3_REGION, S3_USE_SSL
     See .env.example for the full list. Never commit or paste secrets.
  3. Run migrations:  go run ./cmd/migrate
  4. Start the API:   go run ./cmd/api
  5. Start a worker:  go run ./cmd/worker
EOF
