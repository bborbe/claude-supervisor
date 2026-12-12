// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// readEntriesCase is one row of testdata/read_entries_golden.jsonl, captured from
// scripts/session-identity.py's read_registry_entries before the script is deleted.
//
// Files is nil for "the directory does not exist"; an empty map is an existing but
// empty directory — two states the Python distinguishes (`None` vs `[]`) and so must
// this port.
type readEntriesCase struct {
	Name          string            `json:"name"`
	Files         map[string]string `json:"files"`
	WantOK        bool              `json:"want_ok"`
	WantCount     int               `json:"want_count"`
	WantSessionID []string          `json:"want_session_ids"`
	Note          string            `json:"note"`
	Divergence    string            `json:"divergence"`
}

// TestReadEntriesParity asserts Registry.ReadEntries against the Python's answers.
//
// This is the LIST view beside Read's dict, and the two exist because they answer
// different questions. Three properties carry the test:
//
//   - **A half-written entry is skipped, not fatal.** The good record beside it survives —
//     the same "one bad entry must not blank the rest" rule slice 4 established for the
//     cache, applied here to the registry.
//   - **Two files claiming one session id are PRESERVED as two entries.** Read's dict
//     collapses them, which is right for a liveness verdict; this view must not, because
//     `restart-worker.py` refuses when two entries claim one id, and a caller that needs
//     to see the collision cannot be served by the dict.
//   - **A missing directory is `ok=false`, an empty one is `ok=true` with no entries.**
//     "Could not tell" and "there is nothing" are different answers.
//
// ⚠️ **One recorded divergence, not a defect to fix silently:** the Python APPENDS a
// non-dict record — it has no `.get` in this function — while Go's `Record.Data` is
// `map[string]any`, so `readJSON` cannot hold a list and skips it. A non-dict registry
// record is malformed and skipping is the safe direction, but the two readers disagree
// and the fixture says so rather than hiding it behind a passing count.
func TestReadEntriesParity(t *testing.T) {
	f, err := os.Open("testdata/read_entries_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []readEntriesCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c readEntriesCase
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

			records, ok := NewRegistry(dir).ReadEntries()
			if ok != c.WantOK {
				t.Fatalf("ReadEntries ok = %v, want %v", ok, c.WantOK)
			}
			if len(records) != c.WantCount {
				t.Fatalf("ReadEntries returned %d entries, want %d (%v)", len(records), c.WantCount, records)
			}
			for i, wantID := range c.WantSessionID {
				got, _ := records[i].Data["sessionId"].(string)
				if got != wantID {
					t.Fatalf("entry %d sessionId = %q, want %q", i, got, wantID)
				}
			}
		})
	}
}
