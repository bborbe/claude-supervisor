// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFallsBackToLegacyRoot(t *testing.T) {
	dir := t.TempDir()
	oldRoot, oldLegacy := Root, LegacyRoot
	defer func() { Root, LegacyRoot = oldRoot, oldLegacy }()
	Root = filepath.Join(dir, "new")
	LegacyRoot = filepath.Join(dir, "old")
	if err := os.MkdirAll(LegacyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"session_id":"sid-1","items":[{"id":"i1","kind":"asked-of-you","state":"open","summary":"x"}]}`
	if err := os.WriteFile(filepath.Join(LegacyRoot, "sid-1.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := Load("sid-1", func() string { return "2026-01-01T00:00:00Z" })
	if err != nil {
		t.Fatal(err)
	}
	items, _ := data["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 legacy item, got %d", len(items))
	}
	if _, err := os.Stat(filepath.Join(LegacyRoot, "sid-1.json")); err != nil {
		t.Fatalf("legacy file must stay untouched: %v", err)
	}
}
