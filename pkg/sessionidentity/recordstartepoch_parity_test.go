// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

// recordStartEpochCase is one row of testdata/record_start_epoch_golden.jsonl, captured
// from scripts/session-identity.py (_record_start_epoch) before the script is deleted.
//
// Want is the Python's own return value: epoch seconds, or nil for "absent or
// unparseable". WantOK carries that nil/not-nil distinction because Go returns a
// second `bool` rather than a nullable int.
type recordStartEpochCase struct {
	Name      string `json:"name"`
	ProcStart string `json:"proc_start"`
	Want      int64  `json:"want"`
	WantOK    bool   `json:"want_ok"`
}

// TestRecordStartEpochParity asserts RecordStartEpoch against the Python's own output.
//
// The refusal rows are the point, not the happy path. This function decides whether a
// registry record still describes the process holding its pid, and the two failure
// directions are not symmetric:
//
//   - Returning an epoch for an unparseable procStart makes a recycled pid read as a
//     DIFFERENT process — a live session is declared dead.
//   - Returning "absent" for a parseable one makes the caller answer `cannot-tell`,
//     which is the safe direction: it licenses no second writer.
//
// So every malformed shape here (`garbage`, `bad-month`, `day-out-of-range`,
// `month-out-of-range`, `missing-year`, `empty`, `whitespace-only`) must come back
// not-ok, and the five well-formed shapes must come back with the exact epoch the
// Python produced.
//
// ⚠️ **The UTC tag is the whole fix, and the fixture is where it is pinned.** `procStart`
// is UTC while `ps -o lstart=` is LOCAL; on a CEST host the two differ by exactly +02:00
// for every live entry, so a raw string compare reports every LIVE session as a mismatch.
// Go parses with time.UTC explicitly, so the epochs below are host-timezone-independent —
// a fixture that passed on a UTC machine and failed on a CEST one would mean the tag had
// been lost.
//
// One arm of the Python has no Go counterpart and is not a gap: `not isinstance(proc_start,
// str)` is enforced by the signature here, so a non-string cannot reach this function.
func TestRecordStartEpochParity(t *testing.T) {
	f, err := os.Open("testdata/record_start_epoch_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []recordStartEpochCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c recordStartEpochCase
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
			got, ok := RecordStartEpoch(c.ProcStart)
			if ok != c.WantOK {
				t.Fatalf("RecordStartEpoch(%q) ok = %v, want %v", c.ProcStart, ok, c.WantOK)
			}
			if got != c.Want {
				t.Fatalf("RecordStartEpoch(%q) = %d, want %d", c.ProcStart, got, c.Want)
			}
		})
	}
}
