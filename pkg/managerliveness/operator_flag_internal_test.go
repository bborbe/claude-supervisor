// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSubjectStoppedReadsTheOperatorFlag(t *testing.T) {
	vault := t.TempDir()
	folder := ""
	for _, dir := range pageDirs {
		if dir.kind == "goal" {
			folder = filepath.Join(vault, dir.folder)
		}
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for setBy, want := range map[string]bool{
		"operator": false, "legacy": false, "agent": true, "unknown": true,
	} {
		page := "---\nrunning: false\nflag: true\nflag_set_by: " + setBy + "\n---\n"
		if err := os.WriteFile(filepath.Join(folder, "Goal A.md"), []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := SubjectStopped(vault, "Goal A", "goal"); got != want {
			t.Errorf("flag_set_by=%s: SubjectStopped = %v, want %v", setBy, got, want)
		}
	}
	for extra, want := range map[string]bool{
		"status: hold": true, "defer_date: 2999-01-01": true, "defer_date: 2020-01-01": false,
	} {
		page := "---\nrunning: false\nflag: true\nflag_set_by: operator\n" + extra + "\n---\n"
		if err := os.WriteFile(filepath.Join(folder, "Goal A.md"), []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := SubjectStopped(vault, "Goal A", "goal"); got != want {
			t.Errorf("%s: SubjectStopped = %v, want %v", extra, got, want)
		}
	}
	finished := "---\nstatus: completed\nrunning: false\nflag: true\nflag_set_by: operator\n---\n"
	if err := os.WriteFile(filepath.Join(folder, "Goal A.md"), []byte(finished), 0o600); err != nil {
		t.Fatal(err)
	}
	if !SubjectStopped(vault, "Goal A", "goal") {
		t.Error("a finished page never counts as running, flagged or not")
	}
}
