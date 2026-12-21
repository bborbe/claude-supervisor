// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package statehome_test

import (
	"path/filepath"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

func TestServiceStateDirHonoursXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/xdg")
	if got := statehome.ServiceStateDir("sweep-gate"); got != "/xdg/claude-supervisor/sweep-gate" {
		t.Fatalf("got %q", got)
	}
}

func TestServiceStateDirDefaultsUnderHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := filepath.Join(home, ".local", "state", "claude-supervisor", "sweep-gate")
	if got := statehome.ServiceStateDir("sweep-gate"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestServiceStateRootEmptyOnXDG(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/xdg")
	if got := statehome.ServiceStateRoot(); got != "/xdg/claude-supervisor" {
		t.Fatalf("got %q", got)
	}
}
