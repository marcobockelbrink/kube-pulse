#!/usr/bin/env bash
# Issues the intermediate CA ("enrollment CA") for automatic device
# enrollment. Runs on the machine that holds the root CA key
# (offline); only the output enroll-ca.crt/.key goes into the cluster.
#
#   hack/issue-enrollment-ca.sh <root.crt> <root.key> <output-dir> <issuer-name>...
#
# Limits of the intermediate CA: 90 days, pathlen 0, clientAuth only, may only
# issue identities kubepulse://<issuer-name>/... and invitations
# kubepulse-invite://invite/... (name constraints).
# Renew: about every 60 days (device certificates expire with it at the latest).
set -euo pipefail
umask 077

if [ $# -lt 4 ]; then sed -n '2,12p' "$0"; exit 2; fi
root_crt=$1 root_key=$2 out=$3; shift 3

# "invite" is always included: host of the invitation certificates, blocked as an issuer name.
constraints="permitted;URI:invite"
for issuer in "$@"; do
  if ! [[ "$issuer" =~ ^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$ ]]; then
    echo "issuer-name invalid: $issuer (allowed: a-z 0-9 . _ -)" >&2; exit 2
  fi
  if [ "$issuer" = "invite" ]; then
    echo "issuer-name invite is reserved (invitations)" >&2; exit 2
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
echo "Intermediate CA: $out/enroll-ca.crt (+ .key), valid for 90 days, issuers: $*"
