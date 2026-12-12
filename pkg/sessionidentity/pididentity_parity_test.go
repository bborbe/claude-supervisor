// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// pidIdentityCase is one row of testdata/pid_identity_golden.jsonl, captured from
// scripts/session-identity.py's _pid_identity before the script is deleted.
//
// Want is a THREE-state: true, false, or nil. It is a pointer rather than a bool because
// "cannot tell" is a real answer here and must never collapse into either verdict.
type pidIdentityCase struct {
	Name       string           `json:"name"`
	PID        int              `json:"pid"`
	ProcStart  string           `json:"proc_start"`
	LiveStarts map[string]int64 `json:"live_starts"`
	Want       *bool            `json:"want"`
}

// TestPIDIdentityParity asserts pidIdentity against the Python's own answers.
//
// `os.kill(pid, 0)` asks only whether SOME process holds the pid — never whether it is
// THIS session's. A record that outlives its session plus a pid the OS has since recycled
// therefore reads LIVE for a session that is gone; the record's own `procStart` is the
// identity, and a mismatch is a different process wearing the same number. So:
//
//   - `match` is the only row that may answer TRUE.
//   - `mismatch` is a recycled pid and must answer FALSE — the verdict that stops a
//     resume landing on a live conversation.
//   - the four refusals answer nil, never false. **nil is "cannot tell" and must never be
//     read as death**: ABSENT is the one answer that permits a caller to resume, so it
//     needs evidence, not an absence of it. A port that returned false for an absent pid
//     would turn every unreadable record into a dead session.
//
// ⚠️ **The zone asymmetry is carried, not re-derived.** `procStart` is UTC (see
// `RecordStartEpoch`) while `liveStarts` values come from local `ps` (see `parsePSStart`).
// They are epoch seconds on both sides, so a genuine match compares equal regardless of
// zone — but the fixture's `match` row only works because the recorded epoch was derived
// from the same instant. Building it from a hand-written local string would silently make
// every row a mismatch, which is how this fixture was almost written.
func TestPIDIdentityParity(t *testing.T) {
	f, err := os.Open("testdata/pid_identity_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []pidIdentityCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c pidIdentityCase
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
			live := make(map[int]int64, len(c.LiveStarts))
			for key, value := range c.LiveStarts {
				pid, err := strconv.Atoi(key)
				if err != nil {
					t.Fatalf("bad fixture pid %q: %v", key, err)
				}
				live[pid] = value
			}

			got := pidIdentity(c.PID, c.ProcStart, live)
			switch {
			case c.Want == nil:
				if got != nil {
					t.Fatalf("pidIdentity(%d, %q) = %v, want nil (cannot tell, never a verdict)", c.PID, c.ProcStart, *got)
				}
			case got == nil:
				t.Fatalf("pidIdentity(%d, %q) = nil, want %v", c.PID, c.ProcStart, *c.Want)
			case *got != *c.Want:
				t.Fatalf("pidIdentity(%d, %q) = %v, want %v", c.PID, c.ProcStart, *got, *c.Want)
			}
		})
	}
}
