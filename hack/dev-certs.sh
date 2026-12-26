#!/usr/bin/env bash
# Creates certificates for local development and tests (never for production):
#   - server CA + server certificate for localhost, host.docker.internal (dev Keycloak
#     from the cluster) and kube-pulse.kube-pulse.svc
#   - separate client CA
#   - one device certificate for <issuer-name>/<sub> (default: dev/dev-user)
#
#   hack/dev-certs.sh <target-dir> [issuer-name] [sub] [extra-SAN …]
#
# Additional SANs for the server certificate (e.g. iPhone on the home network) are
# appended unchanged: IP:192.168.0.189, DNS:mac.local. Only
# IP:<dotted IPv4> or DNS:<name with at least two labels> is allowed
# (so never a whole TLD like DNS:com, no leading/trailing dot, no IPv6).
# Everything is checked before anything is written.
# An argument without the prefix IP:/DNS: in third position is still <sub>
# (default dev-user).
#
# The target directory must be outside the repo (it contains private keys).
set -euo pipefail
umask 077

dir=${1:?target directory missing}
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
    [ "$ok" = 1 ] || { echo "invalid SAN '$san' (expected IP:<IPv4> or DNS:<name.with.at.least.two.labels>)" >&2; exit 2; }
    extra_sans+=("$san")
  done
fi
san_line="DNS:localhost,DNS:host.docker.internal,DNS:kube-pulse.kube-pulse.svc,IP:127.0.0.1"
# The server CA is installed as a root on the iPhone: tightly limited (pathlen 0,
# name constraints only for the names above and the extra SANs).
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
  "$repo"|"$repo"/*) echo "target directory must not be inside the repo" >&2; exit 2;;
esac
mkdir -p "$dir"; cd "$dir"

ec() { openssl ecparam -name prime256v1 -genkey -noout -out "$1"; }

# Server CA + server certificate
ec server-ca.key
openssl req -new -key server-ca.key -subj "/CN=kube-pulse dev server CA" -out server-ca.csr
printf 'basicConstraints=critical,CA:TRUE,pathlen:0\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nnameConstraints=critical,%s\n' "$nc" > server-ca.ext
openssl x509 -req -in server-ca.csr -signkey server-ca.key -days 30 -sha256 -extfile server-ca.ext -out server-ca.crt
ec tls.key
openssl req -new -key tls.key -subj "/CN=kube-pulse" -out tls.csr
printf 'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nsubjectAltName=%s\n' "$san_line" > tls.ext
openssl x509 -req -in tls.csr -CA server-ca.crt -CAkey server-ca.key -CAcreateserial -days 30 -sha256 -extfile tls.ext -out tls.crt

# Client root CA (separate from the server CA) + intermediate CA for devices
ec client-ca.key
openssl req -x509 -new -key client-ca.key -subj "/CN=kube-pulse dev client root CA" -days 30 -out ca.crt
"$repo/hack/issue-enrollment-ca.sh" ca.crt client-ca.key . dev keycloak "$issuer" >/dev/null

# Device certificate (the key is created here only for tests; on real devices
# in the Secure Enclave / Android Keystore)
ec device.key
openssl req -new -key device.key -subj "/CN=device" -out device.csr
"$repo/hack/sign-client-csr.sh" device.csr "$issuer" "$sub" enroll-ca.crt enroll-ca.key device.crt >/dev/null

# The server CA key is no longer needed after signing.
rm -f server-ca.key server-ca.csr server-ca.ext tls.csr tls.ext device.csr ./*.srl
echo "Dev certificates in $dir: tls.crt/tls.key (server), server-ca.crt, ca.crt (client root), enroll-ca.crt/.key (intermediate CA), device.crt (chain)/device.key"
