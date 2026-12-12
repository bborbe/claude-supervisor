// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closerdailyreading_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSubcommandEndToEnd builds the real binary and runs the subcommand over a
// committed records dir.
//
// ⚠️ This leg exists because every other test calls `closerdailyreading.Run`
// in-process. That path never exercises the subcommand wiring — the dispatch
// registration, the flag set, the exit-code plumbing — and `#1427` shipped a green
// parity test while every production invocation exited 2. The census is deliberately
// 7, not 1: with 1 the expected line is byte-identical to the committed
// `clean/stdout` golden, so the assertion could be satisfied by a stale fixture
// rather than by this binary.
func TestSubcommandEndToEnd(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	binary := filepath.Join(t.TempDir(), "claude-wrapper")

	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = root
	if output, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("go build: %v\n%s", buildErr, output)
	}

	records := filepath.Join(root, "scripts", "tests", "testdata", "closer-daily-reading", "clean", "root")
	if _, statErr := os.Stat(records); statErr != nil {
		t.Fatalf("records dir: %v", statErr)
	}

	var stdout, stderr bytes.Buffer
	command := exec.Command(binary, "closer-daily-reading",
		"--date", "2026-11-24", "--root", records, "--census-sessions", "7")
	command.Stdout, command.Stderr = &stdout, &stderr
	if runErr := command.Run(); runErr == nil {
		t.Fatalf("expected a non-zero exit, got 0 with %q", stdout.String())
	}
	if exit := command.ProcessState.ExitCode(); exit != 4 {
		t.Fatalf("exit = %d, want 4 (stderr %q)", exit, stderr.String())
	}
	const want = "2026-11-24 closers=2 session-bound=0 sessions=1 coverage=1/7\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("coverage 1/7 is below the 90% floor")) {
		t.Fatalf("stderr = %q, want the coverage-floor refusal", stderr.String())
	}
}

// TestSubcommandHonoursTheHooksStateDirOverride runs the subcommand with NO `--root`,
// so the records directory comes from the hook's own override through
// DefaultRootDir — the production path, which every fixture run bypasses by passing an
// absolute `--root`.
func TestSubcommandHonoursTheHooksStateDirOverride(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	binary := filepath.Join(t.TempDir(), "claude-wrapper")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = root
	if output, buildErr := build.CombinedOutput(); buildErr != nil {
		t.Fatalf("go build: %v\n%s", buildErr, output)
	}

	records := filepath.Join(root, "scripts", "tests", "testdata", "closer-daily-reading", "clean", "root")
	var stdout, stderr bytes.Buffer
	command := exec.Command(binary, "closer-daily-reading",
		"--date", "2026-11-24", "--census-sessions", "1")
	command.Env = append(os.Environ(), "SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR="+records)
	command.Stdout, command.Stderr = &stdout, &stderr
	if runErr := command.Run(); runErr != nil {
		t.Fatalf("run: %v (stderr %q)", runErr, stderr.String())
	}
	const want = "2026-11-24 closers=2 session-bound=0 sessions=1 coverage=1/1\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}
