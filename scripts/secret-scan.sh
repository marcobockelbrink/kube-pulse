#!/usr/bin/env bash
# Scans the git history of the current branch (HEAD and its ancestors) for
# secrets with the pinned gitleaks (scripts/install-gitleaks.sh). Findings are
# always redacted. Known test fixtures are allowlisted by value in .gitleaks.toml.
# Exit codes: 0 clean, 1 leaks found, 2 tool or repository error.
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
top="$(git rev-parse --show-toplevel 2>/dev/null)" || { echo "secret-scan: not a git repository" >&2; exit 2; }
git -C "$top" rev-parse --verify -q HEAD >/dev/null || { echo "secret-scan: no commits to scan" >&2; exit 2; }
bin="$("$here/install-gitleaks.sh")" || exit 2
cfg=()
[ -f "$top/.gitleaks.toml" ] && cfg=(--config "$top/.gitleaks.toml")
cd "$top" || exit 2
"$bin" git "${cfg[@]}" --redact --no-banner --exit-code 1 --log-opts=HEAD .
