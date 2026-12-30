#!/usr/bin/env bash
# Deploy release artifacts to the OCI VMs over Bastion SSH.
#
# Required env:
#   S3_ENDPOINT, S3_ACCESS_KEY, S3_SECRET_KEY
# Optional env:
#   S3_BUCKET (default sandbox-artifacts)
#   MC_ENV_FILE (mode-600 file with the three S3 vars; if unset, a temp file is used)
#   SSH_CONFIG (ssh config with api, arm1, arm2)
#   API_HOST (default api), ARM1_HOST (default arm1), ARM2_HOST (default arm2)
#
# Never prints secrets or PAR URLs. PAR URLs go to mode-600 dist/pars.env
# and only that path is printed.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST="$REPO_ROOT/dist"
S3_BUCKET="${S3_BUCKET:-sandbox-artifacts}"
MC_IMAGE="bitnamilegacy/minio:2025.7.23-debian-12-r5@sha256:6dabb4a2088c9a79908de3bc05f4586c23ad2182c8908e7e3acbf61c1467fb20"
TF_IMAGE="hashicorp/terraform:1.9.8@sha256:18f9986038bbaf02cf49db9c09261c778161c51dcc7fb7e355ae8938459428cd"

API_HOST="${API_HOST:-api}"
ARM1_HOST="${ARM1_HOST:-arm1}"
ARM2_HOST="${ARM2_HOST:-arm2}"

: "${S3_ENDPOINT:?S3_ENDPOINT is required}"
: "${S3_ACCESS_KEY:?S3_ACCESS_KEY is required}"
: "${S3_SECRET_KEY:?S3_SECRET_KEY is required}"

for f in api-linux-amd64 worker-linux-arm64 migrate-linux-arm64 SHA256SUMS; do
  if [[ ! -f "$DIST/$f" ]]; then
    echo "missing $DIST/$f; run make release first" >&2
    exit 1
  fi
done

remote() {
  local host="$1"
  shift
  if [[ -n "${SSH_CONFIG:-}" ]]; then
    # shellcheck disable=SC2029 # the caller passes an already-built remote command
    ssh -F "$SSH_CONFIG" "$host" "$@"
  else
    # shellcheck disable=SC2029 # the caller passes an already-built remote command
    ssh "$host" "$@"
  fi
}

sha_for() {
  awk -v f="$1" '$2 == f { print $1 }' "$DIST/SHA256SUMS"
}

# Docker passes environment variables by name only, so the secret never
# appears on the docker process argv.
export AWS_ACCESS_KEY_ID="$S3_ACCESS_KEY"
export AWS_SECRET_ACCESS_KEY="$S3_SECRET_KEY"

tf_run() {
  docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY \
    -v "$REPO_ROOT/infra/oci:/work" -w /work "$TF_IMAGE" "$@"
}

ENV_FILE=""
cleanup() {
  if [[ -n "$ENV_FILE" ]]; then
    rm -f "$ENV_FILE"
  fi
}
trap cleanup EXIT

if [[ -n "${MC_ENV_FILE:-}" ]]; then
  if [[ ! -f "$MC_ENV_FILE" ]]; then
    echo "MC_ENV_FILE not found" >&2
    exit 1
  fi
  ENV_FILE="$MC_ENV_FILE"
else
  ENV_FILE="$(mktemp)"
  chmod 0600 "$ENV_FILE"
  {
    printf 'S3_ENDPOINT=%s\n' "$S3_ENDPOINT"
    printf 'S3_ACCESS_KEY=%s\n' "$S3_ACCESS_KEY"
    printf 'S3_SECRET_KEY=%s\n' "$S3_SECRET_KEY"
    printf 'S3_BUCKET=%s\n' "$S3_BUCKET"
  } > "$ENV_FILE"
fi

echo "==> upload artifacts to $S3_BUCKET"
docker run --rm --env-file "$ENV_FILE" -v "$DIST:/dist:ro" --entrypoint /bin/sh "$MC_IMAGE" -c '
  set -eu
  mc alias set oci "$S3_ENDPOINT" "$S3_ACCESS_KEY" "$S3_SECRET_KEY" --api s3v4 >/dev/null
  for f in api-linux-amd64 worker-linux-arm64 migrate-linux-arm64 SHA256SUMS; do
    mc cp "/dist/$f" "oci/$S3_BUCKET/$f" >/dev/null
  done
'

echo "==> read object PARs from Terraform state"
tf_run init -backend-config=backend.hcl -input=false -reconfigure >/dev/null
PAR_API="$(tf_run output -raw artifact_par_url_api)"
PAR_WORKER="$(tf_run output -raw artifact_par_url_worker)"
PAR_MIGRATE="$(tf_run output -raw artifact_par_url_migrate)"
PAR_SUMS="$(tf_run output -raw artifact_par_url_sums)"

