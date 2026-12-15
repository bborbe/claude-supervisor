// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closerverdict

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeStop writes one Stop record into a temp attention store, with ts ageS
// seconds in the past.
func writeStop(t *testing.T, dir, sid, ends string, ageS float64) {
	t.Helper()
	path := filepath.Join(dir, sid+".events.jsonl")
	record := map[string]any{
		"event":  "Stop",
		"ts":     float64(time.Now().Unix()) - ageS,
		"detail": "⏰ Ends: " + ends,
	}
	line, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal stop: %v", err)
	}
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer handle.Close()
	if _, err := handle.Write(append(line, '\n')); err != nil {
		t.Fatalf("write stop: %v", err)
	}
}

func TestWaitVerdictFor(t *testing.T) {
	const full = "64a0e8f1-eb96-45be-97fb-3359c65f4624"

	expiredDir := t.TempDir()
	writeStop(t, expiredDir, full, "`make precommit` exits 0", 7200)
	if got := WaitVerdictFor(expiredDir, "64a0e8f1"); got != WaitExpired {
		t.Fatalf("expired prefix: verdict = %q, want %q", got, WaitExpired)
	}
	if got := WaitVerdictFor(expiredDir, full); got != WaitExpired {
		t.Fatalf("expired full id: verdict = %q, want %q", got, WaitExpired)
	}

	liveDir := t.TempDir()
	writeStop(t, liveDir, full, "PR bborbe/nuke#698 merges", 60)
	if got := WaitVerdictFor(liveDir, "64a0e8f1"); got != WaitDeclared {
		t.Fatalf("live declaration: verdict = %q, want %q", got, WaitDeclared)
	}

	emptyDir := t.TempDir()
	if got := WaitVerdictFor(emptyDir, "64a0e8f1"); got != "" {
		t.Fatalf("empty store: verdict = %q, want none", got)
	}

	ambiguousDir := t.TempDir()
	writeStop(t, ambiguousDir, full, "`make precommit` exits 0", 7200)
	writeStop(t, ambiguousDir, "64a0e8f1-0000-0000-0000-000000000000", "another wait", 7200)
	if got := WaitVerdictFor(ambiguousDir, "64a0e8f1"); got != "" {
		t.Fatalf("ambiguous prefix: verdict = %q, want none (never guess another session's wait)", got)
	}
}

func TestOnlyRoutineRevivesStatically(t *testing.T) {
	reviving := []string{}
	for _, class := range Classes() {
		word, _ := Verdict(class, "")
		if word == VerdictRevive {
			reviving = append(reviving, class)
		}
	}
	if len(reviving) != 1 || reviving[0] != ClassRoutine {
		t.Fatalf("classes reviving statically = %v, want only [%s]", reviving, ClassRoutine)
	}
}

func TestExpiredDeclarationWidensOnlyParkedWait(t *testing.T) {
	for class, want := range map[string]string{
		ClassAsk:        VerdictBlocked,
		ClassNone:       VerdictUnverifiable,
		ClassRoutine:    VerdictRevive,
		ClassParkedWait: VerdictRevive,
	} {
		if got, _ := Verdict(class, WaitExpired); got != want {
			t.Fatalf("%s with expired declaration: verdict = %q, want %q", class, got, want)
		}
	}
}
