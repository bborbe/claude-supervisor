// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestParseTSReadsJSONNumber(t *testing.T) {
	decoded, ok := DecodeJSON(`{"timestamp": 1760000000123}`)
	if !ok {
		t.Fatal("DecodeJSON failed")
	}
	record, ok := decoded.(*JSONObject)
	if !ok {
		t.Fatal("record is not an object")
	}
	stamp, err := ParseTS(record.value("timestamp"))
	if err != nil {
		t.Fatalf("ParseTS: %v", err)
	}
	if stamp == nil {
		t.Fatal("ParseTS returned nil")
	}
	if got, want := stamp.UTC().Format(time.RFC3339Nano), time.UnixMilli(1760000000123).UTC().Format(time.RFC3339Nano); got != want {
		t.Errorf("ParseTS = %s, want %s", got, want)
	}
	fractional, ok := DecodeJSON(`{"timestamp": 1760000000123.5}`)
	if !ok {
		t.Fatal("DecodeJSON fractional failed")
	}
	fractionalObject, ok := fractional.(*JSONObject)
	if !ok {
		t.Fatal("fractional record is not an object")
	}
	stamp, err = ParseTS(fractionalObject.value("timestamp"))
	if err != nil || stamp == nil {
		t.Fatalf("ParseTS fractional: %v %v", stamp, err)
	}
	if want := time.Unix(0, 1760000000123*int64(time.Millisecond)+500000).UTC(); !stamp.Equal(want) {
		t.Errorf("ParseTS fractional = %s, want %s", stamp, want)
	}
}

func TestCommitsBetweenIgnoresEmptyRel(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "master")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--", "a.txt")
	runGit("commit", "-q", "-m", "first")
	when := time.Now().UTC()
	empty := ""
	commits, err := CommitsBetween(repo, when.Add(-time.Hour), when.Add(time.Hour), &empty)
	if err != nil {
		t.Fatalf("CommitsBetween: %v", err)
	}
	if len(commits) != 1 {
		t.Fatalf("CommitsBetween empty rel = %d commits, want 1", len(commits))
	}
}