umask 077
TMP_ENV="$DIST/pars.env.tmp"
{
  printf 'PAR_API_LINUX_AMD64=%s\n' "$PAR_API"
  printf 'PAR_WORKER_LINUX_ARM64=%s\n' "$PAR_WORKER"
  printf 'PAR_MIGRATE_LINUX_ARM64=%s\n' "$PAR_MIGRATE"
  printf 'PAR_SHA256SUMS=%s\n' "$PAR_SUMS"
} > "$TMP_ENV"
chmod 0600 "$TMP_ENV"
mv "$TMP_ENV" "$DIST/pars.env"
echo "PAR URLs written to $DIST/pars.env"

deploy_file() {
  local host="$1" dest="$2" url="$3" hash="$4"
  local qdest qhash
  printf -v qdest '%q' "$dest"
  printf -v qhash '%q' "$hash"
  remote "$host" bash -s <<EOF
set -eu
sudo install -d -m 0755 -o root -g root /opt/sandbox/bin
sudo /usr/local/bin/sandbox-fetch $qdest $qhash <<'PAR'
$url
PAR
EOF
}

install_unit() {
  local host="$1" name="$2"
  remote "$host" "sudo tee /etc/systemd/system/$name >/dev/null" < "$REPO_ROOT/systemd/$name"
  remote "$host" "sudo chown root:root /etc/systemd/system/$name && sudo chmod 0644 /etc/systemd/system/$name"
}

harden_env() {
  local host="$1"
  remote "$host" "sudo chown root:root /etc/sandbox/env && sudo chmod 0600 /etc/sandbox/env"
}

preflight_runsc() {
  local host="$1"
  local runtimes
  if ! runtimes="$(remote "$host" "docker info --format '{{json .Runtimes}}'")"; then
    echo "cannot query Docker runtimes on $host; refusing to restart worker" >&2
    exit 1
  fi
  if [[ "$runtimes" != *'"runsc"'* ]]; then
    echo "runsc runtime missing on $host (runtimes: $runtimes); refusing to restart worker" >&2
    exit 1
  fi
}

HASH_API="$(sha_for api-linux-amd64)"
HASH_WORKER="$(sha_for worker-linux-arm64)"
HASH_MIGRATE="$(sha_for migrate-linux-arm64)"

echo "==> ARM-1: install migrate, run migrations before restarting any worker"
deploy_file "$ARM1_HOST" /opt/sandbox/bin/migrate "$PAR_MIGRATE" "$HASH_MIGRATE"
remote "$ARM1_HOST" bash -s <<'EOF'
set -eu
sudo sh -c 'set -a; . /etc/sandbox/env; set +a; exec /opt/sandbox/bin/migrate'
EOF

echo "==> install binaries and units"
deploy_file "$ARM1_HOST" /opt/sandbox/bin/worker "$PAR_WORKER" "$HASH_WORKER"
deploy_file "$ARM2_HOST" /opt/sandbox/bin/worker "$PAR_WORKER" "$HASH_WORKER"
deploy_file "$API_HOST" /opt/sandbox/bin/api "$PAR_API" "$HASH_API"

install_unit "$ARM1_HOST" sandbox-worker.service
install_unit "$ARM1_HOST" sandbox-reaper.service
install_unit "$ARM1_HOST" sandbox-reaper.timer
install_unit "$ARM2_HOST" sandbox-worker.service
install_unit "$ARM2_HOST" sandbox-reaper.service
install_unit "$ARM2_HOST" sandbox-reaper.timer
install_unit "$API_HOST" sandbox-api.service

harden_env "$ARM1_HOST"
harden_env "$ARM2_HOST"
harden_env "$API_HOST"

echo "==> preflight worker runsc runtime"
preflight_runsc "$ARM1_HOST"
preflight_runsc "$ARM2_HOST"

echo "==> restart services"
remote "$ARM1_HOST" "sudo systemctl daemon-reload && sudo systemctl enable sandbox-worker && sudo systemctl restart sandbox-worker && sudo systemctl enable --now sandbox-reaper.timer"
remote "$ARM2_HOST" "sudo systemctl daemon-reload && sudo systemctl enable sandbox-worker && sudo systemctl restart sandbox-worker && sudo systemctl enable --now sandbox-reaper.timer"
remote "$API_HOST" "sudo systemctl daemon-reload && sudo systemctl enable sandbox-api && sudo systemctl restart sandbox-api"

echo "deploy complete"
