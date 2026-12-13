// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

func init() {
	registerSubcommand("reap-closer", runReapCloser)
}

// runReapCloser is `reap-closer.py`'s replacement: same argv, same one stdout
// line, same exit codes (0 closed, 1 open, 2 unreadable, 3 parked).
//
// It exists so the two markdown executors — the goal-drive agent body and the
// goal-sweep step — reach the classifier on the installed binary instead of
// starting an interpreter.
func runReapCloser(argv []string) int {
	if len(argv) != 1 {
		fmt.Fprintln(os.Stderr, "usage: claude-wrapper reap-closer <session-id>")
		return exitReapCloserUnreadable
	}
	projectsDir := strings.TrimSpace(os.Getenv("REAP_CLOSER_PROJECTS_DIR"))
	if projectsDir == "" {
		projectsDir = defaultReapCloserProjectsDir()
	}
	verdict, line := reapcloser.Classify(argv[0], projectsDir)
	fmt.Println(line)
	switch verdict {
	case reapcloser.Closed:
		return exitReapCloserClosed
	case reapcloser.Open:
		return exitReapCloserOpen
	case reapcloser.Parked:
		return exitReapCloserParked
	default:
		return exitReapCloserUnreadable
	}
}

// The reference script's exit codes. They are the verdict, not an error.
const (
	exitReapCloserClosed     = 0
	exitReapCloserOpen       = 1
	exitReapCloserUnreadable = 2
	exitReapCloserParked     = 3
)

// defaultReapCloserProjectsDir is the transcript root the reference reads when
// REAP_CLOSER_PROJECTS_DIR is unset.
func defaultReapCloserProjectsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}
