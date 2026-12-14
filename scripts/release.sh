#!/bin/sh
# Attach the assets to a release the watcher published, by hand.
#
# ⚠️ This is a FALLBACK, not the normal path. `.github/workflows/release.yml` builds
# and uploads the assets on `release: published`, so a normal release needs nothing
# from this machine. Run this only when that workflow failed and the release has to
# be completed without waiting for a re-run.
#
# No signing happens here. The CI build ships ad-hoc-signed binaries and the Homebrew
# cask signs the installed binary on this Mac (`homebrew_casks[0].hooks.post.
# install_steps` in `.goreleaser.yaml`) — the release identity never leaves the
# login keychain, and this repository is public, so it is never a CI secret.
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
exec env GITHUB_TOKEN="$token" HOMEBREW_TAP_TOKEN="$token" goreleaser release --clean
