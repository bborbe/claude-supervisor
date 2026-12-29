# This file is rendered by scripts/push-cask.sh from scripts/claude-wrapper.cask.rb
# and committed to bborbe/homebrew-tap as Casks/claude-wrapper.rb. DO NOT EDIT the
# tap copy — edit this template.
cask "claude-wrapper" do
  version "@@VERSION@@"

  on_macos do
    on_arm do
      sha256 "@@SHA_DARWIN_ARM64@@"
      url "https://github.com/bborbe/claude-supervisor/releases/download/v@@VERSION@@/claude-wrapper_darwin_arm64.tar.gz"
    end
    on_intel do
      sha256 "@@SHA_DARWIN_AMD64@@"
      url "https://github.com/bborbe/claude-supervisor/releases/download/v@@VERSION@@/claude-wrapper_darwin_amd64.tar.gz"
    end
  end
  on_linux do
    on_arm do
      sha256 "@@SHA_LINUX_ARM64@@"
      url "https://github.com/bborbe/claude-supervisor/releases/download/v@@VERSION@@/claude-wrapper_linux_arm64.tar.gz"
    end
    on_intel do
      sha256 "@@SHA_LINUX_AMD64@@"
      url "https://github.com/bborbe/claude-supervisor/releases/download/v@@VERSION@@/claude-wrapper_linux_amd64.tar.gz"
    end
  end

  name "claude-wrapper"
  desc "Supervisor that spawns, drives and answers Claude Code sessions"
  homepage "https://github.com/bborbe/claude-supervisor"

  livecheck do
    skip "Auto-generated on release."
  end

  # NO `binary` stanza, deliberately. A `binary` artifact is a symlink into the
  # Caskroom version directory, and Homebrew UNLINKS it on every upgrade before
  # installing the new version and linking it again afterwards. That unlink→link
  # window left /opt/homebrew/bin/claude-supervisor-hook missing for seconds, and
  # the freshly linked copy is ad-hoc signed and quarantined, so its first exec
  # stalls at `_dyld_start` past the hook's 10 s timeout — measured 2026-12-29 at
  # 14:53:41–14:53:52 (`No such file or directory` in three sessions, then hooks
  # ended without an exit code in four more) and again at 17:59. GoReleaser's
  # homebrew_casks always emits a `binary` stanza (`binaries` defaults to the cask
  # name; an empty list still falls back to it), so the cask is rendered here
  # instead of by GoReleaser. The live paths are installed by the local autosign:
  # it signs the staged copy OUTSIDE Homebrew's sandbox and renames it onto
  # /opt/homebrew/bin/<name> in one atomic rename, so the live path never
  # disappears and never points at an unsigned binary.
  #
  # postflight_steps:
  #   1. strip, then ASSERT the xattr is gone. The strip's own exit code cannot be
  #      the gate — `xattr -d` fails when there was nothing to remove, which would
  #      fail every clean install — so the assertion on `xattr -p` decides. A
  #      quarantined binary is refused by Gatekeeper BEFORE `main`: the process
  #      exists with a pid and a handful of descriptors, never binds its listener,
  #      and `--version` never returns (measured 2026-12-14 on v0.484.2: EXIT=124,
  #      7 file descriptors, no sockets, empty stdout and stderr).
  #   2. create or re-point the #{HOMEBREW_PREFIX}/bin/<name> symlink unless a real
  #      file is already installed there: a fresh install and a plain Homebrew
  #      upgrade (where the previous symlink points into the purged old version
  #      dir) both get a working symlink to the staged binary, while this Mac's
  #      live path — a real signed file installed by the local autosign — is left
  #      alone so the autosign's atomic rename is what switches versions. Linux
  #      has no xattr to strip, so its block is the symlink step only.
  #   3. no codesign step: inside the cask sandbox HOME is a temp dir and
  #      $HOME/Library/Keychains is read-denied, so `codesign --force --sign` prints
  #      `no identity found` (measured 2026-12-29 in a real cask sandbox: rc=1).
  #      The launchd autosign signs every staged binary within seconds of staging.
  #   4. no `--version` probe: it executes the staged, ad-hoc binary, Gatekeeper
  #      blocks that exec (a dialog, or a scan that outlasts the bound), the bound
  #      SIGKILLs it (exit 137), and `brew upgrade` reverts the install (measured
  #      2026-12-14: 0.493.0 -> 0.495.1 at 19:28 and 0.495.1 -> 0.495.2 at 19:59).
  postflight_steps do
    on_macos do
      run "/bin/sh", args: ["-c", "/usr/bin/xattr -dr com.apple.quarantine \"$1\" 2>/dev/null; /usr/bin/xattr -p com.apple.quarantine \"$1\" >/dev/null 2>&1 && exit 1; exit 0", "sh", "{{staged_path}}/claude-wrapper"], must_succeed: true
      run "/bin/sh", args: ["-c", "/usr/bin/xattr -dr com.apple.quarantine \"$1\" 2>/dev/null; /usr/bin/xattr -p com.apple.quarantine \"$1\" >/dev/null 2>&1 && exit 1; exit 0", "sh", "{{staged_path}}/claude-supervisor-hook"], must_succeed: true
      run "/bin/sh", args: ["-c", "for n in claude-wrapper claude-supervisor-hook; do p=\"#{HOMEBREW_PREFIX}/bin/$n\"; if [ -L \"$p\" ] || [ ! -e \"$p\" ]; then /bin/ln -sfn \"$1/$n\" \"$p\"; fi; done", "sh", "{{staged_path}}"], must_succeed: true
    end
    on_linux do
      run "/bin/sh", args: ["-c", "for n in claude-wrapper claude-supervisor-hook; do p=\"#{HOMEBREW_PREFIX}/bin/$n\"; if [ -L \"$p\" ] || [ ! -e \"$p\" ]; then /bin/ln -sfn \"$1/$n\" \"$p\"; fi; done", "sh", "{{staged_path}}"], must_succeed: true
    end
  end

  zap :not_required
end
