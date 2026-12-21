// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closerdailyreading

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDefaultRootDir pins the root resolution the shipped invocation depends on.
//
// ⚠️ The hook writes its records under this service's own state root
// (`$XDG_STATE_HOME/claude-supervisor/closer-gate-lint`, else
// `~/.local/state/claude-supervisor/closer-gate-lint`), and both the override and the
// tilde expansion are on the production path — a reading that skipped either would look
// in the wrong directory, find nothing, and exit 3 on every day. That is the same class
// of defect as `#1427`'s unexpanded scripts dir, so it is pinned here rather than left
// to the fixture runs, which always pass an absolute `--root`.
func TestDefaultRootDir(t *testing.T) {
	t.Run("the hook's own override wins", func(t *testing.T) {
		got := DefaultRootDir(func(name string) string {
			if name == DefaultRootEnv {
				return "/somewhere/else"
			}
			return ""
		})
		if got != "/somewhere/else" {
			t.Fatalf("DefaultRootDir = %q, want the override", got)
		}
	})

	t.Run("an unset or empty override falls back to the default", func(t *testing.T) {
		for _, environ := range []func(string) string{
			func(string) string { return "" },
			nil,
		} {
			if got := DefaultRootDir(environ); got != DefaultRoot {
				t.Fatalf("DefaultRootDir = %q, want %q", got, DefaultRoot)
			}
		}
	})

	t.Run("XDG_STATE_HOME moves the default to the service root", func(t *testing.T) {
		got := DefaultRootDir(func(name string) string {
			if name == "XDG_STATE_HOME" {
				return "/xdg/state"
			}
			return ""
		})
		if want := filepath.Join("/xdg/state", "claude-supervisor", "closer-gate-lint"); got != want {
			t.Fatalf("DefaultRootDir = %q, want %q", got, want)
		}
	})

	t.Run("the default's tilde expands to the home directory", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatalf("home dir: %v", err)
		}
		got := expandHome(DefaultRoot)
		if got != filepath.Join(home, ".local/state/claude-supervisor/closer-gate-lint") {
			t.Fatalf("expandHome(%q) = %q, want it under %q", DefaultRoot, got, home)
		}
	})
}
