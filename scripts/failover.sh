#!/usr/bin/env bash
# Cross-VM SIGKILL failover proof.
#
# ARM-1's worker is stopped so only ARM-2 can claim attempt 1. ARM-2 is masked
# (never --now) and then SIGKILLed. The masked unit cannot restart, so ARM-1 is
# started and must complete attempt 2. ARM-2's attempt-1 container stays
# orphaned until ARM-2 is unmasked, started, and its startup sweep reaps it.
#
# Required env:
#   API_URL   base URL of the load balancer, for example https://sandbox.example.com
#   API_KEY   operator API key (never printed)
#   IMAGE     digest-pinned alpine image, for example alpine@sha256:...
# Optional env:
#   ARM1_HOST (default arm1), ARM2_HOST (default arm2), SSH_CONFIG
#   JOB_SLEEP (default 30)
#   ARM1_WORKER_ID, ARM2_WORKER_ID (explicit WORKER_ID values if set in the unit env)
#   LEASE_TTL, RECLAIM_INTERVAL, SWEEP_INTERVAL (Go durations; default 60s/20s/60s)
set -euo pipefail

: "${API_URL:?API_URL is required}"
: "${API_KEY:?API_KEY is required}"
: "${IMAGE:?IMAGE is required}"

ARM1_HOST="${ARM1_HOST:-arm1}"
ARM2_HOST="${ARM2_HOST:-arm2}"
JOB_SLEEP="${JOB_SLEEP:-30}"

LEASE_TTL="${LEASE_TTL:-60s}"
RECLAIM_INTERVAL="${RECLAIM_INTERVAL:-20s}"
SWEEP_INTERVAL="${SWEEP_INTERVAL:-60s}"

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

duration_seconds() {
  local d="$1"
  d="${d%s}"
  d="${d%m}"
  if [[ ! "$d" =~ ^[0-9]+$ ]]; then
    echo "unsupported duration: $1" >&2
    exit 1
  fi
  printf '%s' "$d"
}

poll_ceiling=$(( $(duration_seconds "$LEASE_TTL") + $(duration_seconds "$RECLAIM_INTERVAL") + $(duration_seconds "$SWEEP_INTERVAL") + 30 ))

ARM2_MASKED=0
# shellcheck disable=SC2317 # invoked by the EXIT trap
cleanup() {
  if [[ "$ARM2_MASKED" == "1" ]]; then
    echo "cleanup: unmasking and starting ARM-2 worker" >&2
    remote "$ARM2_HOST" "sudo systemctl unmask sandbox-worker; sudo systemctl start sandbox-worker" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

job_row() {
  local sql
  sql="SELECT status, attempts, coalesce(exit_code::text,''), coalesce(worker_id,'') FROM jobs WHERE id='$JOB_ID'"
  remote "$ARM1_HOST" bash -s <<EOF
set -eu
sudo -u postgres psql -d sandbox -tAc "$sql"
EOF
}

arm2_state() {
  remote "$ARM2_HOST" "systemctl is-enabled sandbox-worker 2>/dev/null || true; systemctl is-active sandbox-worker 2>/dev/null || true" | tr '\n' ' '
}

arm2_container_count() {
  local out
  out="$(remote "$ARM2_HOST" bash -s <<EOF
set -eu
sudo docker ps -aq --filter 'label=app=sandbox-runner' --filter 'label=sandbox.job_id=$JOB_ID' --filter 'label=sandbox.attempt=1'
EOF
)"
  if [[ -z "$out" ]]; then
    printf '0'
  else
    printf '%s\n' "$out" | wc -l | tr -d ' '
  fi
}

sandbox_container_count() {
  local host="$1" out
  out="$(remote "$host" "sudo docker ps -aq --filter 'label=app=sandbox-runner'" || true)"
  if [[ -z "$out" ]]; then
    printf '0'
  else
    printf '%s\n' "$out" | wc -l | tr -d ' '
  fi
}

assert_arm2_frozen() {
  local state token masked=0 active=0
  state="$(arm2_state)"
  for token in $state; do
    if [[ "$token" == "masked" ]]; then masked=1; fi
    if [[ "$token" == "active" ]]; then active=1; fi
  done
  if [[ "$masked" != "1" ]]; then
    echo "ARM-2 worker is not masked: $state" >&2
    exit 1
  fi
  if [[ "$active" != "0" ]]; then
    echo "ARM-2 worker is still active: $state" >&2
    exit 1
  fi
}

# 1. Stop ARM-1's worker so it cannot claim attempt 1.
echo "==> stop ARM-1 worker"
remote "$ARM1_HOST" "sudo systemctl stop sandbox-worker"

# 2. Submit the long job through the LB.
echo "==> submit long job through the LB"
body="$(printf '{"image":"%s","argv":["sh","-c","sleep %s"],"timeout_seconds":120,"max_attempts":2}' "$IMAGE" "$JOB_SLEEP")"
idem="failover-$(date +%s)-$$"
key="${API_KEY//\\/\\\\}"
key="${key//\"/\\\"}"
resp="$(curl -fsS -X POST "$API_URL/v1/jobs" \
  --config - \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: $idem" \
  -d "$body" <<EOF
header = "Authorization: Bearer $key"
EOF
)"
JOB_ID="$(printf '%s' "$resp" | sed -n 's/.*"id":"\([0-9a-f-]\{36\}\)".*/\1/p')"
if [[ ! "$JOB_ID" =~ ^[0-9a-f-]{36}$ ]]; then
  echo "could not read job id from response" >&2
  exit 1
fi
echo "job $JOB_ID submitted"

host1="$(remote "$ARM1_HOST" hostname)"
host2="$(remote "$ARM2_HOST" hostname)"
if [[ -n "${ARM2_WORKER_ID:-}" ]]; then
  expect2="$ARM2_WORKER_ID"
