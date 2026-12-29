// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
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

// The wake guard types nothing into a subject that reads STOPPED, so this is what
// keeps a configured subject quiet once its page is finished.
func TestStateReadsAFinishedPageAsStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		frontmatter string
		stopped     bool
	}{
		"completed, no running field": {"status: completed\n", true},
		"aborted, no running field":   {"status: aborted\n", true},
		"completed, operator flag":    {"status: completed\nflag: true\nflag_set_by: operator\n", true},
		"completed, running: true":    {"status: completed\nrunning: true\n", true},
		"completed, past defer_date":  {"status: completed\ndefer_date: 2020-01-01\n", true},
		"in_progress":                 {"status: in_progress\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			vault, stateDir := t.TempDir(), t.TempDir()
			folder := filepath.Join(vault, "23 Topics")
			if err := os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, "Topic A.md"),
				[]byte("---\n"+tc.frontmatter+"---\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			runner := NewRunner(&out, &errOut)
			runner.Config.StateDir = stateDir
			code := runner.Run(context.Background(), []string{
				"--state", "--subject", "Topic A", "--branch", "topic", "--vault", vault,
			})
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errOut.String())
			}
			if got := strings.HasPrefix(out.String(), "STOPPED\t"); got != tc.stopped {
				t.Errorf("stopped = %v, want %v: %s", got, tc.stopped, out.String())
			}
		})
	}
}
