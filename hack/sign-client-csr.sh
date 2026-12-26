#!/usr/bin/env bash
# Signs a device's certificate request (CSR) by hand with the
# intermediate CA (enrollment CA) – for emergencies and development; normally
# the app fetches its certificate itself (EnrollService).
# The device creates key + CSR itself (EC P-256, the key never leaves the
# device). The certificate is valid for 30 days, for clientAuth only, and carries
# the person's identity as the URI SAN kubepulse://<issuer>/<sub>.
#
#   hack/sign-client-csr.sh <device.csr> <issuer-name> <sub> <enroll-ca.crt> <enroll-ca.key> [out.crt]
#
# The output contains the chain (device + intermediate CA). The root CA does not
# sign devices directly; the agent rejects such certificates.
#
# issuer-name = short name from issuers.yaml (e.g. keycloak), sub = "sub" claim
# of the person in the IdP (not the username!).
set -euo pipefail
umask 077

if [ $# -lt 5 ]; then
  sed -n '2,12p' "$0"; exit 2
fi
csr=$1 issuer=$2 sub=$3 ca_crt=$4 ca_key=$5 out=${6:-device.crt}

# same allowlist as in the agent (internal/auth/issuers.go)
if ! [[ "$issuer" =~ ^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$ ]]; then
  echo "issuer-name invalid (allowed: a-z 0-9 . _ -)" >&2; exit 2
fi
[ -n "$sub" ] || { echo "sub is missing" >&2; exit 2; }

# Check the CSR's key type: EC P-256 only
csr_text=$(openssl req -in "$csr" -noout -text)
if ! grep -q 'ASN1 OID: prime256v1' <<<"$csr_text"; then
  echo "CSR must contain an EC P-256 key" >&2; exit 1
fi
openssl req -in "$csr" -noout -verify >/dev/null

# URL-escape sub (RFC 3986, unreserved stays)
esc_sub=$(python3 -I -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$sub")

ext=$(mktemp)
trap 'rm -f "$ext"' EXIT
cat > "$ext" <<EXT
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = clientAuth
subjectAltName = URI:kubepulse://${issuer}/${esc_sub}
EXT

# Only an intermediate CA may sign devices (not the root CA)
ca_text=$(openssl x509 -in "$ca_crt" -noout -text)
if ! grep -q 'CA:TRUE, pathlen:0' <<<"$ca_text"; then
  echo "$ca_crt is not an intermediate CA (CA:TRUE, pathlen:0) – issue devices only through the enrollment CA" >&2; exit 1
fi
if [ "$(openssl x509 -in "$ca_crt" -noout -subject | sed 's/^subject= *//')" = "$(openssl x509 -in "$ca_crt" -noout -issuer | sed 's/^issuer= *//')" ]; then
  echo "$ca_crt is self-signed (root) – issue devices only through the enrollment CA" >&2; exit 1
fi
openssl x509 -req -in "$csr" -CA "$ca_crt" -CAkey "$ca_key" -CAcreateserial \
  -days 30 -sha256 -extfile "$ext" -out "$out"
cat "$ca_crt" >> "$out"
echo "Certificate written: $out (valid for 30 days, identity kubepulse://${issuer}/${esc_sub})"
