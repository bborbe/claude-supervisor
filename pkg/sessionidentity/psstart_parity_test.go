// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// psStartCase is one row of testdata/ps_start_golden.jsonl, captured from
// scripts/session-identity.py's _ps_starts by stubbing `subprocess.run` to return the
// recorded `ps` output — the parser is inline in that function and reachable no other way.
//
// WantCTime is the lstart string the Python parsed, NOT an epoch. The epoch would be
// host-dependent: `ps` prints in the host's zone and both writers read it as local, so a
// fixture holding an absolute epoch passes in one timezone and fails in another. Pinning
// the string keeps the assertion about which line and which fields were chosen — the part
// that can actually be wrong — while leaving the zone to the host, where both agree.
type psStartCase struct {
	Name      string `json:"name"`
	PSOutput  string `json:"ps_output"`
	WantOK    bool   `json:"want_ok"`
	WantCTime string `json:"want_ctime"`
}

// TestParsePSStartParity asserts parsePSStart against the Python's own parse.
//
// The refusals are the point. A line whose first field is not all digits is skipped, because
// `ps` prints a header or an error message on some paths and neither is a pid; a line whose
// remainder is not a ctime is skipped too. A skipped line is the SAFE direction — the caller
// reads "no answer" as UNKNOWN, and UNKNOWN licenses no resume — whereas inventing a start
// time is the one answer that lets a caller resume onto a live session.
//
// ⚠️ **The zone asymmetry is why this function exists alongside RecordStartEpoch.** `ps`
// prints LOCAL; a registry record's `procStart` is UTC. The two are never string-comparable,
// and a port that read this side as UTC would shift every live session by the host offset —
// the same defect the `RecordStartEpoch` fixture pins from the other side.
func TestParsePSStartParity(t *testing.T) {
	f, err := os.Open("testdata/ps_start_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []psStartCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c psStartCase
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
			got, ok := parsePSStart(c.PSOutput)
			if ok != c.WantOK {
				t.Fatalf("parsePSStart(%q) ok = %v, want %v", c.PSOutput, ok, c.WantOK)
			}
			if !ok {
				return
			}
			want, err := time.ParseInLocation(ctimeLayout, c.WantCTime, time.Local)
			if err != nil {
				t.Fatalf("bad golden ctime %q: %v", c.WantCTime, err)
			}
			if got != want.Unix() {
				t.Fatalf("parsePSStart(%q) = %d, want %d (%s local)", c.PSOutput, got, want.Unix(), c.WantCTime)
			}
		})
	}
}
