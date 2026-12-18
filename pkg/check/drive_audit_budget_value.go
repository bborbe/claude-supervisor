// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	// driveAuditBudgetValueFlag selects the tool mode: compute the bound's verdict instead of
	// asserting the leg's prose. One `check` key carries both behaviours, because the two
	// scripts existed only because Python had no dispatch.
	driveAuditBudgetValueFlag = "--value"

	// driveAuditBudgetDefaultSeconds is the default wall-clock bound for one leg's audit
	// loop. Sized from the measurements in the leg's docstring: a cold audit runs roughly
	// 60s per row, so 900s covers a cold set of about fifteen rows and still bounds a
	// pathological one. A backstop for the cold tick, NOT a per-tick allowance.
	driveAuditBudgetDefaultSeconds = 900

	// driveAuditBudgetRefused is the exit code for unusable arguments -- never a verdict.
	driveAuditBudgetRefused = 2

	// driveAuditBudgetTerminal is the exit code for an exhausted budget.
	driveAuditBudgetTerminal = 3
)

// driveAuditBudgetParseStamp reads an ISO8601 stamp as an aware time. A naive one is read as
// local time.
func driveAuditBudgetParseStamp(text, flag string) (time.Time, error) {
	raw := strings.TrimSpace(text)
	if strings.HasSuffix(raw, "Z") || strings.HasSuffix(raw, "z") {
		raw = raw[:len(raw)-1] + "+00:00"
	}

	offsetless := false
	var stamp time.Time
	var err error
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		stamp, err = time.Parse(layout, raw)
		if err == nil {
			break
		}
	}
	if err != nil {
		offsetless = true
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			stamp, err = time.Parse(layout, raw)
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("--%s is not an ISO8601 timestamp: %q", flag, text)
	}
	if offsetless {
		// A layout without an offset parses as UTC; Python reads that as local time.
		stamp = time.Date(stamp.Year(), stamp.Month(), stamp.Day(), stamp.Hour(),
			stamp.Minute(), stamp.Second(), stamp.Nanosecond(), time.Local)
	}
	return stamp, nil
}

// driveAuditBudgetNonNegative reads a count as a non-negative int. A bad one refuses rather
// than defaulting.
func driveAuditBudgetNonNegative(text, flag string) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, fmt.Errorf("--%s is not an integer: %q", flag, text)
	}
	if value < 0 {
		return 0, fmt.Errorf("--%s is negative: %d", flag, value)
	}
	return value, nil
}

// driveAuditBudgetProgress renders `<n>/<total>`, or `<n>/?` when no total was passed.
func driveAuditBudgetProgress(audited, total int) string {
	if total == 0 {
		return fmt.Sprintf("%d/?", audited)
	}
	return fmt.Sprintf("%d/%d", audited, total)
}

// driveAuditBudgetRenderTerminal is the TERMINAL line: it names the bound, the progress and
// the remainder, because the whole point of a wall clock over a row cap is that the stop is
// legible.
func driveAuditBudgetRenderTerminal(elapsed int64, budget, audited, total int) string {
	left := 0
	if total > 0 && total-audited > 0 {
		left = total - audited
	}
	return fmt.Sprintf(
		"TERMINAL: drive audit budget exhausted -- elapsed %ds >= budget %ds; "+
			"audited %s rows, %d left unaudited -- reported as a failure, never a hold",
		elapsed, budget, driveAuditBudgetProgress(audited, total), left)
}

// driveAuditBudgetValue bounds the leg's audit loop by wall clock. The caller checks it
// BEFORE each dispatch and stops on TERMINAL: it never sizes the audit set, never samples
// it, and never drops a row quietly.
func driveAuditBudgetValue(args []string, stdout, stderr io.Writer) int {
	values := map[string]string{
		"--started-at":     "",
		"--budget-seconds": strconv.Itoa(driveAuditBudgetDefaultSeconds),
		"--audited":        "0",
		"--total":          "0",
		"--now":            "",
	}
	given := map[string]bool{}

	i := 0
	for i < len(args) {
		token := args[i]
		name := token
		inline := ""
		hasInline := false
		if before, after, found := strings.Cut(token, "="); found {
			name, inline, hasInline = before, after, true
		}
		if _, known := values[name]; !known {
			fmt.Fprintf(stderr, "drive-audit-budget: REFUSED -- unrecognized argument: %q\n", token)
			return driveAuditBudgetRefused
		}
		var value string
		if hasInline {
			value = inline
			i++
		} else if i+1 < len(args) {
			value = args[i+1]
			i += 2
		} else {
			fmt.Fprintf(stderr, "drive-audit-budget: REFUSED -- %s given with no value\n", name)
			return driveAuditBudgetRefused
		}
		values[name] = value
		given[name] = true
	}

	refuse := func(msg string) int {
		fmt.Fprintf(stderr, "drive-audit-budget: REFUSED -- %s\n", msg)
		fmt.Fprint(stderr,
			"  a refused read is not a measurement: take neither the CONTINUE nor the "+
				"TERMINAL branch on it\n")
		return driveAuditBudgetRefused
	}

	if !given["--started-at"] || values["--started-at"] == "" {
		return refuse("the following arguments are required: --started-at")
	}

	started, err := driveAuditBudgetParseStamp(values["--started-at"], "started-at")
	if err != nil {
		return refuse(err.Error())
	}

	now := time.Now()
	if values["--now"] != "" {
		now, err = driveAuditBudgetParseStamp(values["--now"], "now")
		if err != nil {
			return refuse(err.Error())
		}
	}

	audited, err := driveAuditBudgetNonNegative(values["--audited"], "audited")
	if err != nil {
		return refuse(err.Error())
	}
	total, err := driveAuditBudgetNonNegative(values["--total"], "total")
	if err != nil {
		return refuse(err.Error())
	}

	budget, err := strconv.Atoi(strings.TrimSpace(values["--budget-seconds"]))
	if err != nil {
		return refuse(fmt.Sprintf("--budget-seconds is not an integer: %q", values["--budget-seconds"]))
	}
	if budget <= 0 {
		return refuse(fmt.Sprintf("--budget-seconds must be positive: %d", budget))
	}

	// Keep the sub-second precision for the sign test: a start less than one second
	// ahead truncates to 0 as an integer and would read as CONTINUE, while the Python
	// tool compared the float and refused it.
	elapsed := now.Sub(started).Seconds()
	if elapsed < 0 {
		fmt.Fprintf(stderr,
			"drive-audit-budget: REFUSED -- --started-at is %ds in the future (clock skew, "+
				"or the wrong stamp); an unreadable elapsed time is not a budget verdict\n",
			int64(-elapsed))
		return driveAuditBudgetRefused
	}

	if elapsed >= float64(budget) {
		fmt.Fprintln(stdout, driveAuditBudgetRenderTerminal(int64(elapsed), budget, audited, total))
		return driveAuditBudgetTerminal
	}

	fmt.Fprintf(stdout, "CONTINUE elapsed=%ds remaining=%ds audited=%s\n",
		int64(elapsed), int64(float64(budget)-elapsed), driveAuditBudgetProgress(audited, total))
	return 0
}

// driveAuditBudgetSplitValue removes the mode flag and reports whether it was present.
func driveAuditBudgetSplitValue(args []string) ([]string, bool) {
	rest := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if a == driveAuditBudgetValueFlag {
			found = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, found
}
