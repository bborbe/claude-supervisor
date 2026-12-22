// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStateDirHonoursXDGStateHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "/xdg")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	want := filepath.Join("/xdg", "claude-supervisor", "keeper-census")
	if got := StateDir(); got != want {
		t.Fatalf("StateDir = %q, want %q", got, want)
	}
	if got := EpisodesPath(); got != filepath.Join(want, "episodes.json") {
		t.Fatalf("EpisodesPath = %q", got)
	}
}

func TestStateDirDefaultsUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	want := filepath.Join(home, ".local", "state", "claude-supervisor", "keeper-census")
	if got := StateDir(); got != want {
		t.Fatalf("StateDir = %q, want %q", got, want)
	}
}

func TestStateDirHonoursOverride(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/xdg")
	t.Setenv("KEEPER_CENSUS_DIR", "/override/keeper")
	if got := StateDir(); got != "/override/keeper" {
		t.Fatalf("StateDir = %q", got)
	}
	if got := LegacyEpisodesPath(); got != "" {
		t.Fatalf("LegacyEpisodesPath with explicit override = %q, want empty", got)
	}
}

func TestLegacyEpisodesPathUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	want := filepath.Join(home, ".claude", "state", "keeper-census", "episodes.json")
	if got := LegacyEpisodesPath(); got != want {
		t.Fatalf("LegacyEpisodesPath = %q, want %q", got, want)
	}
}

func TestLoadEpisodesFallsBackToLegacy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	legacy := LegacyEpisodesPath()
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatalf("mkdir legacy: %v", err)
	}
	if err := os.WriteFile(legacy, []byte(`{"red":{"since":1,"item":"i","day":0}}`), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	got := LoadEpisodes(EpisodesPath())
	if got["red"] == nil {
		t.Fatalf("LoadEpisodes did not read the legacy record: %v", got)
	}
}

func TestLoadEpisodesPrefersMovedOverLegacy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	moved := EpisodesPath()
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatalf("mkdir moved: %v", err)
	}
	if err := os.WriteFile(moved, []byte(`{"red":{"since":2,"item":"m","day":1}}`), 0o600); err != nil {
		t.Fatalf("write moved: %v", err)
	}
	legacy := LegacyEpisodesPath()
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatalf("mkdir legacy: %v", err)
	}
	if err := os.WriteFile(legacy, []byte(`{"red":{"since":1,"item":"l","day":0}}`), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	got := LoadEpisodes(moved)
	red, ok := got["red"].(map[string]any)
	if !ok || red["item"] != "m" {
		t.Fatalf("LoadEpisodes = %v, want moved record", got)
	}
}

func TestSaveEpisodesRefusesEmptyPath(t *testing.T) {
	if SaveEpisodes("", map[string]any{"red": map[string]any{"since": 1.0}}) {
		t.Fatal("SaveEpisodes with empty path = true, want false")
	}
}

func TestLoadEpisodesEmptyPathIsEmpty(t *testing.T) {
	if got := LoadEpisodes(""); len(got) != 0 {
		t.Fatalf("LoadEpisodes(\"\") = %v, want empty", got)
	}
}

func TestSaveEpisodesEmptyRemovesLegacyToo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("KEEPER_CENSUS_DIR", "")
	moved := EpisodesPath()
	legacy := LegacyEpisodesPath()
	for _, path := range []string{moved, legacy} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(`{"red":{}}`), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	if !SaveEpisodes(moved, map[string]any{}) {
		t.Fatal("SaveEpisodes(empty) = false, want true")
	}
	for _, path := range []string{moved, legacy} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still exists after empty save: %v", path, err)
		}
	}
}
