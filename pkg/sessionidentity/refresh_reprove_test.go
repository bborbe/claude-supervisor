// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests cover the branch slice 10 deliberately left open: the `refresh=True`
// re-prove of a MISMATCH. It is the safety-critical arm, because a cached value is
// whatever process LAST held that pid — so inside the TTL a recycled pid hands back the
// dead holder's start time, and a mismatch is a NEGATIVE, which would be published as
// ABSENT for a session that is alive.
//
// ⚠️ **Every row needs a REAL occupied pid.** `Read` gates the whole liveness pass on
// `os.kill(pid, 0)`; a fabricated pid is never occupied, so the record is written
// `alive: false` and `psRunner` is never called at all. That is how the first version of
// this file failed — four rows, all red, none of them reaching the branch they test.
//
// ⚠️ **`psRunner` is a package-level var.** Every test here restores it in `t.Cleanup`
// and none may run in parallel, or two tests race on it and the failure is intermittent.

// installRunner swaps the ps seam for one test and returns a counter of its calls. The
// counter is what makes "a match is NOT re-proved" falsifiable: a port that re-proves
// matches returns identical `alive` values, so only the count distinguishes them.
func installRunner(t *testing.T, fn func(pid int, call int) (string, bool)) *int64 {
	t.Helper()
	original := psRunner
	var calls int64
	t.Cleanup(func() { psRunner = original })
	psRunner = func(pid int, timeout time.Duration) (string, bool) {
		return fn(pid, int(atomic.AddInt64(&calls, 1)))
	}
	return &calls
}

// startPair is one instant formatted the two ways the code reads it: `procStart` is UTC
// and `ps` output is LOCAL. Deriving both from one value keeps these tests
// host-timezone independent — a hand-written pair only matches in the zone it was written
// in, which is how slice 10's first match case passed locally and failed on the UTC runner.
func startPair() (procStart, psText string) {
	instant := time.Date(2026, 9, 30, 15, 18, 21, 0, time.UTC)
	return instant.Format(ctimeLayout), instant.Local().Format(ctimeLayout)
}

// seedCache writes a start store and resets the memo that fronts it.
//
// ⚠️ The store sits behind a `sync.Once`; without the reset the next read serves whatever
// the PREVIOUS test seeded — the failure that made slice 8 return a start time no row had
// written.
func seedCache(t *testing.T, entries map[int]cacheEntry) {
	t.Helper()
	t.Setenv("SUPERVISOR_START_CACHE", filepath.Join(t.TempDir(), "cache.json"))
	saveStartCache(entries)
	startCacheOnce = sync.Once{}
	startCache = nil
}

// TestRefreshReprovesMismatch is the row this slice exists for: a cached start that does
// NOT match the record is re-proved UNCACHED, and when the re-read agrees with the record
// the session is alive.
//
// Three-way setup: the seeded cache holds a WRONG start, while the record's `procStart` and
// the runner's raw `ps` text both describe the TRUE instant. Pass 1 answers wrongly from
// cache; the refresh pass answers correctly.
func TestRefreshReprovesMismatch(t *testing.T) {
	pid := os.Getpid()
	procStart, psText := startPair()

	seedCache(t, map[int]cacheEntry{pid: {Start: 1, ReadAt: float64(time.Now().Unix())}})

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{
		"sessionId": "s1", "pid": pid, "procStart": procStart,
	})

	calls := installRunner(t, func(p int, _ int) (string, bool) {
		return fmt.Sprintf("  %d %s\n", p, psText), true
	})

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	entry, present := got["s1"]
	if !present {
		t.Fatalf("Read missing s1, got %v", got)
	}
	if entry.Alive == nil {
		t.Fatalf("alive = nil, want true — the re-prove should have confirmed the record")
	}
	if !*entry.Alive {
		t.Fatalf("alive = false, want true — the cached mismatch was not overturned")
	}
	if *calls == 0 {
		t.Fatalf("psRunner never called — the mismatch was served from cache without a re-prove")
	}
}

