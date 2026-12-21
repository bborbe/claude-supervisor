// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// CommandTimeout is the reference's per-command `timeout=5` seconds.
const CommandTimeout = 5 * time.Second

// CommandRunner runs a command and returns its stdout. A non-nil error means
// the command could not be run or exited non-zero.
type CommandRunner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner runs a command bounded by CommandTimeout and returns its stdout.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, name, args...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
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
