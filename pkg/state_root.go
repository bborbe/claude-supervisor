// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// defaultStateRoot resolves this service's own state root — deliberately outside
// `~/.claude/state`, which belongs to the claude-wrapper daemon. It honours
// `XDG_STATE_HOME` exactly as the Python scripts do, so a Python-only move never leaves
// the daemon reading one directory while a script writes another.
//
// `HOME` is not read directly: with it unset the join would yield a relative path, and
// every writer would then resolve its store against the caller's cwd. Python's
// `expanduser` falls back to the password database when HOME is unset; `os.UserHomeDir`
// reads only HOME on Unix, so `userHomeDir` adds the passwd lookup to match it.
func defaultStateRoot() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "~" || strings.HasPrefix(base, "~/") {
		if home, err := userHomeDir(); err == nil && home != "" {
			if base == "~" {
				base = home
			} else {
				base = filepath.Join(home, base[2:])
			}
		}
	}
	if base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	home, err := userHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor")
}

// userHomeDir resolves the user's home directory the way Python's `os.path.expanduser`
// does: $HOME first, then the password database. With HOME unset, `os.UserHomeDir`
// fails on Unix while Python still resolves — a divergence that would put the daemon
// and the scripts on different state trees.
func userHomeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", os.ErrNotExist
	}
	return u.HomeDir, nil
}
