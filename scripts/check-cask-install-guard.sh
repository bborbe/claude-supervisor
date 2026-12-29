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
# installed a dead daemon silently. This script fails when either remaining step
# becomes optional again, and — on macOS, where xattr is the mechanism under test —
# exercises the strip against fixtures.
#
# There is deliberately NO `--version` probe in the hook (removed 2026-12-14): the
# probe executed the staged binary, and inside Homebrew's sandbox the signing step
# cannot reach the login keychain, so the staged copy is ad-hoc signed and
# Gatekeeper blocks the exec — the 10 s bound then SIGKILLs it (exit 137) and brew
# reverts the upgrade. The static half asserts the probe stays gone.
#
# There is deliberately NO `codesign` step and NO `binary` stanza in the pushed cask
# (changed 2026-12-29): inside the cask sandbox HOME is a temp dir and
# `$HOME/Library/Keychains` is read-denied, so `codesign --force --sign` printed
# `no identity found` and took its "leave as shipped" branch (measured in a real
# cask sandbox: rc=1); and a `binary` symlink is unlinked on every upgrade, leaving
# the hook binary missing for seconds and the newly linked ad-hoc copy stalling at
# `_dyld_start` past the hook's 10 s timeout. GoReleaser always emits a `binary`
# stanza, so the release workflow pushes the cask through scripts/push-cask.sh,
# which drops it (skip_upload: true in .goreleaser.yaml). The launchd autosign signs
# the staged copy and renames it onto /opt/homebrew/bin in one atomic rename; the
# cask creates the symlink only when the live path is absent (fresh install).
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
# The CI build ships ad-hoc-signed bytes (the release identity never leaves the
# login keychain), and inside Homebrew's cask sandbox codesign can never reach the
# keychain — so the cask must not pretend to sign. The launchd autosign signs the
# staged copy; a codesign step here would only take its "leave as shipped" branch.
if grep -v '^[[:space:]]*#' "$yaml" | grep -q 'codesign --force --sign'; then
  die "a codesign step is back in .goreleaser.yaml — inside the cask sandbox it always prints 'no identity found' and leaves the binary as shipped"
fi
# A `binary` stanza symlinks into the Caskroom version dir and is UNLINKED on every
# upgrade — the seconds-long ENOENT window the atomic rename removes. GoReleaser
# always emits one (`binaries` defaults to the cask name; an empty list still falls
# back to it), so the cask must be pushed by scripts/push-cask.sh, which drops it.
grep -q 'skip_upload: true' "$yaml" || die "homebrew_casks.skip_upload is gone — goreleaser would push a cask carrying a binary stanza"
workflow="$root/.github/workflows/release.yml"
[ -f "$workflow" ] || die "no release workflow at $workflow"
grep -q 'scripts/push-cask.sh' "$workflow" || die "the release workflow no longer pushes the cask through scripts/push-cask.sh"
pusher="$root/scripts/push-cask.sh"
[ -f "$pusher" ] || die "no scripts/push-cask.sh at $pusher"
grep -qF '/^[[:space:]]*binary' "$pusher" || die "scripts/push-cask.sh no longer strips the binary stanza"
grep -q 'ln -s' "$yaml" || die "the fresh-install symlink step is gone"
# The probe executes the staged binary before the sandboxed sign step can sign it,
# so Gatekeeper refuses the exec and the bound kills it — brew then reverts the
# upgrade. It must not come back.
if grep -q 'sleep 10' "$yaml"; then
  die "a --version probe is back in .goreleaser.yaml — it runs the unsigned staged binary and brew reverts the upgrade"
fi

if grep -q 'must_succeed: false' "$yaml"; then
  die "a hook step is optional again (must_succeed: false) — a failed strip would install a dead daemon silently"
fi

mandatory=$(grep -c 'must_succeed: true' "$yaml" || true)
[ "$mandatory" -ge 3 ] || die "expected 3 mandatory hook steps, found $mandatory"
ok "hook is mandatory (3 steps), strips quarantine, creates the symlink only when absent, and has no codesign step or --version probe"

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
# One step per staged binary: strip. Only the strip is lifted — the fresh-install
# symlink step writes into /opt/homebrew/bin and is not run from a test.
python3 - "$yaml" "$work" <<'PY'
import pathlib, re, sys

text = pathlib.Path(sys.argv[1]).read_text()
out = pathlib.Path(sys.argv[2])
pattern = re.compile(r'args: \["-c", "(.*?)", "sh", "\{\{ \.StagedPath \}\}/claude-wrapper"\]')
scripts = [match.replace('\\"', '"') for match in pattern.findall(text)]
if len(scripts) != 1:
    sys.exit(f"expected 1 hook step in {sys.argv[1]}, found {len(scripts)}")
(out / "step-strip.sh").write_text(scripts[0] + "\n")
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
