// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const usageLine = `usage: claude-wrapper goal-stall --goal-file PATH --coverage PATH [--subject NAME]
                          [--round ID] [--unchanged-rounds N] [--state-dir DIR] [--json]
       claude-wrapper goal-stall card --subject NAME --criterion ID --payload TEXT
                          [--context TEXT] [--option TEXT]... [--recommend TEXT]
                          [--producer-id ID] [--store-url URL] [--json]`

// recordFlags is the parsed `goal-stall` record invocation.
type recordFlags struct {
	goalFile        string
	subject         string
	coverage        string
	round           string
	unchangedRounds int
	stateDir        string
	asJSON          bool
}

// Run executes one `goal-stall` invocation and returns its exit code. argv
// excludes the program name.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return run(ctx, argv, out, errOut, time.Now)
}

func run(ctx context.Context, argv []string, out, errOut io.Writer, now func() time.Time) int {
	if len(argv) > 0 && argv[0] == "card" {
		return runCardMode(ctx, argv[1:], out, errOut, now)
	}
	return runRecordMode(ctx, argv, out, errOut, now)
}

func usageError(errOut io.Writer, message string) int {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintln(errOut, "claude-wrapper goal-stall: error: "+message)
	return ExitUsage
}

// flagValue returns the value of one `--name value` or `--name=value` token.
func flagValue(argv []string, i *int, inline string, inlineSet bool) (string, bool) {
	if inlineSet {
		return inline, true
	}
	if *i+1 >= len(argv) {
		return "", false
	}
	*i = *i + 1
	return argv[*i], true
}

func isHelp(token string) bool {
	return token == "-h" || token == "--help"
}

func runRecordMode(ctx context.Context, argv []string, out, errOut io.Writer, now func() time.Time) int {
	flags, code, ok := parseRecordArgs(argv, out, errOut)
	if !ok {
		return code
	}
	subject := flags.subject
	if strings.TrimSpace(subject) == "" {
		subject = strings.TrimSuffix(filepath.Base(flags.goalFile), ".md")
	}
	criteria, code := readCriteria(ctx, flags, errOut)
	if code != ExitOK {
		return code
	}
	return recordVerdict(subject, criteria, flags, out, errOut, now)
}

func readCriteria(ctx context.Context, flags recordFlags, errOut io.Writer) ([]Criterion, int) {
	page, err := os.ReadFile(flags.goalFile)
	if err != nil {
		fmt.Fprintf(errOut, "FAILED: goal page unreadable — %v\n", err)
		return nil, ExitUsage
	}
	rows, err := os.ReadFile(flags.coverage)
	if err != nil {
		fmt.Fprintf(errOut, "FAILED: coverage rows unreadable — %v\n", err)
		return nil, ExitUsage
	}
	criteria, err := BuildCriteria(ctx, string(page), string(rows))
	if err != nil {
		fmt.Fprintf(errOut, "REFUSED: %v\n", err)
		return nil, ExitUsage
	}
	return criteria, ExitOK
}

func recordVerdict(
	subject string,
	criteria []Criterion,
	flags recordFlags,
	out, errOut io.Writer,
	now func() time.Time,
) int {
	timestamp := now().UTC()
	round := flags.round
	if strings.TrimSpace(round) == "" {
		round = timestamp.Format(time.RFC3339)
	}
	entry := Entry{
		Round:        round,
		RecordedAt:   timestamp.Format(time.RFC3339),
		Digest:       Digest(criteria),
		Criteria:     criteria,
		ProbeInvalid: probeInvalid(criteria),
	}
	path := StatePath(StateDir(flags.stateDir, os.LookupEnv), subject)
	release, err := LockState(path)
	if err != nil {
		fmt.Fprintf(errOut, "FAILED: state lock — %v\n", err)
		return ExitError
	}
	defer release()
	state, err := LoadState(path)
	if err != nil {
		fmt.Fprintf(errOut, "REFUSED: state unreadable — %v\n", err)
		return ExitUsage
	}
	verdict := Evaluate(state, subject, entry, flags.unchangedRounds)
	if err := SaveState(path, state); err != nil {
		fmt.Fprintf(errOut, "FAILED: state write — %v\n", err)
		return ExitError
	}
	if len(criteria) == 0 && !flags.asJSON {
		fmt.Fprintf(out, "no-trigger: %s — no open criteria\n", subject)
	} else {
		printVerdict(out, verdict, flags.asJSON)
	}
	if verdict.Trigger {
		return ExitTrigger
	}
	return ExitOK
}

func printVerdict(out io.Writer, verdict Verdict, asJSON bool) {
	if !asJSON {
		fmt.Fprintln(out, verdict.Line())
		return
	}
	body, err := json.MarshalIndent(verdict, "", "  ")
	if err != nil {
		fmt.Fprintln(out, verdict.Line())
		return
	}
	fmt.Fprintln(out, string(body))
}

// parseRecordArgs parses the record-mode flags. ok=false carries the exit code.
func parseRecordArgs(argv []string, out, errOut io.Writer) (recordFlags, int, bool) {
	flags := recordFlags{unchangedRounds: DefaultUnchangedRounds}
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if isHelp(token) {
			fmt.Fprintln(out, usageLine)
			return flags, ExitOK, false
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		if name == "--json" {
			if inlineSet {
				return flags, usageError(errOut, "unrecognized arguments: "+token), false
			}
			flags.asJSON = true
			continue
		}
		if !isRecordFlag(name) {
			return flags, usageError(errOut, "unrecognized arguments: "+token), false
		}
		value, ok := flagValue(argv, &i, inline, inlineSet)
		if !ok {
			return flags, usageError(errOut, "argument "+name+": expected one argument"), false
		}
		if message, accepted := applyRecordFlag(&flags, name, value); !accepted {
			return flags, usageError(errOut, message), false
		}
	}
	if flags.goalFile == "" || flags.coverage == "" {
		return flags, usageError(errOut,
			"the following arguments are required: --goal-file, --coverage"), false
	}
	return flags, ExitOK, true
}

func isRecordFlag(name string) bool {
	switch name {
	case "--goal-file", "--subject", "--coverage", "--round", "--state-dir", "--unchanged-rounds":
		return true
	}
	return false
}

// applyRecordFlag sets one validated flag. accepted=false carries the usage
// error message.
func applyRecordFlag(flags *recordFlags, name, value string) (string, bool) {
	switch name {
	case "--goal-file":
		flags.goalFile = value
	case "--subject":
		flags.subject = value
	case "--coverage":
		flags.coverage = value
	case "--round":
		flags.round = value
	case "--state-dir":
		flags.stateDir = value
	case "--unchanged-rounds":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			return "argument --unchanged-rounds: expected a positive integer", false
		}
		flags.unchangedRounds = parsed
	}
	return "", true
}
