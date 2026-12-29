#!/bin/sh
# Attach the assets to a release the watcher published, by hand.
#
# ⚠️ This is a FALLBACK, not the normal path. `.github/workflows/release.yml` builds
# and uploads the assets on `release: published`, so a normal release needs nothing
# from this machine. Run this only when that workflow failed and the release has to
# be completed without waiting for a re-run.
#
# No signing happens here. The CI build ships ad-hoc-signed binaries and the local
# autosign signs the installed binary on this Mac — the release identity never
# leaves the login keychain, and this repository is public, so it is never a CI
# secret. GoReleaser does not generate the cask: scripts/push-cask.sh renders
# scripts/claude-wrapper.cask.rb from dist/checksums.txt and commits it to
# bborbe/homebrew-tap (the release workflow does the same).
#
# Both tokens come from `gh auth token`, so no second credential is stored anywhere.
#
#   ./scripts/release.sh             # upload assets to the published Release + push the cask
#   ./scripts/release.sh --snapshot  # build every target, publish nothing
set -eu
if [ "${1:-}" = "--snapshot" ]; then
  exec goreleaser release --snapshot --clean
fi
if [ -z "$(git tag --points-at HEAD)" ]; then
  echo "HEAD is not tagged — the release watcher publishes the tag; run this on the tagged commit" >&2
  exit 1
fi
token="$(gh auth token)"
env GITHUB_TOKEN="$token" goreleaser release --clean
tag="$(git describe --tags --exact-match)"
HOMEBREW_TAP_TOKEN="$token" bash "$(dirname "$0")/push-cask.sh" dist/checksums.txt "$tag"
