#!/usr/bin/env bash
# Generate a self-signed placeholder TLS certificate and private key for the
# first `make tf-apply`. The LB public IP (and therefore lb_url) only exists
# after apply, so the real certificate is issued for that hostname and applied
# in a second pass. This script never prints key material.
#
# Usage: scripts/gen-self-signed-cert.sh [--dir DIR] [--hostname HOST]
# Defaults: --dir infra/oci/tls --hostname sandbox.invalid
# Writes:   DIR/cert.pem and DIR/key.pem (both gitignored via *.pem)
set -euo pipefail
umask 077

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="$REPO_ROOT/infra/oci/tls"
HOSTNAME="sandbox.invalid"

usage() {
  cat <<'EOF'
Usage: scripts/gen-self-signed-cert.sh [--dir DIR] [--hostname HOST]

Writes a self-signed cert.pem and key.pem into DIR for cert_pem/cert_key_pem in
infra/oci/terraform.tfvars. Defaults: --dir infra/oci/tls --hostname sandbox.invalid
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dir)
      if [[ $# -lt 2 ]]; then
        echo "--dir requires a value" >&2
        exit 2
      fi
      OUT_DIR="$2"
      shift 2
      ;;
    --hostname)
      if [[ $# -lt 2 ]]; then
        echo "--hostname requires a value" >&2
        exit 2
      fi
      HOSTNAME="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if ! command -v openssl >/dev/null 2>&1; then
  echo "openssl is required" >&2
  exit 1
fi

if [[ ! "$HOSTNAME" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ ]]; then
  echo "hostname must contain only ASCII letters, digits, '.' and '-'" >&2
  exit 1
fi

mkdir -p "$OUT_DIR"
chmod 700 "$OUT_DIR"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

openssl req -x509 -newkey rsa:2048 -sha256 -days 30 -nodes \
  -keyout "$TMP_DIR/key.pem" -out "$TMP_DIR/cert.pem" \
  -subj "/CN=$HOSTNAME" \
  -addext "subjectAltName=DNS:$HOSTNAME" \
  -addext "basicConstraints=critical,CA:FALSE" \
  -addext "keyUsage=critical,digitalSignature,keyEncipherment" \
  -addext "extendedKeyUsage=serverAuth" >/dev/null

mv "$TMP_DIR/key.pem" "$OUT_DIR/key.pem"
mv "$TMP_DIR/cert.pem" "$OUT_DIR/cert.pem"
chmod 600 "$OUT_DIR/key.pem"
chmod 644 "$OUT_DIR/cert.pem"

echo "placeholder certificate: $OUT_DIR/cert.pem"
echo "placeholder private key: $OUT_DIR/key.pem"
echo "paste their contents into cert_pem and cert_key_pem in infra/oci/terraform.tfvars, apply, read 'terraform output lb_url', then issue a certificate for that hostname and re-apply"
