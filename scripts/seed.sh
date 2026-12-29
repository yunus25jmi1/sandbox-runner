#!/usr/bin/env bash
# Seed the operator tenant and API key on ARM-1.
#
# Fails before writing anything unless schema_migrations contains every embedded
# migration (at minimum 001_init and 002_queued_not_started). Cloud-init does not
# run migrations; deploy.sh runs ./migrate on ARM-1 first.
#
# Required env:
#   API_KEY   operator-supplied API key (16-128 printable ASCII); never generated
#             or printed by this script
# Optional env:
#   ARM1_HOST (default arm1), SSH_CONFIG
#   TENANT_NAME (default operator)
set -euo pipefail

export LC_ALL=C

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

: "${API_KEY:?API_KEY is required}"

ARM1_HOST="${ARM1_HOST:-arm1}"
TENANT_NAME="${TENANT_NAME:-operator}"

if [[ ${#API_KEY} -lt 16 || ${#API_KEY} -gt 128 ]]; then
  echo "API_KEY must be 16-128 printable ASCII bytes" >&2
  exit 1
fi
if [[ "$API_KEY" =~ [^[:print:]] ]]; then
  echo "API_KEY must be 16-128 printable ASCII bytes" >&2
  exit 1
fi
if [[ ! "$TENANT_NAME" =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$ ]]; then
  echo "TENANT_NAME must be 1-64 letters, digits, '_' or '-'" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  KEY_HASH="$(printf '%s' "$API_KEY" | sha256sum | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  KEY_HASH="$(printf '%s' "$API_KEY" | shasum -a 256 | awk '{print $1}')"
else
  echo "sha256sum or shasum is required to hash API_KEY" >&2
  exit 1
fi
if [[ ! "$KEY_HASH" =~ ^[0-9a-f]{64}$ ]]; then
  echo "failed to compute sha256(API_KEY)" >&2
  exit 1
fi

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

migration_versions() {
  local file name
  for file in "$REPO_ROOT"/db/migrations/*.sql; do
    [[ -e "$file" ]] || continue
    name="${file##*/}"
    printf '%s\n' "${name%.sql}"
  done | sort
}

applied="$(remote "$ARM1_HOST" bash -s <<'EOF'
set -eu
sudo -u postgres psql -d sandbox -Atq -v ON_ERROR_STOP=1 \
  -c 'select version from schema_migrations order by version'
EOF
)" || {
  echo "seed aborted: could not read schema_migrations on $ARM1_HOST" >&2
  echo "cloud-init does not migrate; run migrations first (scripts/deploy.sh runs ./migrate on ARM-1)" >&2
  exit 1
}

missing=""
while IFS= read -r version; do
  if ! printf '%s\n' "$applied" | grep -Fxq -- "$version"; then
    missing="${missing:+$missing }$version"
  fi
done < <(migration_versions)

if [[ -n "$missing" ]]; then
  echo "seed aborted: schema_migrations is missing: $missing" >&2
  echo "cloud-init does not migrate; run migrations first (scripts/deploy.sh runs ./migrate on ARM-1)" >&2
  exit 1
fi

echo "==> seed tenant '$TENANT_NAME' and API key hash on $ARM1_HOST"
remote "$ARM1_HOST" bash -s -- "$TENANT_NAME" "$KEY_HASH" <<'EOF'
set -eu
tenant_name="$1"
key_hash="$2"
sudo -u postgres psql -d sandbox -v ON_ERROR_STOP=1 -X \
  -v tenant_name="$tenant_name" -v key_hash="$key_hash" <<'SQL'
BEGIN;
INSERT INTO tenants (name)
VALUES (:'tenant_name')
ON CONFLICT (name) DO NOTHING;

INSERT INTO api_keys (key_hash, tenant_id, label)
SELECT decode(:'key_hash', 'hex'), id, :'tenant_name'
FROM tenants
WHERE name = :'tenant_name'
ON CONFLICT (key_hash) DO NOTHING;
COMMIT;
SQL
EOF

echo "seed complete on $ARM1_HOST (tenant '$TENANT_NAME'; API_KEY was not printed)"
