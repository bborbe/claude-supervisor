#!/usr/bin/env bash
# A built binary must answer `--version`.
#
# ⚠️ This is a regression net, NOT the fix for the quarantine hang. A CI artifact
# is never quarantined, so this test is green on the exact binary that blocks
# before `main` on a user's machine — the install-time guard in `.goreleaser.yaml`
# (mandatory quarantine strip plus a post-install probe) is what catches that.
#
# What this does catch is a build that hangs on its own: an `init()` that blocks,
# a lock or a network call added to startup, a deadlock in a package-level
# variable. `--version` is answered before any of the daemon's real work, so a
# binary that cannot answer it is one that never reaches its listener either.
#
# Usage: check-version-answers.sh <path-to-binary>
#   VERSION_PROBE_SECONDS  bound on the answer (default 10)
set -euo pipefail

bin=${1:?usage: check-version-answers.sh <path-to-binary>}
bound=${VERSION_PROBE_SECONDS:-10}

[ -x "$bin" ] || { echo "  ✗ $bin is not an executable" >&2; exit 1; }
# `timeout` is coreutils: always present in CI, not on a bare macOS. Name the
# gap rather than reporting a missing command as a binary that failed to answer.
command -v timeout >/dev/null 2>&1 \
  || { echo "  ✗ timeout is not installed (coreutils) — cannot bound the probe" >&2; exit 1; }

out=$(timeout "$bound" "$bin" --version) || {
  echo "  ✗ $bin --version did not answer within ${bound}s" >&2
  exit 1
}

[ -n "$out" ] || { echo "  ✗ $bin --version printed nothing" >&2; exit 1; }

echo "  ✓ $bin --version → $out"
