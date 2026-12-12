// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// The last three `read_registry` rows: a pid the process does not own, a pid that is
// gone, and a pid that is not an integer at all.
//
// ⚠️ Every row needs a REAL pid path — `Read` gates the liveness pass on `os.kill(pid, 0)`,
// so a fabricated pid never reaches the branch under test. And `psRunner` is a package var:
// each test restores it in `t.Cleanup` and none runs in parallel.

// TestPermissionErrorCountsAsOccupied pins the arm that is easiest to get wrong: a pid the
// process does not own is EPERM, not ESRCH — "exists but is not ours", which is LIFE, not
// death. Treating EPERM as unoccupied would report another user's live process as absent.
//
// ⚠️ **pid 1 is owned by root**, so this row only tests the EPERM path when the test itself
// is NOT root — under root `kill(1, 0)` succeeds and the row would silently exercise the
// success path instead. It skips rather than passing for the wrong reason.
func TestPermissionErrorCountsAsOccupied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: kill(1, 0) succeeds, so the EPERM path is unreachable")
	}
	if err := syscall.Kill(1, 0); !errors.Is(err, syscall.EPERM) {
		t.Skipf("kill(1, 0) = %v, want EPERM — the EPERM path is unreachable here", err)
	}

	installRunner(t, func(pid int, _ int) (string, bool) {
		return "", false // never reached: pid 1 carries no procStart, so identity is nil
	})

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{"sessionId": "s1", "pid": 1})

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	entry, present := got["s1"]
	if !present {
		t.Fatalf("Read missing s1")
	}
	// Occupied, but the record carries no procStart, so identity cannot be decided.
	if entry.Alive != nil {
		t.Fatalf("alive = %v, want nil — pid 1 is OCCUPIED (EPERM) but has no procStart, so it is 'cannot tell', never a verdict", *entry.Alive)
	}
}

// TestDeadPIDIsFalse pins the opposite arm: a pid that is genuinely gone is DECIDED, and
// the answer is `false` — not `nil`. Collapsing the two would make a dead session
// indistinguishable from an unreadable one.
func TestDeadPIDIsFalse(t *testing.T) {
	// A child that has already exited: start it, reap it, and reuse the pid. The pid is
	// then free, so `kill(pid, 0)` gives ESRCH.
	child := exec.Command("true")
	if err := child.Run(); err != nil {
		t.Fatalf("run child: %v", err)
	}
	deadPID := child.Process.Pid
	if err := syscall.Kill(deadPID, 0); err == nil {
		t.Skipf("pid %d was recycled and is live again; cannot test a dead pid deterministically", deadPID)
	}

	procStart, psText := startPair()
	installRunner(t, func(pid int, _ int) (string, bool) {
		return psText + "\n", true
	})

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{
		"sessionId": "s1", "pid": deadPID, "procStart": procStart,
	})

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	entry := got["s1"]
	if entry.Alive == nil {
		t.Fatalf("alive = nil, want false — a dead pid is DECIDED, not 'cannot tell'")
	}
	if *entry.Alive {
		t.Fatalf("alive = true, want false")
	}
}

// TestBoolPIDKeepsRecord is a RECORDED DIVERGENCE, not a behaviour to reproduce.
//
// Python's `True` reaches `os.kill(True, 0)` as pid 1, so the record is occupied and
// `alive` comes back `null`. Go's JSON `true` cannot become an int pid — `asInt` answers
// not-ok — so the record is kept but the pid is unknown and `alive` is `false`. The two
// readers disagree, and this row asserts only what both agree on: the record survives and
// `alive` is never `true`.
func TestBoolPIDKeepsRecord(t *testing.T) {
	installRunner(t, func(_ int, _ int) (string, bool) { return "", false })

	dir := filepath.Join(t.TempDir(), "sessions")
	writeRecord(t, dir, "1.json", map[string]any{"sessionId": "s1", "pid": true})

	got, ok := NewRegistry(dir).Read()
	if !ok {
		t.Fatalf("Read ok = false, want true")
	}
	entry, present := got["s1"]
	if !present {
		t.Fatalf("Read dropped the record — a non-int pid must not delete the session")
	}
	if entry.Alive != nil && *entry.Alive {
		t.Fatalf("alive = true, want false or nil — a bool pid cannot be proven live")
	}
}