else
  expect2="$host2:"
fi
if [[ -n "${ARM1_WORKER_ID:-}" ]]; then
  expect1="$ARM1_WORKER_ID"
else
  expect1="$host1:"
fi

# 3. Poll until ARM-2 reaches running at attempts=1.
echo "==> wait for ARM-2 to claim attempt 1"
deadline=$(( SECONDS + 60 ))
attempt1_worker=""
while (( SECONDS < deadline )); do
  row="$(job_row)"
  IFS='|' read -r status attempts exit_code worker_id <<< "$row"
  if [[ "$status" == "running" && "$attempts" == "1" ]]; then
    attempt1_worker="$worker_id"
    break
  fi
  sleep 1
done
if [[ -z "$attempt1_worker" ]]; then
  echo "job did not reach running at attempts=1" >&2
  exit 1
fi
if [[ "$attempt1_worker" != "$expect2"* ]]; then
  echo "attempt-1 worker_id '$attempt1_worker' does not identify ARM-2 ('$expect2' prefix)" >&2
  exit 1
fi
echo "attempt 1 running on ARM-2: worker_id=$attempt1_worker"

# 4. Mask ARM-2 while active, then SIGKILL it.
echo "==> mask and SIGKILL ARM-2 worker"
remote "$ARM2_HOST" "sudo systemctl mask sandbox-worker"
ARM2_MASKED=1
enabled="$(remote "$ARM2_HOST" "systemctl is-enabled sandbox-worker" || true)"
if [[ "$enabled" != "masked" ]]; then
  echo "ARM-2 unit did not report masked: $enabled" >&2
  exit 1
fi
remote "$ARM2_HOST" "sudo systemctl kill -s SIGKILL sandbox-worker"
assert_arm2_frozen
if [[ "$(arm2_container_count)" == "0" ]]; then
  echo "attempt-1 container is missing on ARM-2" >&2
  exit 1
fi
row="$(job_row)"
IFS='|' read -r status attempts exit_code worker_id <<< "$row"
if [[ "$status" != "running" || "$attempts" != "1" ]]; then
  echo "job changed during ARM-2 kill: $row" >&2
  exit 1
fi
echo "ARM-2 killed: unit=$(arm2_state) attempt-1 container present, job running attempts=1"

# 5. Start ARM-1's worker.
echo "==> start ARM-1 worker"
remote "$ARM1_HOST" "sudo systemctl start sandbox-worker"

# 6. Poll until ARM-1 completes attempt 2.
echo "==> wait for ARM-1 to complete attempt 2"
deadline=$(( SECONDS + 120 ))
attempt2_worker=""
final_exit=""
while (( SECONDS < deadline )); do
  assert_arm2_frozen
  row="$(job_row)"
  IFS='|' read -r status attempts exit_code worker_id <<< "$row"
  if [[ "$status" == "succeeded" && "$attempts" == "2" && "$exit_code" == "0" ]]; then
    attempt2_worker="$worker_id"
    final_exit="$exit_code"
    break
  fi
  sleep 1
done
if [[ -z "$attempt2_worker" ]]; then
  echo "job did not succeed at attempts=2" >&2
  exit 1
fi
if [[ "$attempt2_worker" != "$expect1"* ]]; then
  echo "attempt-2 worker_id '$attempt2_worker' does not identify ARM-1 ('$expect1' prefix)" >&2
  exit 1
fi
if [[ "$attempt2_worker" == "$attempt1_worker" ]]; then
  echo "attempt-2 worker_id equals attempt-1 worker_id" >&2
  exit 1
fi
echo "attempt 2 succeeded on ARM-1: worker_id=$attempt2_worker exit_code=$final_exit (ARM-2 was $(arm2_state))"

# 7. Before unmasking, the attempt-1 orphan must still be on ARM-2 and it must
#    be on the gVisor runtime path.
if [[ "$(arm2_container_count)" == "0" ]]; then
  echo "attempt-1 orphan vanished from ARM-2 before unmask" >&2
  exit 1
fi
orphan_runtime="$(remote "$ARM2_HOST" bash -s <<EOF
set -eu
cid="\$(sudo docker ps -aq --filter 'label=app=sandbox-runner' --filter 'label=sandbox.job_id=$JOB_ID' --filter 'label=sandbox.attempt=1' | head -n 1)"
[ -n "\$cid" ]
sudo docker inspect --format '{{.HostConfig.Runtime}}' "\$cid"
EOF
)"
if [[ "$orphan_runtime" != "runsc" ]]; then
  echo "attempt-1 orphan on ARM-2 runs under '$orphan_runtime', want runsc" >&2
  exit 1
fi
echo "attempt-1 orphan still present on ARM-2 (runtime=$orphan_runtime) before unmask"

# 8. Unmask and start ARM-2; both daemons must end with zero containers.
echo "==> unmask and start ARM-2 worker"
remote "$ARM2_HOST" "sudo systemctl unmask sandbox-worker && sudo systemctl start sandbox-worker"
ARM2_MASKED=0
deadline=$(( SECONDS + poll_ceiling ))
while (( SECONDS < deadline )); do
  if [[ "$(sandbox_container_count "$ARM1_HOST")" == "0" && "$(sandbox_container_count "$ARM2_HOST")" == "0" ]]; then
    echo "no sandbox containers remain on ARM-1 or ARM-2"
    echo "failover proof passed: job=$JOB_ID attempt1=$attempt1_worker attempt2=$attempt2_worker"
    exit 0
  fi
  sleep 1
done
echo "sandbox containers remain: ARM-1=$(sandbox_container_count "$ARM1_HOST") ARM-2=$(sandbox_container_count "$ARM2_HOST")" >&2
exit 1
