// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testEngine(t *testing.T) *engine {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		Home:             root,
		StateDir:         filepath.Join(root, "state"),
		ObsidianRoot:     filepath.Join(root, "obsidian"),
		SessionsDir:      filepath.Join(root, "sessions"),
		ProjectsDir:      filepath.Join(root, "projects"),
		WatcherDir:       filepath.Join(root, "watcher"),
		CauseStateDir:    filepath.Join(root, "causes"),
		PersonalVault:    filepath.Join(root, "obsidian", "private-personal"),
		WorkerManagerDir: filepath.Join(root, "worker-manager"),
		PostedCloserTTL:  1000000000000,
		Now:              time.Now,
	}
	return newEngine(cfg)
}

// TestStateOfShellAliveStates covers the three-state alive verdict: only a
// proven-dead process is a bare shell, a live one is working, and unknown
// falls through to idle.
func TestStateOfShellAliveStates(t *testing.T) {
	e := testEngine(t)
	yes, no := true, false
	cases := []struct {
		name   string
		alive  *bool
		want   string
		reason string
	}{
		{"alive-true-working", &yes, STATE_WORKING, ""},
		{"alive-false-bare-shell", &no, STATE_UNCLASSIFIED, "bare shell"},
		{"alive-nil-falls-through", nil, STATE_UNCLASSIFIED, "idle with no ask"},
	}
	for _, test := range cases {
		state, reason := e.stateOf("shell", "", "", "", "", nil, nil, true, false, "", test.alive, nil)
		if state != test.want || reason != test.reason {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", test.name, state, reason, test.want, test.reason)
		}
	}
}

// TestReclassifyIdlePostedCloser covers the posted-closer identity rule: a
// closer equal to the posted one stays idle, a different one promotes.
func TestReclassifyIdlePostedCloser(t *testing.T) {
	e := testEngine(t)
	project := filepath.Join(e.cfg.ProjectsDir, "proj")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"👤 You: approve: already posted"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "s1.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	posted := `{"ts": 1700000000, "closer": "approve: already posted"}`
	if err := os.WriteFile(filepath.Join(e.cfg.StateDir, "s1.posted.json"), []byte(posted), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := Record{SessionID: "s1", Kind: "idle", Pane: "1", PanePresent: true}
	if got := e.reclassifyIdle(rec); got.Kind != "idle" {
		t.Errorf("posted closer should keep idle, got %q", got.Kind)
	}
	if err := os.WriteFile(filepath.Join(e.cfg.StateDir, "s1.posted.json"),
		[]byte(`{"ts": 1700000000, "closer": "approve: other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := e.reclassifyIdle(rec); got.Kind != "question" {
		t.Errorf("different closer should promote, got %q", got.Kind)
	}
}

// TestPaneReadRefusalTimeout pins the timeout wording separately from the
// unreadable one, which a fixture cannot reach without sleeping 150 s.
func TestPaneReadRefusalTimeout(t *testing.T) {
	want := "WezTerm pane list slow — neither attempt answered within 120 s then 30 s, " +
		"so no session can be proven live. The socket is not proven dead; it is too slow " +
		"to certify. Refusing to print a sweep that would read as an empty fleet."
	if got := paneReadRefusal(paneFailTimeout); got != want {
		t.Errorf("timeout refusal:\ngot  %q\nwant %q", got, want)
	}
}

// TestQuoteableLengthFloor pins the 12-rune floor on class B's mechanical test.
func TestQuoteableLengthFloor(t *testing.T) {
	if quoteable("# Tasks\n- [ ] do it\n", []string{"do it"}) {
		t.Error("a short option must not make a gate quoteable")
	}
	if !quoteable("# Tasks\n- [ ] the long enough option\n", []string{"the long enough option"}) {
		t.Error("a long quoted option should make a gate quoteable")
	}
}
