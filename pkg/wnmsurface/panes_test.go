// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// stubWezterm puts a `wezterm` binary on PATH that emits the captured listing, or
// fails. This exercises the real exec + parse path rather than a monkeypatched
// call, which is the only way the golden proves anything about production.
func stubWezterm(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "wezterm")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestWeztermPanesMatchesGolden(t *testing.T) {
	listing, err := filepath.Abs(filepath.Join(goldenRoot, "wezterm_panes", "live-listing.json"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	stubWezterm(t, "#!/bin/sh\ncat "+listing+"\n")

	got, err := wnmsurface.WeztermPanes(context.Background())
	if err != nil {
		t.Fatalf("WeztermPanes: %v", err)
	}

	var want map[string]int
	raw, err := os.ReadFile(filepath.Join(goldenRoot, "wezterm_panes", "live-listing", "golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("pane count: got %d, want %d", len(got), len(want))
	}
	for id, wantID := range want {
		pane, ok := got[id]
		if !ok {
			t.Fatalf("pane %q missing", id)
		}
		if pane.PaneID != wantID {
			t.Fatalf("pane %q: got id %d, want %d", id, pane.PaneID, wantID)
		}
	}
}

func TestWeztermPanesFailingReadIsNil(t *testing.T) {
	stubWezterm(t, "#!/bin/sh\necho 'mux not running' >&2\nexit 1\n")

	got, err := wnmsurface.WeztermPanes(context.Background())
	if err == nil {
		t.Fatal("expected an error from a failing read")
	}
	// nil, not an empty map: a failed read cannot prove a pane is gone.
	if got != nil {
		t.Fatalf("expected nil map on failure, got %v", got)
	}
}
