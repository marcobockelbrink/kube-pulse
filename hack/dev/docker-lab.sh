#!/usr/bin/env bash
# Installiert kube-pulse per Helm auf docker-lab (Talos in Docker) und öffnet
# den Port-Forward. NUR für Entwicklung und Tests.
#
#   hack/dev/docker-lab.sh install   <kubeconfig> <certs-dir> <image-ref>
#   hack/dev/docker-lab.sh forward   <kubeconfig>     # 127.0.0.1:19090 → 9090, :19443 → 9443
#   hack/dev/docker-lab.sh uninstall <kubeconfig>
#
# <certs-dir> ist die Ausgabe von hack/dev-certs.sh; <image-ref> z. B.
# ghcr.io/marcobockelbrink/kube-pulse:sha-1234567 oder …@sha256:….
# Jeder Aufruf nutzt ausdrücklich den Kontext admin@docker-lab, nie den
# aktiven Kontext der kubeconfig.
set -euo pipefail

ctx=admin@docker-lab
ns=kube-pulse
release=kube-pulse
here=$(cd "$(dirname "$0")" && pwd)
chart="$here/../../deploy/helm/kube-pulse"

usage() { sed -n '5,7p' "$0" | sed 's/^# //' >&2; exit 2; }

cmd=${1:-}; kc=${2:-}
[ -n "$cmd" ] && [ -n "$kc" ] || usage
[ -r "$kc" ] || { echo "kubeconfig $kc nicht lesbar" >&2; exit 2; }
if ! grep -qx "$ctx" <<<"$(kubectl --kubeconfig "$kc" config get-contexts -o name)"; then
  echo "Kontext $ctx fehlt in $kc – Abbruch (nur docker-lab erlaubt)" >&2
  exit 3
fi

k() { kubectl --kubeconfig "$kc" --context "$ctx" "$@"; }
h() { helm --kubeconfig "$kc" --kube-context "$ctx" "$@"; }

# Secret als YAML erzeugen und anwenden; der Inhalt geht nie auf stdout.
# Server-side Apply: kein last-applied-Annotation mit Kopie der Schlüssel.
apply_secret() { k -n "$ns" create secret "$@" --dry-run=client -o yaml | k apply --server-side --field-manager=docker-lab-sh -f - >/dev/null; }

case "$cmd" in
  install)
    certs=${3:?certs-dir fehlt}; image=${4:?image-ref fehlt}
    for f in tls.crt tls.key ca.crt enroll-ca.crt enroll-ca.key server-ca.crt; do
      [ -r "$certs/$f" ] || { echo "$certs/$f fehlt (hack/dev-certs.sh ausführen)" >&2; exit 2; }
    done
    case "$image" in
      *@sha256:*) img_set=(--set "image.repository=${image%@*}" --set "image.digest=${image#*@}") ;;
      *:*)        img_set=(--set "image.repository=${image%:*}" --set "image.tag=${image##*:}") ;;
      *)          echo "image-ref braucht :tag oder @sha256:digest" >&2; exit 2 ;;
    esac

    k create namespace "$ns" --dry-run=client -o yaml | k apply -f - >/dev/null
    k label namespace "$ns" --overwrite \
      pod-security.kubernetes.io/enforce=restricted \
      pod-security.kubernetes.io/enforce-version=latest >/dev/null

    apply_secret tls kube-pulse-tls --cert="$certs/tls.crt" --key="$certs/tls.key"
    apply_secret generic kube-pulse-client-ca --from-file=ca.crt="$certs/ca.crt"
    apply_secret tls kube-pulse-enroll-ca --cert="$certs/enroll-ca.crt" --key="$certs/enroll-ca.key"
    apply_secret generic kube-pulse-oidc-ca --from-file=ca.crt="$certs/server-ca.crt"

    h upgrade --install "$release" "$chart" --namespace "$ns" \
      -f "$here/docker-lab-values.yaml" "${img_set[@]}" --wait --timeout 3m
    k -n "$ns" get pods -l app.kubernetes.io/name=kube-pulse
    ;;
  forward)
    echo "Port-Forward: 127.0.0.1:19090 (Puls), 127.0.0.1:19443 (Anmeldung) – Strg-C beendet"
    k -n "$ns" port-forward --address 127.0.0.1 "svc/$release" 19090:9090 19443:9443
    ;;
  uninstall)
    h uninstall "$release" --namespace "$ns" || true
    k delete namespace "$ns" --ignore-not-found
    ;;
  *) usage ;;
esac
