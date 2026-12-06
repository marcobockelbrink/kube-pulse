#!/usr/bin/env bash
# Signiert die Zertifikatsanfrage (CSR) eines Geräts mit der Client-CA.
# Das Gerät erzeugt Schlüssel + CSR selbst (EC P-256, Schlüssel verlässt das
# Gerät nie). Das Zertifikat gilt 30 Tage, nur für clientAuth, und trägt die
# Identität der Person als URI-SAN kubepulse://<issuer>/<sub>.
#
#   hack/sign-client-csr.sh <device.csr> <issuer-name> <sub> <client-ca.crt> <client-ca.key> [out.crt]
#
# issuer-name = Kurzname aus issuers.yaml (z. B. keycloak), sub = "sub"-Claim
# der Person im IdP (nicht der Benutzername!).
set -euo pipefail
umask 077

if [ $# -lt 5 ]; then
  sed -n '2,12p' "$0"; exit 2
fi
csr=$1 issuer=$2 sub=$3 ca_crt=$4 ca_key=$5 out=${6:-device.crt}

# gleiche Allowlist wie im Agenten (internal/auth/issuers.go)
if ! [[ "$issuer" =~ ^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$ ]]; then
  echo "issuer-name ungültig (erlaubt: a-z 0-9 . _ -)" >&2; exit 2
fi
[ -n "$sub" ] || { echo "sub fehlt" >&2; exit 2; }

# Schlüsseltyp der CSR prüfen: nur EC P-256
csr_text=$(openssl req -in "$csr" -noout -text)
if ! grep -q 'ASN1 OID: prime256v1' <<<"$csr_text"; then
  echo "CSR muss einen EC-P-256-Schlüssel enthalten" >&2; exit 1
fi
openssl req -in "$csr" -noout -verify >/dev/null

# sub URL-escapen (RFC 3986, unreserved bleibt)
esc_sub=$(python3 -I -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$sub")

ext=$(mktemp)
trap 'rm -f "$ext"' EXIT
cat > "$ext" <<EXT
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = clientAuth
subjectAltName = URI:kubepulse://${issuer}/${esc_sub}
EXT

openssl x509 -req -in "$csr" -CA "$ca_crt" -CAkey "$ca_key" -CAcreateserial \
  -days 30 -sha256 -extfile "$ext" -out "$out"
echo "Zertifikat geschrieben: $out (gültig 30 Tage, Identität kubepulse://${issuer}/${esc_sub})"
