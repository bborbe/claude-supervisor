// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

// psStartsSeed is one pre-seeded cache entry, expressed as an AGE rather than an absolute
// read_at: a fixture holding a timestamp would expire as the clock moved, so the test
// derives read_at from now instead. The ages are chosen either side of the TTL — 0 is
// servable, 10000 is not.
type psStartsSeed struct {
	PID        int     `json:"pid"`
	Start      int64   `json:"start"`
	AgeSeconds float64 `json:"age_seconds"`
}

// psStartsOrchestrationCase is one row of testdata/ps_starts_orchestration_golden.jsonl,
// captured from scripts/session-identity.py's _ps_starts.
//
// The pids are all 999999 — a pid that cannot exist — so every row that reaches `ps`
// gets an empty answer deterministically, with no stubbing and no dependence on what the
// host happens to be running.
type psStartsOrchestrationCase struct {
	Name         string           `json:"name"`
	PIDs         []int            `json:"pids"`
	Refresh      bool             `json:"refresh"`
	Seed         []psStartsSeed   `json:"seed"`
	PastDeadline bool             `json:"past_deadline"`
	Want         map[string]int64 `json:"want"`
}

// TestPSStartsOrchestrationParity asserts psStarts' four orchestration branches against
// the Python's own answers. #1460 covered the `ps` parse; this covers the logic around it,
// which is where the cost and the safety both live:
//
//   - **warm-hit** is served from the cache and never spawns `ps`. That is the whole point
//     of the store: a cached start time inside the TTL costs nothing.
//   - **expired-entry** re-reads through `ps` and, for a pid that no longer exists, simply
//     omits it. Absence is the safe direction — the caller reads it as UNKNOWN, and UNKNOWN
//     licenses no resume.
//   - **refresh-bypasses-cache** is the one branch that must NOT trust the cache, and it
//     exists for a specific reason: a cached value is whatever process LAST held that pid,
//     so inside the TTL a recycled pid hands back the dead holder's start time. A mismatch
//     is a NEGATIVE, which would be published as ABSENT for a session that is alive.
//   - **deadline-past** stops before spending anything and answers nothing, rather than
//     running the probe past its own bound. Stopping early leaves pids unanswered, which is
//     again the safe direction.
//
// Every row that reaches `ps` uses pid 999999 so the outcome does not depend on the host.
func TestPSStartsOrchestrationParity(t *testing.T) {
	f, err := os.Open("testdata/ps_starts_orchestration_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []psStartsOrchestrationCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c psStartsOrchestrationCase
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
			// ⚠️ The store is a PROCESS-GLOBAL behind a sync.Once, so without this reset
			// every subtest would read the first subtest's map — which is exactly how the
			// first version of this test failed: `expired-entry` and `deadline-past` both
			// came back serving a start time no row had seeded. The test owns the memo it
			// depends on.
			startCacheOnce = sync.Once{}
			startCache = nil
			t.Setenv("SUPERVISOR_START_CACHE", filepath.Join(t.TempDir(), "cache.json"))

			if len(c.Seed) > 0 {
				seeded := make(map[int]cacheEntry, len(c.Seed))
				now := time.Now().Unix()
				for _, s := range c.Seed {
					seeded[s.PID] = cacheEntry{Start: s.Start, ReadAt: float64(now) - s.AgeSeconds}
				}
				saveStartCache(seeded)
			}

			// ⚠️ The fixture's determinism rests on pid 999999 being FREE. That holds on
			// macOS (pid_max is 99999) but NOT necessarily on a Linux CI runner, where
			// pid_max can be 4194304 — so the premise is asserted here rather than assumed.
			// If it ever breaks, this fails loudly instead of the rows quietly passing for
			// the wrong reason.
			for _, pid := range c.PIDs {
				if pidIsLive(pid) {
					t.Fatalf("fixture premise broken: pid %d is LIVE on this host, so this row "+
						"cannot prove anything — pick a pid above the platform's pid_max", pid)
				}
			}

			deadline := time.Now().Add(time.Minute)
			if c.PastDeadline {
				deadline = time.Now().Add(-time.Second)
			}

			got := psStarts(c.PIDs, c.Refresh, deadline)
			if len(got) != len(c.Want) {
				t.Fatalf("psStarts(%v, refresh=%v) returned %d entries, want %d (%v vs %v)",
					c.PIDs, c.Refresh, len(got), len(c.Want), got, c.Want)
			}
			for pid, want := range c.Want {
				var wantPID int
				for _, p := range c.PIDs {
					if strconv.Itoa(p) == pid {
						wantPID = p
					}
				}
				entry, ok := got[wantPID]
				if !ok {
					t.Fatalf("psStarts(%v) missing pid %d, got %v", c.PIDs, wantPID, got)
				}
				if entry != want {
					t.Fatalf("psStarts(%v)[%d] = %d, want %d", c.PIDs, wantPID, entry, want)
				}
			}
		})
	}
}

// pidIsLive reports whether any process holds pid. It exists only so the test can assert
// its own determinism premise rather than trusting a comment.
func pidIsLive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
