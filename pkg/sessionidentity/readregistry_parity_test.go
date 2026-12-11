// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readRegistryCase is one row of testdata/read_registry_golden.jsonl, captured from
// scripts/session-identity.py's read_registry before the script is deleted.
//
// Files nil means the directory does not exist; an empty map is an existing empty
// directory — the Python distinguishes `None` from `{}` and so must this port.
type readRegistryCase struct {
	Name       string            `json:"name"`
	Files      map[string]string `json:"files"`
	WantOK     bool              `json:"want_ok"`
	WantKeys   []string          `json:"want_keys"`
	WantAlive  map[string]*bool  `json:"want_alive"`
	Note       string            `json:"note"`
	Divergence string            `json:"divergence"`
}

// TestReadRegistryParity asserts Registry.Read against the Python's answers.
//
// `alive` is the load-bearing output and it is a THREE-state. The distinction the whole
// module exists to protect is here: `false` withholds a resume, `nil` is "cannot tell" and
// must never be read as death, and only a proven match yields `true`. The rows below pin
// the two negative states that are easy to collapse into one:
//
//   - a DEAD pid is `false` — the pid is gone, so identity is decided;
//   - a LIVE pid with no `procStart` is `nil` — the pid is occupied but the record cannot
//     say by whom, and that is not the same answer.
//
// ⚠️ **`ok=false` covers "could not tell", not "nothing there":** a missing directory and a
// path that is a file both answer `false`, while an empty directory answers `true` with no
// entries. Collapsing those would turn an unreadable registry into an empty fleet.
//
// ⚠️ **One row cannot fail, and that is stated rather than hidden:** a non-dict record is
// skipped by `readJSON` (its target is `map[string]any`), so `ok=false` is unreachable for
// it — the assertion is only that the good neighbour survives. The Python appends the
// record instead; that is a documented divergence, not a Go behaviour to reproduce.
func TestReadRegistryParity(t *testing.T) {
	f, err := os.Open("testdata/read_registry_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []readRegistryCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c readRegistryCase
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden file is empty")
	}

	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sessions")
			if c.Files != nil {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				for name, body := range c.Files {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
						t.Fatalf("write %s: %v", name, err)
					}
				}
			}
			assertReadRegistry(t, NewRegistry(dir).Read, c.WantOK, c.WantKeys, c.WantAlive)
		})
	}
}

// TestReadRegistryAliveStates covers the two states a static fixture cannot express,
// because they need a pid that is genuinely occupied: this test's own.
//
// They are separate from the golden file rather than faked into it — a live pid is the one
// input that cannot be captured ahead of time, and pretending otherwise would produce rows
// that pass without exercising the branch.
func TestReadRegistryAliveStates(t *testing.T) {
	live := os.Getpid()

	t.Run("live-pid-no-procstart-is-nil", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "sessions")
		writeRecord(t, dir, "1.json", map[string]any{"sessionId": "s1", "pid": live})
		assertReadRegistry(t, NewRegistry(dir).Read, true, []string{"s1"}, map[string]*bool{"s1": nil})
	})

	t.Run("live-pid-mismatch-is-false", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "sessions")
		writeRecord(t, dir, "1.json", map[string]any{
			"sessionId": "s1", "pid": live, "procStart": "Wed Sep 30 17:18:21 2026",
		})
		no := false
		assertReadRegistry(t, NewRegistry(dir).Read, true, []string{"s1"}, map[string]*bool{"s1": &no})
	})

	t.Run("live-pid-match-is-true", func(t *testing.T) {
		// ⚠️ **Both sides are derived from ONE instant, never hardcoded.** `ps` prints LOCAL
		// and `procStart` is UTC, so a hand-written pair only matches in the timezone it was
		// written in — this test originally hardcoded a 2-hour offset and passed on a UTC+2
		// host while failing on the UTC CI runner. Deriving each side from the same epoch is
		// the only host-independent construction.
		instant := time.Date(2026, 9, 30, 15, 18, 21, 0, time.UTC)
		original := psRunner
		t.Cleanup(func() { psRunner = original })
		psRunner = func(pid int, timeout time.Duration) (string, bool) {
			return fmt.Sprintf("  %d %s\n", pid, instant.Local().Format(ctimeLayout)), true
		}
		dir := filepath.Join(t.TempDir(), "sessions")
		writeRecord(t, dir, "1.json", map[string]any{
			"sessionId": "s1", "pid": live, "procStart": instant.Format(ctimeLayout),
		})
		yes := true
		assertReadRegistry(t, NewRegistry(dir).Read, true, []string{"s1"}, map[string]*bool{"s1": &yes})
	})
}

func writeRecord(t *testing.T, dir, name string, rec map[string]any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func assertReadRegistry(
	t *testing.T,
	read func() (map[string]Entry, bool),
	wantOK bool,
	wantKeys []string,
	wantAlive map[string]*bool,
) {
	t.Helper()
	got, ok := read()
	if ok != wantOK {
		t.Fatalf("Read ok = %v, want %v", ok, wantOK)
	}
	if len(got) != len(wantKeys) {
		t.Fatalf("Read returned %d entries, want %d (%v)", len(got), len(wantKeys), got)
	}
	for _, key := range wantKeys {
		entry, present := got[key]
		if !present {
			t.Fatalf("Read missing %q, got %v", key, got)
		}
		want, checked := wantAlive[key]
		if !checked {
			continue
		}
		switch {
		case want == nil && entry.Alive != nil:
			t.Fatalf("%q alive = %v, want nil (cannot tell, never a verdict)", key, *entry.Alive)
		case want != nil && entry.Alive == nil:
			t.Fatalf("%q alive = nil, want %v", key, *want)
		case want != nil && *entry.Alive != *want:
			t.Fatalf("%q alive = %v, want %v", key, *entry.Alive, *want)
		}
	}
}
