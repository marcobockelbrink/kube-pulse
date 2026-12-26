#!/usr/bin/env bash
# Installs kube-pulse with Helm on docker-lab (Talos in Docker) and opens
# the port-forward. ONLY for development and tests.
#
#   hack/dev/docker-lab.sh install   <kubeconfig> <certs-dir> <image-ref>
#   hack/dev/docker-lab.sh forward   <kubeconfig> [--address <ip>]
#                                    # <ip>:19090 → 9090, :19443 → 9443 (default 127.0.0.1)
#   hack/dev/docker-lab.sh uninstall <kubeconfig>
#
# <certs-dir> is the output of hack/dev-certs.sh; <image-ref> e.g.
# ghcr.io/marcobockelbrink/kube-pulse:sha-1234567 or …@sha256:….
# install: KP_ISSUER_URL and KP_IDP_CIDR (e.g. https://192.168.0.189:8443/realms/kube-pulse
# and 192.168.0.189/32) override issuer URL and idpCIDRs from docker-lab-values.yaml.
# install: KP_INVITES=1 turns on invitations: the two CRDs from the chart
# (crds/) are created with server-side apply before the Helm upgrade (idempotent)
# and invite.enabled=true is set. Without the variable everything stays as before
# (including the CRDs): the agent copes without the Revocation CRD (ErrAbsent).
# forward --address binds to exactly one LAN IP (IPv4), never to all interfaces.
# Every call explicitly uses the context admin@docker-lab, never the active
# context of the kubeconfig.
set -euo pipefail

ctx=admin@docker-lab
ns=kube-pulse
release=kube-pulse
here=$(cd "$(dirname "$0")" && pwd)
chart="$here/../../deploy/helm/kube-pulse"

usage() { sed -n '5,8p' "$0" | sed 's/^# //' >&2; exit 2; }

cmd=${1:-}; kc=${2:-}
[ -n "$cmd" ] && [ -n "$kc" ] || usage
[ -r "$kc" ] || { echo "kubeconfig $kc not readable" >&2; exit 2; }
if ! grep -qx "$ctx" <<<"$(kubectl --kubeconfig "$kc" config get-contexts -o name)"; then
  echo "Context $ctx is missing in $kc – aborting (only docker-lab is allowed)" >&2
  exit 3
fi

k() { kubectl --kubeconfig "$kc" --context "$ctx" "$@"; }
h() { helm --kubeconfig "$kc" --kube-context "$ctx" "$@"; }

# Create the Secret as YAML and apply it; the content never goes to stdout.
# Server-side apply: no last-applied annotation with a copy of the keys.
apply_secret() { k -n "$ns" create secret "$@" --dry-run=client -o yaml | k apply --server-side --field-manager=docker-lab-sh -f - >/dev/null; }

case "$cmd" in
  install)
    certs=${3:?certs-dir missing}; image=${4:?image-ref missing}
    for f in tls.crt tls.key ca.crt enroll-ca.crt enroll-ca.key server-ca.crt; do
      [ -r "$certs/$f" ] || { echo "$certs/$f is missing (run hack/dev-certs.sh)" >&2; exit 2; }
    done
    case "$image" in
      *@sha256:*) img_set=(--set "image.repository=${image%@*}" --set "image.digest=${image#*@}") ;;
      *:*)        img_set=(--set "image.repository=${image%:*}" --set "image.tag=${image##*:}") ;;
      *)          echo "image-ref needs :tag or @sha256:digest" >&2; exit 2 ;;
    esac

    over_set=()
    if [ -n "${KP_ISSUER_URL:-}" ]; then
      [[ $KP_ISSUER_URL =~ ^https://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?$ ]] || { echo "KP_ISSUER_URL invalid" >&2; exit 2; }
      over_set+=(--set "issuers[0].url=$KP_ISSUER_URL")
    fi
    if [ -n "${KP_IDP_CIDR:-}" ]; then
      o='(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])'
      [[ $KP_IDP_CIDR =~ ^$o\.$o\.$o\.$o/(8|9|[12][0-9]|3[0-2])$ ]] || { echo "KP_IDP_CIDR invalid (a.b.c.d/n, prefix 8 to 32)" >&2; exit 2; }
      over_set+=(--set-json "networkPolicy.idpCIDRs=[\"$KP_IDP_CIDR\"]")
    fi

    if [ "${KP_INVITES:-}" = 1 ]; then
      for crd in "$chart"/crds/*.yaml; do
        k apply --server-side --field-manager=docker-lab-sh -f "$crd" >/dev/null
      done
      over_set+=(--set invite.enabled=true)
    elif [ -n "${KP_INVITES:-}" ]; then
      echo "KP_INVITES must be 1 (or empty)" >&2; exit 2
    fi

    k create namespace "$ns" --dry-run=client -o yaml | k apply -f - >/dev/null
    k label namespace "$ns" --overwrite \
      pod-security.kubernetes.io/enforce=restricted \
      pod-security.kubernetes.io/enforce-version=latest >/dev/null

    # Chain server certificate + server CA: v2 setup links take the CA from the handshake.
    chain=$(mktemp); trap 'rm -f "$chain"' EXIT
    cat "$certs/tls.crt" "$certs/server-ca.crt" > "$chain"
    apply_secret tls kube-pulse-tls --cert="$chain" --key="$certs/tls.key"
    apply_secret generic kube-pulse-client-ca --from-file=ca.crt="$certs/ca.crt"
    apply_secret tls kube-pulse-enroll-ca --cert="$certs/enroll-ca.crt" --key="$certs/enroll-ca.key"
    apply_secret generic kube-pulse-oidc-ca --from-file=ca.crt="$certs/server-ca.crt"

    h upgrade --install "$release" "$chart" --namespace "$ns" \
      -f "$here/docker-lab-values.yaml" "${img_set[@]}" ${over_set[@]+"${over_set[@]}"} --wait --timeout 3m
    k -n "$ns" get pods -l app.kubernetes.io/name=kube-pulse
    ;;
  forward)
    addr=127.0.0.1
    if [ $# -gt 2 ]; then
      [ "${3:-}" = "--address" ] && [ $# -eq 4 ] || usage
      addr=$4
      [[ $addr =~ ^(([0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])\.){3}([0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])$ ]] \
        || { echo "--address needs an IPv4 address" >&2; exit 2; }
      [ "$addr" != 0.0.0.0 ] || { echo "0.0.0.0 is not allowed: bind to a single LAN IP" >&2; exit 2; }
    fi
    echo "Port-forward: $addr:19090 (pulse), $addr:19443 (enrollment) – Ctrl-C stops it"
    k -n "$ns" port-forward --address "$addr" "svc/$release" 19090:9090 19443:9443
    ;;
  uninstall)
    h uninstall "$release" --namespace "$ns" || true
    k delete namespace "$ns" --ignore-not-found
    ;;
  *) usage ;;
esac
