#!/usr/bin/env bash
# Installiert kube-pulse per Helm auf docker-lab (Talos in Docker) und öffnet
# den Port-Forward. NUR für Entwicklung und Tests.
#
#   hack/dev/docker-lab.sh install   <kubeconfig> <certs-dir> <image-ref>
#   hack/dev/docker-lab.sh forward   <kubeconfig> [--address <ip>]
#                                    # <ip>:19090 → 9090, :19443 → 9443 (Standard 127.0.0.1)
#   hack/dev/docker-lab.sh uninstall <kubeconfig>
#
# <certs-dir> ist die Ausgabe von hack/dev-certs.sh; <image-ref> z. B.
# ghcr.io/marcobockelbrink/kube-pulse:sha-1234567 oder …@sha256:….
# install: KP_ISSUER_URL und KP_IDP_CIDR (z. B. https://192.168.0.189:8443/realms/kube-pulse
# und 192.168.0.189/32) überschreiben Issuer-URL und idpCIDRs aus docker-lab-values.yaml.
# install: KP_INVITES=1 schaltet Einladungen ein: die beiden CRDs aus dem Chart
# (crds/) werden vor dem Helm-Upgrade per Server-Side Apply angelegt (idempotent)
# und invite.enabled=true gesetzt. Ohne die Variable bleibt alles wie bisher
# (auch die CRDs): der Agent kommt ohne Revocation-CRD zurecht (ErrAbsent).
# forward --address bindet an genau eine LAN-IP (IPv4), nie an alle Schnittstellen.
# Jeder Aufruf nutzt ausdrücklich den Kontext admin@docker-lab, nie den
# aktiven Kontext der kubeconfig.
set -euo pipefail

ctx=admin@docker-lab
ns=kube-pulse
release=kube-pulse
here=$(cd "$(dirname "$0")" && pwd)
chart="$here/../../deploy/helm/kube-pulse"

usage() { sed -n '5,8p' "$0" | sed 's/^# //' >&2; exit 2; }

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

    over_set=()
    if [ -n "${KP_ISSUER_URL:-}" ]; then
      [[ $KP_ISSUER_URL =~ ^https://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?$ ]] || { echo "KP_ISSUER_URL ungültig" >&2; exit 2; }
      over_set+=(--set "issuers[0].url=$KP_ISSUER_URL")
    fi
    if [ -n "${KP_IDP_CIDR:-}" ]; then
      o='(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])'
      [[ $KP_IDP_CIDR =~ ^$o\.$o\.$o\.$o/(8|9|[12][0-9]|3[0-2])$ ]] || { echo "KP_IDP_CIDR ungültig (a.b.c.d/n, Präfix 8 bis 32)" >&2; exit 2; }
      over_set+=(--set-json "networkPolicy.idpCIDRs=[\"$KP_IDP_CIDR\"]")
    fi

    if [ "${KP_INVITES:-}" = 1 ]; then
      for crd in "$chart"/crds/*.yaml; do
        k apply --server-side --field-manager=docker-lab-sh -f "$crd" >/dev/null
      done
      over_set+=(--set invite.enabled=true)
    elif [ -n "${KP_INVITES:-}" ]; then
      echo "KP_INVITES muss 1 sein (oder leer)" >&2; exit 2
    fi

    k create namespace "$ns" --dry-run=client -o yaml | k apply -f - >/dev/null
    k label namespace "$ns" --overwrite \
      pod-security.kubernetes.io/enforce=restricted \
      pod-security.kubernetes.io/enforce-version=latest >/dev/null

    # Kette Server-Zertifikat + Server-CA: v2-Einrichtungs-Links holen die CA aus dem Handshake.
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
        || { echo "--address braucht eine IPv4-Adresse" >&2; exit 2; }
      [ "$addr" != 0.0.0.0 ] || { echo "0.0.0.0 ist verboten: an eine einzelne LAN-IP binden" >&2; exit 2; }
    fi
    echo "Port-Forward: $addr:19090 (Puls), $addr:19443 (Anmeldung) – Strg-C beendet"
    k -n "$ns" port-forward --address "$addr" "svc/$release" 19090:9090 19443:9443
    ;;
  uninstall)
    h uninstall "$release" --namespace "$ns" || true
    k delete namespace "$ns" --ignore-not-found
    ;;
  *) usage ;;
esac
