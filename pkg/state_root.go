// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
)

// defaultStateRoot resolves this service's own state root — deliberately outside
// `~/.claude/state`, which belongs to the claude-wrapper daemon. It honours
// `XDG_STATE_HOME` exactly as the Python scripts do, so a Python-only move never leaves
// the daemon reading one directory while a script writes another.
//
// `HOME` is not read directly: with it unset the join would yield a relative path, and
// every writer would then resolve its store against the caller's cwd. `os.UserHomeDir`
// falls back to the password database, which is what Python's `expanduser` does.
func defaultStateRoot() string {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "state", "claude-supervisor")
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor")
}
