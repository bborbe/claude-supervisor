#!/bin/sh
# Sign one Darwin binary before GoReleaser archives it.
#
# Runs as `builds[0].hooks.post`, once per build target, so the archive holds
# signed bytes and the checksums and the Homebrew cask hashes are computed from
# that archive. Signing after archiving would produce a signature no cask installs.
#
# The identity is the self-signed `bborbe release codesign` certificate imported
# into the runner's temporary keychain by .github/workflows/release.yml. There is
# deliberately no --options runtime and no --timestamp: both are Developer ID /
# notarization flags, and a self-signed certificate has no Apple timestamp
# authority. The identifier is fixed and carries no version or architecture, so
# TCC's certificate-leaf designated requirement is identical across releases.
set -eu
case "$1" in darwin_*) ;; *) exit 0 ;; esac
: "${RELEASE_SIGN_ID:?Missing RELEASE_SIGN_ID — the release code-signing identity}"
bin=$2
codesign --force --sign "$RELEASE_SIGN_ID" --identifier de.bborbe.claude-wrapper "$bin"
codesign --verify --strict --verbose=2 "$bin"
codesign -d -r- "$bin"
