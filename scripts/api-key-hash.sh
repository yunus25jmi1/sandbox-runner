#!/usr/bin/env bash
# Print the SHA-256 hex hash of an operator-supplied API key without echoing
# the key. The hash matches what scripts/seed.sh expects and the api_key_hash
# terraform variable.
#
# Supply the key one of three ways:
#   read -rsp 'API_KEY: ' API_KEY; echo; export API_KEY; scripts/api-key-hash.sh
#   scripts/api-key-hash.sh                    # prompts on a terminal, no echo
#   printf '%s\n' "$API_KEY" | scripts/api-key-hash.sh
set -euo pipefail
export LC_ALL=C

if [[ -z "${API_KEY:-}" ]]; then
  if [[ -t 0 ]]; then
    read -rsp 'API_KEY: ' API_KEY || true
    echo >&2
  else
    IFS= read -r API_KEY || true
  fi
fi

if [[ -z "${API_KEY:-}" ]]; then
  echo "API_KEY is empty" >&2
  exit 1
fi
if [[ ${#API_KEY} -lt 16 || ${#API_KEY} -gt 128 ]]; then
  echo "API_KEY must be 16-128 printable ASCII bytes" >&2
  exit 1
fi
if [[ "$API_KEY" =~ [^[:print:]] ]]; then
  echo "API_KEY must be 16-128 printable ASCII bytes" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  printf '%s' "$API_KEY" | sha256sum | awk '{print $1}'
elif command -v shasum >/dev/null 2>&1; then
  printf '%s' "$API_KEY" | shasum -a 256 | awk '{print $1}'
else
  echo "sha256sum or shasum is required to hash API_KEY" >&2
  exit 1
fi
