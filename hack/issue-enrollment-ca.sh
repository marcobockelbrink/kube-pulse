#!/usr/bin/env bash
# Stellt die Zwischen-CA ("Enrollment-CA") für die automatische
# Geräte-Anmeldung aus. Läuft auf dem Rechner, auf dem der Root-CA-Schlüssel
# liegt (offline); in den Cluster kommt nur die Ausgabe enroll-ca.crt/.key.
#
#   hack/issue-enrollment-ca.sh <root.crt> <root.key> <ausgabe-verzeichnis> <issuer-name>...
#
# Grenzen der Zwischen-CA: 90 Tage, pathlen 0, nur clientAuth, darf nur
# Identitäten kubepulse://<issuer-name>/... und Einladungen
# kubepulse-invite://invite/... ausstellen (Name-Constraints).
# Erneuern: etwa alle 60 Tage (Geräte-Zertifikate enden spätestens mit ihr).
set -euo pipefail
umask 077

if [ $# -lt 4 ]; then sed -n '2,12p' "$0"; exit 2; fi
root_crt=$1 root_key=$2 out=$3; shift 3

# "invite" ist immer dabei: Host der Einladungs-Zertifikate, als Issuer-Name gesperrt.
constraints="permitted;URI:invite"
for issuer in "$@"; do
  if ! [[ "$issuer" =~ ^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$ ]]; then
    echo "issuer-name ungültig: $issuer (erlaubt: a-z 0-9 . _ -)" >&2; exit 2
  fi
  if [ "$issuer" = "invite" ]; then
    echo "issuer-name invite ist reserviert (Einladungen)" >&2; exit 2
  fi
  constraints="$constraints,permitted;URI:${issuer}"
done

mkdir -p "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
openssl ecparam -name prime256v1 -genkey -noout -out "$out/enroll-ca.key"
openssl req -new -key "$out/enroll-ca.key" -subj "/CN=kube-pulse enrollment CA $(date +%Y-%m-%d)" -out "$tmp/ca.csr"
cat > "$tmp/ext" <<EXT
basicConstraints = critical, CA:TRUE, pathlen:0
keyUsage = critical, keyCertSign
extendedKeyUsage = clientAuth
nameConstraints = critical, ${constraints}
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
EXT
openssl x509 -req -in "$tmp/ca.csr" -CA "$root_crt" -CAkey "$root_key" -CAcreateserial \
  -CAserial "$tmp/root.srl" -days 90 -sha256 -extfile "$tmp/ext" -out "$out/enroll-ca.crt"
echo "Zwischen-CA: $out/enroll-ca.crt (+ .key), gültig 90 Tage, Issuer: $*"
