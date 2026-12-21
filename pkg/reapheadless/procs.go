// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// CommandTimeout is the reference's per-command `timeout=5` seconds.
const CommandTimeout = 5 * time.Second

// CommandRunner runs a command and returns its stdout. A non-nil error means
// the command could not be run (or timed out); a non-zero exit status is not an
// error, matching Python's subprocess.run.
type CommandRunner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner runs a command bounded by CommandTimeout and returns its stdout.
//
// A non-zero exit status is NOT an error — Python's subprocess.run does not
// raise on it: pgrep exits 1 when there are no children and ps exits 1 for a
// pid that vanished, and both read as empty output, not as an unreadable read.
// Only a genuine failure to run (binary missing, timeout) returns an error.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return "", err
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), nil
		}
		return "", err
	}
	return stdout.String(), nil
}

// Watchers returns the child pids of pid that are not MCP/stdio/LSP helpers —
// possible background work. ok is false when the process tree could not be
// read; an empty non-nil slice means it was read and holds no non-helper child.
func Watchers(ctx context.Context, run CommandRunner, pid int) ([]string, bool) {
	out, err := run(ctx, "pgrep", "-P", strconv.Itoa(pid))
	if err != nil {
		return nil, false
	}
	children := make([]string, 0)
	for _, child := range strings.Fields(out) {
		args, err := run(ctx, "ps", "-o", "args=", "-p", child)
		if err != nil {
			return nil, false
		}
		if strings.TrimSpace(args) != "" && !IsHelper(args) {
			children = append(children, child)
		}
	}
	return children, true
}

// ProcessStart is the pid's start time as `ps` reports it (whitespace
// normalised), or "" when it cannot be read. A changed value between two reads
// is proof the pid was recycled.
func ProcessStart(ctx context.Context, run CommandRunner, pid int) string {
	out, err := run(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(out), " ")
}
