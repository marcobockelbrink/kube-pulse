#!/usr/bin/env bash
# Erzeugt Zertifikate für lokale Entwicklung und Tests (nie für Produktion):
#   - Server-CA + Server-Zertifikat für localhost, host.docker.internal (Dev-Keycloak
#     aus dem Cluster) und kube-pulse.kube-pulse.svc
#   - getrennte Client-CA
#   - ein Geräte-Zertifikat für <issuer-name>/<sub> (Default: dev/dev-user)
#
#   hack/dev-certs.sh <zielverzeichnis> [issuer-name] [sub]
#
# Das Zielverzeichnis muss außerhalb des Repos liegen (enthält private Schlüssel).
set -euo pipefail
umask 077

dir=${1:?Zielverzeichnis fehlt}
issuer=${2:-dev}
sub=${3:-dev-user}
repo=$(cd "$(dirname "$0")/.." && pwd)
case "$(cd "$(dirname "$dir")" 2>/dev/null && pwd)/$(basename "$dir")" in
  "$repo"|"$repo"/*) echo "Zielverzeichnis darf nicht im Repo liegen" >&2; exit 2;;
esac
mkdir -p "$dir"; cd "$dir"

ec() { openssl ecparam -name prime256v1 -genkey -noout -out "$1"; }

# Server-CA + Server-Zertifikat
ec server-ca.key
openssl req -x509 -new -key server-ca.key -subj "/CN=kube-pulse dev server CA" -days 30 -out server-ca.crt
ec tls.key
openssl req -new -key tls.key -subj "/CN=kube-pulse" -out tls.csr
printf 'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=DNS:localhost,DNS:host.docker.internal,DNS:kube-pulse.kube-pulse.svc,IP:127.0.0.1\n' > tls.ext
openssl x509 -req -in tls.csr -CA server-ca.crt -CAkey server-ca.key -CAcreateserial -days 30 -sha256 -extfile tls.ext -out tls.crt

# Client-Root-CA (getrennt von der Server-CA) + Zwischen-CA für Geräte
ec client-ca.key
openssl req -x509 -new -key client-ca.key -subj "/CN=kube-pulse dev client root CA" -days 30 -out ca.crt
"$repo/hack/issue-enrollment-ca.sh" ca.crt client-ca.key . dev keycloak "$issuer" >/dev/null

# Geräte-Zertifikat (Schlüssel entsteht hier nur für Tests; auf echten Geräten
# im Secure Enclave / Android Keystore)
ec device.key
openssl req -new -key device.key -subj "/CN=device" -out device.csr
"$repo/hack/sign-client-csr.sh" device.csr "$issuer" "$sub" enroll-ca.crt enroll-ca.key device.crt >/dev/null

rm -f tls.csr tls.ext device.csr ./*.srl
echo "Dev-Zertifikate in $dir: tls.crt/tls.key (Server), server-ca.crt, ca.crt (Client-Root), enroll-ca.crt/.key (Zwischen-CA), device.crt (Kette)/device.key"
