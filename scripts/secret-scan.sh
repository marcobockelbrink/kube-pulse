#!/usr/bin/env bash
# Scans the whole git history of the current repository for secrets with the
# pinned gitleaks (scripts/install-gitleaks.sh). Findings are always redacted.
# Known false positives (test vectors, dummy keys) are listed by fingerprint
# in .gitleaksignore at the repository root.
# Exit codes: 0 clean, 1 leaks found, 2 tool error.
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
bin="$("$here/install-gitleaks.sh")" || exit 2
"$bin" git --redact --no-banner --exit-code 1 .
