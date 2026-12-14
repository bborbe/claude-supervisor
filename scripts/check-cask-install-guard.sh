#!/usr/bin/env bash
# Proves the cask's post-install guard in .goreleaser.yaml, in both directions.
#
# The guard exists because the binary is signed with a local self-signed identity
# and is not notarised: a `com.apple.quarantine` xattr left on it makes Gatekeeper
# refuse the exec BEFORE `main`. The process then exists with a pid and a handful
# of descriptors, never binds its listener, and `--version` never returns — while
# launchd reports the job `running` (measured 2026-12-14 on v0.484.2: EXIT=124,
# 7 file descriptors, no sockets, empty stdout and stderr).
#
# The strip used to run with `must_succeed: false`, so a strip that did nothing
# installed a dead daemon silently. This script fails when either step becomes
# optional again, and — on macOS, where xattr is the mechanism under test —
# exercises both steps against fixtures.
#
# Static half: every platform. Dynamic half: macOS only, skipped elsewhere.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
yaml="$root/.goreleaser.yaml"

die() { echo "  ✗ $*" >&2; exit 1; }
ok()  { echo "  ✓ $*"; }

# ── static half ──────────────────────────────────────────────────────────────
[ -f "$yaml" ] || die "no .goreleaser.yaml at $yaml"
grep -q 'install_steps' "$yaml" || die "the cask install_steps hook is gone"
grep -q 'com.apple.quarantine' "$yaml" || die "the quarantine strip is gone"
grep -q -- '--version' "$yaml" || die "the --version probe is gone"
# The CI build ships ad-hoc-signed bytes (the release identity never leaves the
# login keychain), so the cask is the only place the installed binary gets signed.
# Without this step an upgrade installs unsigned bytes and the Full Disk Access
# grant, which is pinned to the certificate leaf, no longer matches.
grep -q 'codesign --force --sign' "$yaml" || die "the post-install codesign step is gone"

if grep -q 'must_succeed: false' "$yaml"; then
  die "a hook step is optional again (must_succeed: false) — a failed strip would install a dead daemon silently"
fi

mandatory=$(grep -c 'must_succeed: true' "$yaml" || true)
[ "$mandatory" -ge 3 ] || die "expected 3 mandatory hook steps, found $mandatory"
ok "hook is mandatory (3 steps), signs on install, and probes --version"

if [ "$(uname -s)" != "Darwin" ]; then
  echo "  · dynamic half skipped (xattr is macOS-only)"
  exit 0
fi

# ── dynamic half ─────────────────────────────────────────────────────────────
work=$(mktemp -d "${TMPDIR:-/tmp}/cask-guard.XXXXXX")
cleanup() {
  find "$work" -type f -exec chflags nouchg {} + 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

# Lift the shell snippets straight out of the hook, so the test cannot pass
# against a copy that has drifted from what the cask actually runs.
#
# Three steps: strip, sign, probe. Only the strip and the probe are lifted — the
# sign step is covered by the static half above and is NOT executed here, because
# running it on the operator's Mac would touch the login keychain and could raise a
# codesign authorization prompt from a test.
python3 - "$yaml" "$work" <<'PY'
import pathlib, re, sys

text = pathlib.Path(sys.argv[1]).read_text()
out = pathlib.Path(sys.argv[2])
pattern = re.compile(r'args: \["-c", "(.*?)", "sh", "\{\{ \.StagedPath \}\}/claude-wrapper"\]')
scripts = [match.replace('\\"', '"') for match in pattern.findall(text)]
if len(scripts) != 3:
    sys.exit(f"expected 3 hook steps in {sys.argv[1]}, found {len(scripts)}")
(out / "step-strip.sh").write_text(scripts[0] + "\n")
(out / "step-probe.sh").write_text(scripts[2] + "\n")
PY

# The hook invokes `sh -c <snippet> sh <path>`, so `$0` is "sh" and `$1` is the
# staged path. Mirror that argv exactly — `sh <file> sh <path>` would hand `$1`="sh".
run_step() { # run_step <snippet-file> <path>
  # stderr is dropped because the probe's bound prints sh's own `Killed: 9` job
  # line; the exit code is what each case asserts.
  /bin/sh -c "$(cat "$1")" sh "$2" 2>/dev/null
}

good="$work/good/claude-wrapper"
mkdir -p "$work/good"
printf '#!/bin/sh\n[ "$1" = "--version" ] && echo dev\nexit 0\n' > "$good"
chmod +x "$good"

# 1. a clean staged copy installs
run_step "$work/step-strip.sh" "$good" || die "strip failed on a file with no quarantine"
ok "strip passes on a clean file"

# 2. a quarantined staged copy is stripped, and the xattr is gone afterwards
q="$work/q/claude-wrapper"
mkdir -p "$work/q"
cp "$good" "$q"
xattr -w com.apple.quarantine "0083;$(printf %x "$(date +%s)");cask-guard-test;" "$q"
run_step "$work/step-strip.sh" "$q" || die "strip failed on a quarantined file"
if xattr -p com.apple.quarantine "$q" >/dev/null 2>&1; then
  die "quarantine survived the strip"
fi
ok "strip removes the quarantine"

# 3. a strip that cannot remove the xattr FAILS the install
#    (uchg makes the xattr write fail, which is the shape of a strip that silently
#     does nothing — the case must_succeed: true exists to catch)
i="$work/i/claude-wrapper"
mkdir -p "$work/i"
cp "$good" "$i"
xattr -w com.apple.quarantine "0083;$(printf %x "$(date +%s)");cask-guard-test;" "$i"
chflags uchg "$i"
if run_step "$work/step-strip.sh" "$i"; then
  chflags nouchg "$i"
  die "strip passed although the quarantine could not be removed"
fi
chflags nouchg "$i"
ok "strip fails when the quarantine survives"

# 4. a working binary answers --version
run_step "$work/step-probe.sh" "$good" || die "probe failed on a binary that answers --version"
ok "probe passes on a working binary"

# 5. a binary that blocks before main fails the install, inside the bound
h="$work/hang/claude-wrapper"
mkdir -p "$work/hang"
printf '#!/bin/sh\nsleep 60\n' > "$h"
chmod +x "$h"
started=$(date +%s)
if run_step "$work/step-probe.sh" "$h"; then
  die "probe passed on a binary that never answers"
fi
elapsed=$(( $(date +%s) - started ))
[ "$elapsed" -le 20 ] || die "probe took ${elapsed}s — the 10s bound is not enforced"
ok "probe fails on a hanging binary after ${elapsed}s"
