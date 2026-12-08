// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapline

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

// Exit codes: both renders are normal outcomes, only a usage error is non-zero.
const (
	// ExitOK is either render — the line itself is the gate.
	ExitOK = 0
	// ExitUsage is a bad invocation.
	ExitUsage = 2
)

// NowFunc supplies the clock, so a test can pin the stamp.
type NowFunc func() time.Time

// RunCLI is the `claude-wrapper reap-line` entry point.
func RunCLI(stdout, stderr io.Writer, args []string, now NowFunc) int {
	fs := flag.NewFlagSet("reap-line", flag.ContinueOnError)
	fs.SetOutput(stderr)
	task := fs.String("task", "", "the task name, verbatim")
	subject := fs.String("subject", "", "the goal or topic page title, verbatim")
	subjectKind := fs.String("subject-kind", "", "with --subject: goal or topic")
	subjectStatus := fs.String("subject-status", "", "with --subject: the page's terminal status")
	session := fs.String("session", "", "the FULL session id")
	liveness := fs.String("liveness", "", "live | parked | absent | unknown")
	nowFlag := fs.String("now", "", "override the stamp (ISO-8601)")
	pluginRoot := fs.String("plugin-root", "", "override the plugin root")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	// Go's flag stops at the first non-flag word, so an unquoted `--task My Task`
	// would silently take `My` and drop the rest. argparse refuses it; so does this.
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "reap-line: unrecognized arguments: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	// --task and --subject are one required choice, not two optional flags: a
	// caller that passed neither would get the task line with an empty name — a
	// plausible-looking reap for no subject at all.
	if (*task == "") == (*subject == "") {
		fmt.Fprintln(stderr, "reap-line: exactly one of --task or --subject is required")
		return ExitUsage
	}
	if *session == "" {
		fmt.Fprintln(stderr, "reap-line: --session is required")
		return ExitUsage
	}
	if !validLiveness(*liveness) {
		fmt.Fprintln(stderr, "reap-line: --liveness must be one of live, parked, absent, unknown")
		return ExitUsage
	}
	moment := now()
	if *nowFlag != "" {
		parsed, err := parseISO(*nowFlag)
		if err != nil {
			fmt.Fprintf(stderr, "reap-line: --now is not ISO-8601: %s\n", *nowFlag)
			return ExitUsage
		}
		moment = parsed
	}

	if *subject != "" {
		if *subjectKind == "" || *subjectStatus == "" {
			fmt.Fprintln(stderr, "reap-line: --subject needs --subject-kind and --subject-status")
			return ExitUsage
		}
		if *subjectKind != "goal" && *subjectKind != "topic" {
			fmt.Fprintln(stderr, "reap-line: --subject-kind must be goal or topic")
			return ExitUsage
		}
		fmt.Fprintln(stdout, SubjectReapLine(
			*subject, *subjectKind, *subjectStatus, *session, *liveness, moment, *pluginRoot, "",
		))
		return ExitOK
	}
	fmt.Fprintln(stdout, ReapLine(*task, *session, *liveness, moment, *pluginRoot))
	return ExitOK
}

// validLiveness reports whether word is one of the four accepted verdicts.
func validLiveness(word string) bool {
	switch word {
	case LivenessLive, LivenessParked, LivenessAbsent, LivenessUnknown:
		return true
	default:
		return false
	}
}

// parseISO parses the ISO-8601 forms the Python's `fromisoformat` accepts for the
// `--now` override, including the `Z` suffix.
func parseISO(value string) (time.Time, error) {
	normalised := strings.Replace(value, "Z", "+00:00", 1)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, normalised); err == nil {
			return parsed, nil
		}
	}
	// A value carrying no offset is NAIVE in Python, and `astimezone(utc)` reads a
	// naive datetime as LOCAL time — not UTC. Parsing it as UTC would move the
	// stamp by the machine's offset.
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, normalised, time.Local); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable timestamp %q", value)
}
