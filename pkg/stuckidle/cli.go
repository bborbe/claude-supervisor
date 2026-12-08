// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stuckidle

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
)

// Exit codes: 0 for every verdict (the line carries it), 2 for a usage error.
const (
	// ExitOK is any verdict.
	ExitOK = 0
	// ExitUsage is a bad invocation.
	ExitUsage = 2
)

// RunCLI is the `claude-wrapper stuck-idle` entry point.
func RunCLI(stdout, stderr io.Writer, args []string) int {
	fs := flag.NewFlagSet("stuck-idle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	session := fs.String("session", "", "the worker's full session id")
	task := fs.String("task", "", "its task file")
	transcript := fs.String("transcript", "", "override transcript resolution")
	projectsRoot := fs.String("projects-root", "", "override ~/.claude/projects")
	previousFlag := fs.String("previous-mtime", "", "last round's reading, from the drive ledger")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}

	sid := strings.TrimSpace(*session)
	if len(sid) < 8 {
		// A short id prefix-matches every transcript; refuse rather than guess.
		fmt.Fprintln(stderr, "stuck-idle: --session must be at least 8 characters of the session id")
		return ExitUsage
	}
	if *task == "" {
		fmt.Fprintln(stderr, "stuck-idle: --task is required")
		return ExitUsage
	}
	previous, ok := parsePrevious(*previousFlag)
	if !ok {
		fmt.Fprintln(stderr, "stuck-idle: --previous-mtime must be an integer epoch or 'none'")
		return ExitUsage
	}

	path := *transcript
	if path == "" {
		path = ResolveTranscript(sid, *projectsRoot)
	}
	mtime, haveMTime := int64(0), false
	if path != "" {
		mtime, haveMTime = TranscriptMTime(path)
	}
	inFlight := ""
	if path != "" {
		inFlight = InFlightTool(path)
	}
	waitDeclared, waitReadable := DeclaredWait(*task)

	verdict := Decide(mtime, haveMTime, previous, inFlight, waitDeclared, waitReadable)
	fmt.Fprintln(stdout, render(sid, *task, path, mtime, haveMTime, previous, inFlight, waitDeclared, waitReadable, verdict))
	return ExitOK
}

// render builds the one-line verdict the caller pastes.
func render(
	sid, task, path string,
	mtime int64,
	haveMTime bool,
	previous *int64,
	inFlight string,
	waitDeclared, waitReadable bool,
	verdict string,
) string {
	transcriptText := path
	if transcriptText == "" {
		transcriptText = "none"
	}
	mtimeText := "none"
	if haveMTime {
		mtimeText = strconv.FormatInt(mtime, 10)
	}
	toolText := inFlight
	if toolText == "" {
		toolText = "none"
	}
	return fmt.Sprintf(
		"STUCK %s task='%s' transcript=%s mtime=%s unchanged_rounds=%d in_flight=%s wait=%s -> %s",
		sid, filepath.Base(task), transcriptText, mtimeText,
		UnchangedRounds(mtime, haveMTime, previous), toolText, waitWord(waitDeclared, waitReadable), verdict,
	)
}

// waitWord renders the three wait states: unknown, declared, none.
func waitWord(declared, readable bool) string {
	if !readable {
		return "unknown"
	}
	if declared {
		return "declared"
	}
	return "none"
}

// parsePrevious parses the optional previous-round mtime. `ok` is false only for a
// value that is neither absent nor an integer.
func parsePrevious(value string) (*int64, bool) {
	switch value {
	case "", "none":
		return nil, true
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return nil, false
	}
	return &parsed, true
}
