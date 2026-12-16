// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package statehome resolves this service's own state root the way the Python
// scripts do: `$XDG_STATE_HOME/claude-supervisor`, else
// `~/.local/state/claude-supervisor`, with `~` resolved like Python's
// `os.path.expanduser` — `$HOME` first, then the password database.
package statehome

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// HomeDir resolves the user's home directory: $HOME first, then the password
// database, matching Python's os.path.expanduser when HOME is unset.
func HomeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	current, err := user.Current()
	if err != nil {
		return "", err
	}
	if current.HomeDir == "" {
		return "", os.ErrNotExist
	}
	return current.HomeDir, nil
}

// ServiceStateRoot is this service's own state root, outside `~/.claude/state`.
// Empty when the home directory cannot be resolved.
func ServiceStateRoot() string {
	if base := ExpandHome(os.Getenv("XDG_STATE_HOME")); base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	home, err := HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor")
}

// ExpandHome resolves a leading `~` against HomeDir the way Python's
// os.path.expanduser does. Other paths are returned unchanged.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := HomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// ServiceStateDir is the state path for name under the service state root.
// Empty when the home directory cannot be resolved.
func ServiceStateDir(name string) string {
	root := ServiceStateRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, name)
}
