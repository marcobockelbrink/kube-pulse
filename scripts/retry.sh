#!/usr/bin/env bash
# Runs a command and retries it with growing pauses if it fails.
# Used in CI for cosign sign/attest: the public Sigstore transparency log
# (rekor.sigstore.dev) sometimes answers 500 for a few minutes, and one such
# blip should not turn the image pipeline red.
#
# Usage: scripts/retry.sh <command> [args...]
# RETRY_ATTEMPTS (default 5) and RETRY_DELAY (first pause in seconds,
# default 15, doubles after every failure) tune the loop.
set -euo pipefail

if [[ $# -eq 0 ]]; then
  echo "usage: $0 <command> [args...]" >&2
  exit 2
fi

attempts="${RETRY_ATTEMPTS:-5}"
delay="${RETRY_DELAY:-15}"
if [[ ! $attempts =~ ^[1-9][0-9]*$ || ! $delay =~ ^[0-9]+$ ]]; then
  echo "retry: RETRY_ATTEMPTS must be a positive integer and RETRY_DELAY a whole number of seconds" >&2
  exit 2
fi

for ((i = 1; ; i++)); do
  status=0
  "$@" || status=$?
  if [[ $status -eq 0 ]]; then
    exit 0
  fi
  # 126/127: command not executable or not found - waiting will not help.
  if ((status == 126 || status == 127 || i >= attempts)); then
    echo "retry: giving up after ${i} attempts (exit ${status})" >&2
    exit "$status"
  fi
  echo "retry: attempt ${i}/${attempts} failed (exit ${status}), next try in ${delay}s" >&2
  sleep "$delay"
  delay=$((delay * 2))
done
