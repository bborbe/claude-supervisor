#!/bin/sh
# Attach the goreleaser assets to a Release the watcher published without them.
#
# WHY THIS EXISTS
# The release watcher cuts the tag and creates the GitHub Release from a
# keychain-less Kubernetes Job, so it cannot attach the goreleaser assets: the
# Darwin binaries are signed with the login-keychain identity, and this repo is
# public, so that identity is deliberately not a repository secret. The assets
# were therefore attached only by a manual `scripts/release.sh` run, and a release
# nobody ran that on published with zero assets — invisible until a `brew install`
# failed. Measured 2026-12-14: v0.485.0 through v0.486.0, seven consecutive
# releases with `assets=0`, while v0.484.2 (the last one somebody ran the script
# for) carried five.
#
# This closes that gap on the one machine that holds the identity. launchd starts
# it every five minutes (`launchd/com.bborbe.release-watch.plist`), so a release
# published by the watcher gets its assets without a human running anything.
#
# WHAT IT DOES NOT DO
# It never cuts a tag and never edits a Release's notes. It only attaches assets
# to a tag that already exists, and only to the newest non-draft release — an
# older zero-asset tag is deliberately left alone rather than back-filled.
#
#   scripts/release-watch.sh             # the tick: newest release, if it has no assets
#   scripts/release-watch.sh v0.486.0    # the same for one named tag
#
# Exit status is the report: 0 means "nothing to do" or "assets attached", 1 means
# "this tag still has no assets". A launchd job has no retry policy, so the exit
# code is for the human reading `~/Library/Logs/release-watch.log`, not for launchd.
#
# ⚠️ IT IS BOUNDED ON PURPOSE, AND THE BOUND IS ONE ATTEMPT. A tag that fails to
# build is recorded — attempt count, exit code and timestamp — and every later tick
# for that tag is a no-op that says so. A release that fails once must not become a
# loop that hammers the keychain every five minutes; a broken signing identity has
# to read as a line somebody acts on, not as a silent background hum.
set -eu

REPO=${RELEASE_WATCH_REPO:-bborbe/claude-supervisor}
REPO_DIR=${RELEASE_WATCH_REPO_DIR:-$HOME/Documents/workspaces/claude-supervisor}
STATE_DIR=${RELEASE_WATCH_STATE_DIR:-$HOME/.local/state/claude-supervisor/release-watch}
MAX_ATTEMPTS=${RELEASE_WATCH_MAX_ATTEMPTS:-1}

log() {
	printf '%s release-watch: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"
}

fail() {
	log "ERROR $*"
	exit 1
}

mkdir -p "$STATE_DIR/attempts" "$STATE_DIR/done" "$STATE_DIR/reported" "$STATE_DIR/worktrees"

# One tick at a time. A goreleaser run takes minutes, so two overlapping ticks
# would build the same tag twice and race on the same assets and the same cask.
#
# ⚠️ A `kill -9` mid-build leaves the lock directory behind, and without a stale
# check the job would then skip every tick forever — a watcher that reports
# "another run holds the lock" until somebody reads the log. A goreleaser run is
# minutes, so an hour-old lock is dead by construction.
if [ -d "$STATE_DIR/lock" ] && [ -n "$(find "$STATE_DIR/lock" -maxdepth 0 -mmin +60 2>/dev/null)" ]; then
	log "removing a stale lock older than 60 minutes"
	rmdir "$STATE_DIR/lock" 2>/dev/null || true
fi
if ! mkdir "$STATE_DIR/lock" 2>/dev/null; then
	log "another run holds $STATE_DIR/lock — skipping this tick"
	exit 0
fi
trap 'rmdir "$STATE_DIR/lock" 2>/dev/null || true' EXIT
trap 'exit 1' INT TERM

if [ "$#" -ge 1 ] && [ -n "$1" ]; then
	tag=$1
else
	tag=$(gh api "repos/$REPO/releases/latest" --jq '.tag_name') \
		|| fail "could not read the newest release of $REPO"
fi

[ -n "$tag" ] || fail "no tag to check"

assets=$(gh api "repos/$REPO/releases/tags/$tag" --jq '.assets | length') \
	|| fail "could not read release $tag"
case $assets in
'' | *[!0-9]*) fail "could not read the asset count of $tag" ;;
esac
log "release $tag carries $assets asset(s)"

if [ "$assets" -gt 0 ]; then
	log "$tag is complete — nothing to do"
	exit 0
fi

if [ -f "$STATE_DIR/done/$tag" ]; then
	log "$tag was already released by an earlier run — nothing to do"
	exit 0
fi

attempt_file="$STATE_DIR/attempts/$tag"
attempts=0
last_rc=-
last_at=-
if [ -f "$attempt_file" ]; then
	{
		read -r attempts
		read -r last_rc
		read -r last_at
	} <"$attempt_file" || true
fi
case $attempts in
'' | *[!0-9]*) attempts=0 ;;
esac
if [ "$attempts" -ge "$MAX_ATTEMPTS" ]; then
	# Loud once, then quiet: an unattended job that repeats the same error every
	# five minutes buries it. The exit status stays 1 so the tick still reads red.
	if [ ! -f "$STATE_DIR/reported/$tag" ]; then
		log "ERROR $tag already failed once (rc=$last_rc at $last_at) — not retrying this tag"
		log "ERROR run scripts/release.sh on $tag by hand, then delete $attempt_file"
		: >"$STATE_DIR/reported/$tag"
	fi
	exit 1
fi

# The tag the watcher cut may not be in the local clone yet, and `release.sh`
# requires a tagged HEAD, so the build runs in a throwaway worktree pinned to it.
# Never the shared checkout: that one carries whatever a session left dirty.
log "fetching tag $tag"
git -C "$REPO_DIR" fetch --force --tags origin "+refs/tags/$tag:refs/tags/$tag" >/dev/null 2>&1 \
	|| fail "could not fetch tag $tag from origin"

wt="$STATE_DIR/worktrees/$tag"
git -C "$REPO_DIR" worktree remove --force "$wt" >/dev/null 2>&1 || true
rm -rf "$wt"
# A worktree whose directory vanished still holds an admin entry under
# `.git/worktrees`, and `worktree add` then refuses with "already registered".
git -C "$REPO_DIR" worktree prune >/dev/null 2>&1 || true
git -C "$REPO_DIR" worktree add --detach "$wt" "refs/tags/$tag" >/dev/null 2>&1 \
	|| fail "could not create a worktree for $tag at $wt"

log "building $tag in $wt"
rc=0
(cd "$wt" && ./scripts/release.sh) || rc=$?
if [ "$rc" -eq 0 ]; then
	: >"$STATE_DIR/done/$tag"
	rm -f "$attempt_file" "$STATE_DIR/reported/$tag"
	log "OK $tag — the five assets are attached and the cask is pushed"
	git -C "$REPO_DIR" worktree remove --force "$wt" >/dev/null 2>&1 || true
	# Clear the alarm the publish fired. Best effort: the guard is only on the
	# default branch, and a failed dispatch must never fail a successful release.
	gh workflow run release-asset-guard.yml -R "$REPO" -f "tag=$tag" >/dev/null 2>&1 \
		|| log "could not re-run release-asset-guard for $tag (it turns green on its next run)"
	exit 0
fi

attempts=$((attempts + 1))
{
	printf '%s\n' "$attempts"
	printf '%s\n' "$rc"
	printf '%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
} >"$attempt_file"
log "FAILED $tag (attempt $attempts of $MAX_ATTEMPTS, rc=$rc) — the worktree is kept at $wt"
exit 1
