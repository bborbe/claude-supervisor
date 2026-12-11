// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topiccandidates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TestHeadOf pins the ladder-head truncation, which the injected-ladder tests bypass.
func TestHeadOf(t *testing.T) {
	for _, test := range []struct {
		name string
		out  string
		want string
	}{
		{"empty", "", ""},
		{"one line", "only", "only"},
		{"two lines", "one\ntwo", "one\ntwo"},
		{"two lines and a trailing newline", "one\ntwo\n", "one\ntwo\n"},
		{"three lines keep a trailing newline", "one\ntwo\nthree", "one\ntwo\n"},
		{"four lines keep a trailing newline", "one\ntwo\nthree\nfour", "one\ntwo\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := headOf(test.out); got != test.want {
				t.Fatalf("headOf(%q) = %q, want %q", test.out, got, test.want)
			}
		})
	}
}

// TestExpandDir pins the expansion the production constant needs: `pkg.SupervisorScriptsDir`
// is a literal `~/.claude/...`, and `exec` does not expand a leading `~`. Without it every
// production edge handed python3 a nonexistent path while the parity test, which passes an
// absolute directory, stayed green.
func TestExpandDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home dir: %v", err)
	}
	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{"the production constant's shape", "~/.claude/plugins/marketplaces/claude-supervisor/scripts",
			filepath.Join(home, ".claude/plugins/marketplaces/claude-supervisor/scripts")},
		{"a bare tilde", "~", home},
		{"an absolute path is untouched", "/opt/scripts", "/opt/scripts"},
		{"a relative path is untouched", "scripts", "scripts"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := expandDir(test.path); got != test.want {
				t.Fatalf("expandDir(%q) = %q, want %q", test.path, got, test.want)
			}
		})
	}

	expanded := expandDir(pkg.SupervisorScriptsDir)
	if strings.HasPrefix(expanded, "~") || !filepath.IsAbs(expanded) {
		t.Fatalf("expandDir(pkg.SupervisorScriptsDir) = %q, want an absolute path", expanded)
	}
}

// TestRunKeepsTheLadderTrailingNewline pins the composition the output contract depends
// on: a ladder that prints three lines ends in a newline, `headOf` keeps it, and the
// rendered row therefore carries the trailing tab. Trimming inside `run` dropped it, and
// neither the injected-ladder test nor the empty `resolvable` golden could see it.
func TestRunKeepsTheLadderTrailingNewline(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "stub.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'one\\ntwo\\nthree\\n'\n"), 0o700); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	got := headOf(run("/bin/sh", dir, "stub.sh"))
	if got != "one\ntwo\n" {
		t.Fatalf("headOf(run(...)) = %q, want %q (the trailing newline renders as a tab)", got, "one\ntwo\n")
	}
}
