// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stuckidle

import (
	"flag"
	"fmt"
	"io"
	"os"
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
	// Go's flag stops at the first non-flag word, so an unquoted `--task My Task`
	// would silently take `My` and drop the rest. argparse refuses it; so does this.
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "stuck-idle: unrecognized arguments: %s\n", strings.Join(fs.Args(), " "))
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
		"STUCK %s task=%s transcript=%s mtime=%s unchanged_rounds=%d in_flight=%s wait=%s -> %s",
		sid, pyRepr(pyBasename(task)), transcriptText, mtimeText,
		UnchangedRounds(mtime, haveMTime, previous), toolText, waitWord(waitDeclared, waitReadable), verdict,
	)
}

// pyBasename is `os.path.basename`: a trailing separator yields the empty string,
// where filepath.Base would answer the last component.
func pyBasename(path string) string {
	if path == "" {
		return ""
	}
	sep := string(os.PathSeparator)
	if strings.HasSuffix(path, sep) {
		return ""
	}
	if i := strings.LastIndex(path, sep); i >= 0 {
		return path[i+1:]
	}
	return path
}

// pyRepr renders a string the way Python's `repr` does, because the rendered line
// is compared byte for byte against the Python's own output.
//
// The quote character is CHOSEN, not fixed: a name carrying an apostrophe and no
// double quote is rendered in double quotes. Vault task names with apostrophes are
// common, so a fixed `'%s'` would emit a line Python never produces.
func pyRepr(value string) string {
	quote := byte('\'')
	if strings.ContainsRune(value, '\'') && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, r := range value {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r == rune(quote):
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&out, `\x%02x`, r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte(quote)
	return out.String()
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
