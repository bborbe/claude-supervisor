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
func defaultStateRoot() string {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "state", "claude-supervisor")
}
