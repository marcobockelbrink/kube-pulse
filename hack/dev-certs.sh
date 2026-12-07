#!/usr/bin/env bash
# Erzeugt Zertifikate für lokale Entwicklung und Tests (nie für Produktion):
#   - Server-CA + Server-Zertifikat für localhost, host.docker.internal (Dev-Keycloak
#     aus dem Cluster) und kube-pulse.kube-pulse.svc
#   - getrennte Client-CA
#   - ein Geräte-Zertifikat für <issuer-name>/<sub> (Default: dev/dev-user)
#
#   hack/dev-certs.sh <zielverzeichnis> [issuer-name] [sub] [extra-SAN …]
#
# Zusätzliche SANs für das Server-Zertifikat (z. B. iPhone im Heimnetz) werden
# unverändert angehängt: IP:192.168.0.189, DNS:mac.local. Erlaubt ist nur
# IP:<IPv4 in Punktschreibweise> oder DNS:<Name mit mindestens zwei Labels>
# (also nie eine ganze TLD wie DNS:com, kein führender/folgender Punkt, kein IPv6).
# Alles wird geprüft, bevor etwas geschrieben wird.
# Ein Argument ohne Präfix IP:/DNS: an dritter Stelle ist weiterhin <sub>
# (Default dev-user).
#
# Das Zielverzeichnis muss außerhalb des Repos liegen (enthält private Schlüssel).
set -euo pipefail
umask 077

dir=${1:?Zielverzeichnis fehlt}
issuer=${2:-dev}
sub=dev-user
extra_sans=()
if [ $# -ge 3 ]; then
  shift 2
  case "$1" in IP:*|DNS:*) ;; *) sub=$1; shift ;; esac
  for san in "$@"; do
    ok=0
    if [[ $san =~ ^DNS:[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$ ]]; then
      ok=1
    elif [[ $san =~ ^IP:([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]]; then
      ok=1
      for o in "${BASH_REMATCH[@]:1}"; do ((10#$o <= 255)) || ok=0; done
    fi
    [ "$ok" = 1 ] || { echo "ungültiger SAN '$san' (erwartet IP:<IPv4> oder DNS:<name.mit.mindestens.zwei.labels>)" >&2; exit 2; }
    extra_sans+=("$san")
  done
fi
san_line="DNS:localhost,DNS:host.docker.internal,DNS:kube-pulse.kube-pulse.svc,IP:127.0.0.1"
# Die Server-CA wird auf dem iPhone als Root installiert: eng begrenzt (pathlen 0,
# Name Constraints nur für die Namen oben und die Extra-SANs).
nc="permitted;DNS:localhost,permitted;DNS:host.docker.internal,permitted;DNS:kube-pulse.kube-pulse.svc,permitted;IP:127.0.0.1/255.255.255.255"
for san in ${extra_sans[@]+"${extra_sans[@]}"}; do
  san_line+=",$san"
  case "$san" in
    IP:*) nc+=",permitted;$san/255.255.255.255" ;;
    *)    nc+=",permitted;$san" ;;
  esac
done
repo=$(cd "$(dirname "$0")/.." && pwd)
case "$(cd "$(dirname "$dir")" 2>/dev/null && pwd)/$(basename "$dir")" in
  "$repo"|"$repo"/*) echo "Zielverzeichnis darf nicht im Repo liegen" >&2; exit 2;;
esac
mkdir -p "$dir"; cd "$dir"

ec() { openssl ecparam -name prime256v1 -genkey -noout -out "$1"; }

# Server-CA + Server-Zertifikat
ec server-ca.key
openssl req -new -key server-ca.key -subj "/CN=kube-pulse dev server CA" -out server-ca.csr
printf 'basicConstraints=critical,CA:TRUE,pathlen:0\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nnameConstraints=critical,%s\n' "$nc" > server-ca.ext
openssl x509 -req -in server-ca.csr -signkey server-ca.key -days 30 -sha256 -extfile server-ca.ext -out server-ca.crt
ec tls.key
openssl req -new -key tls.key -subj "/CN=kube-pulse" -out tls.csr
printf 'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=%s\n' "$san_line" > tls.ext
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

# Der Server-CA-Schlüssel wird nach dem Signieren nicht mehr gebraucht.
rm -f server-ca.key server-ca.csr server-ca.ext tls.csr tls.ext device.csr ./*.srl
echo "Dev-Zertifikate in $dir: tls.crt/tls.key (Server), server-ca.crt, ca.crt (Client-Root), enroll-ca.crt/.key (Zwischen-CA), device.crt (Kette)/device.key"
