// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/bborbe/errors"
)

// exitNotGreen is `report`'s answer when a flagged row is left unsettled.
const exitNotGreen = 5

// class is where the report counts a row.
type class int

const (
	classRunning class = iota
	classVerified
	classRestarted
	classCarded
	classUncarded
	classNotRestarted
	classUnverified
	classes
)

// redLabels name the classes that keep a run from being green.
var redLabels = map[class]string{
	classUncarded: "UNCARDED", classNotRestarted: "NOT-RESTARTED", classUnverified: "UNVERIFIED",
}

func runReport(ctx context.Context, argv []string, stdout, stderr io.Writer, deps Deps) int {
	var checkFile, readingsFile, outcomesFile string
	var dryRun bool
	if !parseArgs(argv,
		map[string]*string{"check": &checkFile, "readings": &readingsFile, "outcomes": &outcomesFile},
		map[string]*bool{"dry-run": &dryRun}) || checkFile == "" {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	text, green, err := tally(ctx, deps.withDefaults(), checkFile, readingsFile, outcomesFile, dryRun)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage report: %v\n", err)
		return exitFailed
	}
	if _, err := io.WriteString(stdout, text); err != nil {
		_, _ = fmt.Fprintf(stderr, "flagged-triage report: write: %v\n", err)
		return exitFailed
	}
	if !green {
		return exitNotGreen
	}
	return exitOK
}

// parseArgs reads `--name value`, `--name=value` and bare boolean `--name` flags. Hand-parsed: the repo's CLI rule (go-cli/cobra-not-stdlib-flag) forbids stdlib flag.
func parseArgs(argv []string, values map[string]*string, bools map[string]*bool) bool {
	for i := 0; i < len(argv); i++ {
		if !strings.HasPrefix(argv[i], "--") {
			return false
		}
		name, value, has := strings.Cut(strings.TrimPrefix(argv[i], "--"), "=")
		if target, ok := bools[name]; ok && !has {
			*target = true
			continue
		}
		target, ok := values[name]
		if !ok {
			return false
		}
		if !has {
			if i+1 >= len(argv) {
				return false
			}
			i++
			value = argv[i]
		}
		*target = value
	}
	return true
}

// tally counts every row of the check once and says whether the run is green.
func tally(
	ctx context.Context,
	deps Deps,
	checkFile, readingsFile, outcomesFile string,
	dryRun bool,
) (string, bool, error) {
	check, err := readCheck(ctx, checkFile)
	if err != nil {
		return "", false, err
	}
	readings, err := readReadings(ctx, readingsFile, check)
	if err != nil {
		return "", false, err
	}
	outcomes, err := readOutcomes(ctx, outcomesFile, check)
	if err != nil {
		return "", false, err
	}
	if len(check.Rows)+len(check.Census.FlagOff) != check.Census.Flagged {
		return "", false, errors.Errorf(ctx, "the check lost rows: %d flagged, %d rows, %d flag off",
			check.Census.Flagged, len(check.Rows), len(check.Census.FlagOff))
	}
	// Read now and not from the check: the cards were posted after it.
	cards, cardsErr := bounded(ctx, deps.ProbeTimeout, deps.OpenCards)

	var counts [classes]int
	var red strings.Builder
	for _, row := range check.Rows {
		read, wasRead := readings[row.Number]
		done, tried := outcomes[row.Number]
		in, reason := classify(row, read, wasRead, done, tried, dryRun)
		if in == classUncarded {
			switch {
			case row.CardOpen, carded(cards, row):
				in = classCarded
			case cardsErr != nil:
				reason += " (open cards could not be read)"
			}
		}
		counts[in]++
		if label := redLabels[in]; label != "" {
			_, _ = fmt.Fprintf(&red, "%s — %s: %s\n", label, oneLine(row.Name), reason)
		}
	}
	total := 0
	for _, count := range counts {
		total += count
	}
	if total != len(check.Rows) {
		return "", false, errors.Errorf(ctx, "%d rows, but %d counted", len(check.Rows), total)
	}
	text := fmt.Sprintf("flagged %d · running %d · verified %d · restarted %d · needs you %d (uncarded %d) · "+
		"not restarted %d · unverified %d\nflag off %d · unflagged %d\n%s",
		total, counts[classRunning], counts[classVerified], counts[classRestarted],
		counts[classCarded]+counts[classUncarded], counts[classUncarded],
		counts[classNotRestarted], counts[classUnverified],
		len(check.Census.FlagOff), check.Census.Unflagged, red.String())
	return text, red.Len() == 0, nil
}

// classify places one row. A row a reader decided counts under the reader's verdict.
func classify(
	row Row,
	read reading,
	wasRead bool,
	done wakeOutcome,
	tried, dryRun bool,
) (class, string) {
	verdict, reason := row.Verdict, row.Reason
	question := row.Question
	if row.needsReader() {
		if !wasRead {
			return classUnverified, "not read"
		}
		verdict, reason, question = read.verdict, read.reason, read.question
	}
	switch verdict {
	case Running:
		return classRunning, ""
	case ReasonVerified:
		return classVerified, ""
	case NeedsOperator:
		return classUncarded, question
	case ShouldRun:
	default:
		return classUnverified, reason
	}
	switch {
	case row.SessionLive:
		return classNotRestarted, reason + " · live, handled by the session sweep"
	case dryRun:
		return classNotRestarted, reason + " · dry run"
	case !tried:
		return classNotRestarted, reason + " · no restart was tried"
	case done.Result == resultOpened:
		return classRestarted, ""
	}
	return classNotRestarted, reason + " · " + done.Result + ": " + oneLine(done.Detail)
}

// carded reports whether an open card carries the row's question: one its session owns, or for a row without a session the one posted under the row's own key.
func carded(cards []map[string]any, row Row) bool {
	for _, card := range cards {
		if !cardIsOpen(card) {
			continue
		}
		if row.SessionID != "" && cardSession(card) == row.SessionID {
			return true
		}
		if row.SessionID == "" && stringField(card, "dedup_key") == row.cardKey() {
			return true
		}
	}
	return false
}
