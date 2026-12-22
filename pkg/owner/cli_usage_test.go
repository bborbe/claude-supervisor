// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package owner

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

func runCLI(t *testing.T, argv []string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), argv, &stdout, &stderr, pkg.OwnershipProbes{})
	return code, stdout.String(), stderr.String()
}

func TestCLIMissingValueDoesNotSwallowNextFlag(t *testing.T) {
	code, _, stderr := runCLI(t, []string{"--subject", "--vault", "/tmp"})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stderr, "argument --subject: expected one argument") {
		t.Fatalf("stderr = %q, want missing-value error", stderr)
	}
}

func TestCLIMissingValueAtEnd(t *testing.T) {
	code, _, stderr := runCLI(t, []string{"--session"})
	if code != 2 || !strings.Contains(stderr, "argument --session: expected one argument") {
		t.Fatalf("code=%d stderr=%q, want exit 2 with missing-value error", code, stderr)
	}
}

func TestCLIUnknownArgument(t *testing.T) {
	code, _, stderr := runCLI(t, []string{"--bogus"})
	if code != 2 || !strings.Contains(stderr, "unrecognized arguments: --bogus") {
		t.Fatalf("code=%d stderr=%q, want exit 2 with unrecognized-argument error", code, stderr)
	}
}

func TestCLIInvalidBranch(t *testing.T) {
	code, _, stderr := runCLI(t, []string{
		"--session", "s", "--subject", "A Goal", "--vault", "/tmp", "--branch", "weird",
	})
	if code != 2 || !strings.Contains(stderr, "invalid choice: 'weird'") {
		t.Fatalf("code=%d stderr=%q, want exit 2 with invalid-choice error", code, stderr)
	}
}

func TestCLIHelpTextMatchesPython(t *testing.T) {
	code, stdout, stderr := runCLI(t, []string{"--help"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	if stdout != helpText {
		t.Fatalf("stdout =\n%q\nwant:\n%q", stdout, helpText)
	}
	if !strings.Contains(stdout, "Does this session OWN this subject?") ||
		!strings.Contains(stdout, "print the tier that KEEPS the row") {
		t.Fatalf("help text missing expected lines: %q", stdout)
	}
}
