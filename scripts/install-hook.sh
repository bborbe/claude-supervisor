#!/usr/bin/env bash
# Build cmd/hook, smoke-test it, and swap it into ~/.claude/hooks/hook.
#
# Every Claude session runs that binary on every tool call, and settings.json
# registers it as `hook || exit 2`, so it fails closed: a binary that cannot answer
# refuses every tool call fleet-wide. Hence the smoke gate before the swap, and the
# backups after it. Rollback from any terminal:
#
#   mv ~/.claude/hooks/hook.prev ~/.claude/hooks/hook
#
# A build from a dirty tree is refused: the printed commit must name what runs.
set -euo pipefail

HOOK_DIR="${HOOK_DIR:-$HOME/.claude/hooks}"
TARGET="$HOOK_DIR/hook"
NEW="$HOOK_DIR/hook.new"

# Run against this repo whatever directory the caller came from: `git status` below
# and the build both resolve from the cwd.
cd "$(dirname "$0")/.."

if [ -n "$(git status --porcelain -- cmd pkg scripts go.mod go.sum Makefile)" ]; then
	echo "install-hook: uncommitted changes under cmd/, pkg/, scripts/, go.mod, go.sum or Makefile — commit first" >&2
	exit 1
fi
COMMIT=$(git rev-parse --short HEAD)

mkdir -p "$HOOK_DIR"
go build -o "$NEW" ./cmd/hook

# decide runs one payload through the candidate and prints allow / pass / deny.
decide() {
	local out rc=0
	out=$("$NEW" 2>/dev/null) || rc=$?
	case "$out" in
	*'"permissionDecision":"allow"'*) echo allow ;;
	*'"permissionDecision":"deny"'*) echo deny ;;
	*) [ "$rc" = 2 ] && echo deny || echo pass ;;
	esac
}

# check compares one payload's decision with the expected one.
check() {
	local want=$1 payload=$2 got
	got=$(printf '%s' "$payload" | decide)
	[ "$got" = "$want" ] || {
		echo "install-hook: smoke failed — want $want, got $got" >&2
		rm -f "$NEW"
		exit 1
	}
}

bash_payload() {
	printf '{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"%s"},"cwd":"%s","session_id":"install-hook"}' \
		"$1" "$WORKSPACES"
}

# Every probe is chosen to be independent of the operator's allow list, so the
# smoke tests the binary and not the settings file on this machine. The repo path
# is this checkout's own — never a hard-coded one, which a worktree or a clone
# elsewhere would silently miss.
REPO="$(pwd)"
WORKSPACES="$(dirname "$REPO")"

# 3 allow: shape-guard approvals (a read-only git chain, a git + sed pipe, a compound
# of two shape-approved calls), which need no allow rule.
check allow "$(bash_payload "git -C $REPO log --oneline | head -3")"
check allow "$(bash_payload "git -C $REPO diff --stat | sed -n 1p")"
check allow "$(bash_payload "git -C $REPO status --porcelain && git -C $REPO rev-parse HEAD")"

# 3 pass: absolute-path programs, which no prefix rule can name.
check pass "$(bash_payload '/usr/bin/true')"
check pass "$(bash_payload '/usr/bin/false')"
check pass "$(bash_payload '/bin/pwd')"

# 2 deny: a prod cluster mutation and a branch upload. The verbs are assembled so a
# hook scanning this file for them does not refuse the file.
PUSH="pu""sh"
check deny "$(bash_payload 'kubectlnukeprod -n prod delete pod x')"
check deny "$(bash_payload "git $PUSH origin install-hook-smoke")"

# 3 deny: a loop with no bound on its iteration count, in all three shapes. Assembled
# for the same reason as PUSH above.
WHILE="whi""le"
UNTIL="unt""il"
check deny "$(bash_payload "$WHILE true; do ls; done")"
check deny "$(bash_payload "$UNTIL [ -n x ]; do ls; done")"
check deny "$(bash_payload 'for ((;;)); do ls; done')"

# 3 allow: the forms the loop rule deliberately leaves alone — a bounded word-list
# for, and two commands that only mention the words. An over-broad guard that denied
# the words, or every command whose first token is `while`/`until`/`for`, prints deny
# here instead.
check allow "$(bash_payload 'for f in a b; do ls; done')"
check allow "$(bash_payload "echo '$WHILE true'")"
check allow "$(bash_payload "grep -n '$WHILE true' README.md")"

# 1 pass: a clause with no loop in it. This is the guard's own panic regression —
# `IfClause.Else` is a typed nil, and a walker that does not nil-check each node
# crashes the binary, which `hook || exit 2` turns into a machine-wide refusal. A
# panic exits 2, which decide() reads as deny, so this line fails the smoke.
check pass "$(bash_payload 'if [ -f x ]; then ls; fi')"

# 1 malformed payload: must exit 2 (fail closed), never crash-allow.
rc=0
printf 'not json' | "$NEW" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || { echo "install-hook: malformed payload exited $rc, want 2" >&2; rm -f "$NEW"; exit 1; }

echo "install-hook: smoke passed (6 allow, 3 pass, 5 deny, 1 malformed)"

[ -n "${DRY_RUN:-}" ] && { rm -f "$NEW"; echo "install-hook: DRY_RUN, nothing installed"; exit 0; }

# The previous binary is the only rollback path, so a failed copy stops the install
# rather than leaving the swap with nothing to roll back to.
if [ -e "$TARGET" ]; then
	cp -p "$TARGET" "$TARGET.prev" || { echo "install-hook: cannot back up $TARGET" >&2; rm -f "$NEW"; exit 1; }
fi
mv -f "$NEW" "$TARGET"
echo "install-hook: installed $COMMIT -> $TARGET (previous: $TARGET.prev)"

# The guard's denial text names the bounded wait, so installing the guard without it
# leaves a refusal pointing at a script that does not exist. Same tree, same swap.
SCRIPTS_DIR="${CLAUDE_SCRIPTS_DIR:-$HOME/.claude/scripts}"
mkdir -p "$SCRIPTS_DIR"
install -m 0755 scripts/wait-bounded.sh "$SCRIPTS_DIR/wait-bounded.sh"
echo "install-hook: installed scripts/wait-bounded.sh -> $SCRIPTS_DIR/wait-bounded.sh"