// TestRefreshReReadFailureIsNil covers the arm where the re-read fails after the entry was
// dropped: the pid is unanswered, and that must be `nil` (cannot tell), never `false` (dead).
func TestRefreshReReadFailureIsNil(t *testing.T) {
	pid := os.Getpid()
	procStart, _ := startPair()

	seedCache(t, map[int]cacheEntry{pid: {Start: 1, ReadAt: float64(time.Now().Unix())}})

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{
		"sessionId": "s1", "pid": pid, "procStart": procStart,
	})

	installRunner(t, func(_ int, _ int) (string, bool) { return "", false })

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	entry := got["s1"]
	if entry.Alive != nil {
		t.Fatalf("alive = %v, want nil — a failed re-read is 'cannot tell', never a verdict", *entry.Alive)
	}
}

// TestMatchIsNotReproved pins the deliberate asymmetry: only a MISMATCH is re-proved, so a
// matching record costs ZERO `ps` calls. A port that re-proves matches would pass every
// other row in this file.
func TestMatchIsNotReproved(t *testing.T) {
	pid := os.Getpid()
	procStart, psText := startPair()

	recorded, ok := RecordStartEpoch(procStart)
	if !ok {
		t.Fatalf("fixture procStart did not parse")
	}
	seedCache(t, map[int]cacheEntry{pid: {Start: recorded, ReadAt: float64(time.Now().Unix())}})

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{
		"sessionId": "s1", "pid": pid, "procStart": procStart,
	})

	calls := installRunner(t, func(p int, _ int) (string, bool) {
		return fmt.Sprintf("  %d %s\n", p, psText), true
	})

	got, _ := NewRegistry(dir).Read()
	entry := got["s1"]
	if entry.Alive == nil || !*entry.Alive {
		t.Fatalf("alive = %v, want true", entry.Alive)
	}
	if *calls != 0 {
		t.Fatalf("psRunner called %d time(s), want 0 — a MATCH must not be re-proved", *calls)
	}
}

// TestBudgetExhaustionIsNil covers the shared `_PS_BUDGET` deadline: the first pass spends
// it, so a later pid is unanswered and answers `nil`.
//
// ⚠️ `SUPERVISOR_PS_BUDGET=0` does NOT work — `envFloat` returns the default for
// `value <= 0`, so zero silently becomes 20 s. A small POSITIVE budget is required.
// ⚠️ The budget must be large enough to survive the cache read that precedes the loop — at
// 50 ms BOTH pids were stranded, because `loadStartCache` spent the budget before the first
// `ps` call. 500 ms against a 900 ms sleep leaves the first answered and the second stranded.
// ⚠️ A warm cache would not work either: a cache hit spends nothing, so the refresh pass
// would still get a fresh budget.
func TestBudgetExhaustionIsNil(t *testing.T) {
	t.Setenv("SUPERVISOR_PS_BUDGET", "0.5")
	seedCache(t, map[int]cacheEntry{})

	// Two REAL pids: this process, and a child that is alive while we read.
	child := exec.Command("sleep", "5")
	if err := child.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _, _ = child.Process.Wait() })

	dir := filepath.Join(t.TempDir(), "sessions")
	// ⚠️ Both records carry a `procStart`, or `pidIdentity` answers nil for BOTH and the
	// row cannot distinguish "stranded by the budget" from "no identity to compare".
	procStart, psText := startPair()
	writeRecord(t, dir, "1.json", map[string]any{"sessionId": "s1", "pid": os.Getpid(), "procStart": procStart})
	writeRecord(t, dir, "2.json", map[string]any{"sessionId": "s2", "pid": child.Process.Pid, "procStart": procStart})

	// Sleep on the FIRST call only, so the budget is spent whichever pid is ordered first.
	installRunner(t, func(pid int, call int) (string, bool) {
		if call == 1 {
			time.Sleep(900 * time.Millisecond) // longer than the 500 ms budget
		}
		return fmt.Sprintf("  %d %s\n", pid, psText), true
	})

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	unanswered := 0
	for _, sid := range []string{"s1", "s2"} {
		if entry, present := got[sid]; present && entry.Alive == nil {
			unanswered++
		}
	}
	if unanswered != 1 {
		t.Fatalf("unanswered = %d, want exactly 1 — the budget should strand one pid and answer the other; got %v", unanswered, got)
	}
}
