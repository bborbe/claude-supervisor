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

// startCacheParseCase is one row of testdata/start_cache_parse_golden.jsonl.
//
// Each payload was fed to scripts/session-identity.py's _load_start_cache before the
// script is deleted, and Want is what that loader returned — except on the rows carrying
// a Divergence, where this port deliberately refuses an entry the Python kept. Those rows
// state the reason inline rather than hiding it behind a count.
type startCacheParseCase struct {
	Name       string                `json:"name"`
	Payload    string                `json:"payload"`
	Want       map[string][2]float64 `json:"want"`
	Note       string                `json:"note"`
	Divergence string                `json:"divergence"`
}

// TestParseStartCacheParity asserts parseStartCache against the Python loader's output.
//
// Two properties are the point, and both were broken by the decode this replaces:
//
//   - **One bad entry must not discard the good ones.** Decoding straight into
//     map[string][]json.Number fails the WHOLE unmarshal on the first value it cannot fit,
//     so a single stray entry blanked the cache and every pid re-probed through `ps` — the
//     load spike the cache exists to prevent. The rows marked with a Note are exactly the
//     cases where that decode returned {}.
//   - **An entry must never be immortal.** `read_at` is compared as `now - read_at > ttl`.
//     With +Inf that difference is -Inf and with NaN it is NaN; both compare false against
//     any ttl, so the entry never expires and a recycled pid reads LIVE forever — the
//     failure this module exists to prevent. The Python keeps both; this refuses both.
//
// The absent-and-unreadable path is not covered here because it lives in loadStartCache's
// os.ReadFile guard, which this change did not touch — and loadStartCache memoises through
// a sync.Once, so a table over files could not re-read anyway.
func TestParseStartCacheParity(t *testing.T) {
	f, err := os.Open("testdata/start_cache_parse_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []startCacheParseCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c startCacheParseCase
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
			got := parseStartCache([]byte(c.Payload))
			if len(got) != len(c.Want) {
				t.Fatalf("parseStartCache(%s) returned %d entries, want %d (%v vs %v)",
					c.Name, len(got), len(c.Want), got, c.Want)
			}
			for key, want := range c.Want {
				pid, err := strconv.Atoi(key)
				if err != nil {
					t.Fatalf("bad golden key %q: %v", key, err)
				}
				entry, ok := got[pid]
				if !ok {
					t.Fatalf("parseStartCache(%s) missing pid %d, got %v", c.Name, pid, got)
				}
				if entry.Start != int64(want[0]) || entry.ReadAt != want[1] {
					t.Fatalf("parseStartCache(%s)[%d] = {%d, %v}, want {%d, %v}",
						c.Name, pid, entry.Start, entry.ReadAt, int64(want[0]), want[1])
				}
			}
		})
	}
}
