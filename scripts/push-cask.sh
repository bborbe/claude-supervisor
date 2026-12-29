#!/usr/bin/env bash
# push-cask.sh <cask-file> <tag> — commit the generated claude-wrapper cask to
# bborbe/homebrew-tap, with the `binary` stanza removed.
#
# GoReleaser's `homebrew_casks` ALWAYS emits a `binary "<name>"` stanza: `binaries`
# defaults to the cask name and an explicit empty list still falls back to it. A
# `binary` artifact is a symlink into the Caskroom version directory that Homebrew
# UNLINKS on every upgrade before linking the new version — the seconds-long gap
# (measured 2026-12-29 14:53:41–14:53:52 and 17:59: /opt/homebrew/bin/
# claude-supervisor-hook missing, then the ad-hoc copy stalling at `_dyld_start`).
# The live paths are installed by the local autosign with one atomic rename, so the
# cask must carry no `binary` stanza: this drops it, asserts it is gone, then
# commits the file.
#
# Needs HOMEBREW_TAP_TOKEN (fine-grained PAT, homebrew-tap Contents: read/write).
set -euo pipefail

cask="${1:?usage: push-cask.sh <cask-file> <tag>}"
tag="${2:?usage: push-cask.sh <cask-file> <tag>}"
: "${HOMEBREW_TAP_TOKEN:?HOMEBREW_TAP_TOKEN is required}"

repo="bborbe/homebrew-tap"
path="Casks/claude-wrapper.rb"

# Drop the `binary` stanza(s); fail if any survives.
sed -i '' '/^[[:space:]]*binary "[^"]*"[[:space:]]*$/d' "$cask"
if grep -qE '^[[:space:]]*binary "' "$cask"; then
  echo "push-cask: a binary stanza is still in $cask" >&2
  exit 1
fi

sha=$(curl -fsSL -H "Authorization: Bearer $HOMEBREW_TAP_TOKEN" \
  "https://api.github.com/repos/$repo/contents/$path" | /usr/bin/python3 -c 'import json,sys; print(json.load(sys.stdin)["sha"])')

content=$(base64 < "$cask" | tr -d '\n')
msg="Brew cask update for claude-wrapper version $tag"

/usr/bin/python3 - "$msg" "$content" "$sha" > /tmp/cask-put.json <<'PY'
import json, sys
print(json.dumps({"message": sys.argv[1], "content": sys.argv[2], "sha": sys.argv[3]}))
PY

curl -fsSL -X PUT \
  -H "Authorization: Bearer $HOMEBREW_TAP_TOKEN" \
  -H "Content-Type: application/json" \
  -d @/tmp/cask-put.json \
  "https://api.github.com/repos/$repo/contents/$path" > /dev/null
echo "push-cask: committed $path for $tag"
