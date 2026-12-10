// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"bytes"
	"context"
	stderrors "errors"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// Command is one subprocess, with its own environment and bound.
type Command struct {
	Name string
	Args []string
	// Env is the child's whole environment. Empty inherits the parent's.
	Env []string
	// Timeout bounds the run; zero leaves it to the caller's context.
	Timeout time.Duration
}

// CommandRunner runs one command and returns its stdout.
type CommandRunner interface {
	Run(ctx context.Context, cmd Command) ([]byte, error)
}

// ExecCommandRunner is the production runner.
type ExecCommandRunner struct{}

// Run runs one command and returns its stdout.
//
// stdout and stderr are captured separately: a traceback's first line is
// `Traceback (most recent call last):` and the cause is the last line, so the
// error names the last non-empty stderr line rather than the first. The
// environment is never part of an error: it can carry a credential.
func (ExecCommandRunner) Run(ctx context.Context, cmd Command) ([]byte, error) {
	if cmd.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cmd.Timeout)
		defer cancel()
	}
	process := exec.CommandContext(ctx, cmd.Name, cmd.Args...) //nolint:gosec // argv is fixed by the caller, never user input
	if len(cmd.Env) > 0 {
		process.Env = cmd.Env
	}
	var stdout, stderr bytes.Buffer
	process.Stdout = &stdout
	process.Stderr = &stderr
	if err := process.Run(); err != nil {
		return nil, commandError(ctx, cmd.Name, err, stderr.String())
	}
	return stdout.Bytes(), nil
}

// commandError renders a failed run. A non-zero exit names the last stderr
// line; a start failure (the binary could not be found) is wrapped with the
// command name alone, because there is no stderr to quote.
func commandError(ctx context.Context, name string, err error, stderr string) error {
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) {
		return errors.Errorf(ctx, "run %s failed: exit %d: %s",
			name, exitErr.ExitCode(), lastNonEmptyLine(stderr))
	}
	if stderrors.Is(err, exec.ErrNotFound) {
		return errors.Wrapf(ctx, err, "run %s failed", name)
	}
	return errors.Wrapf(ctx, err, "run %s failed", name)
}

// lastNonEmptyLine returns the last non-blank line of text, trimmed, or "".
func lastNonEmptyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
