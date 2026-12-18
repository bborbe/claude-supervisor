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
	// topicSweepBudgetValueFlag selects the tool mode: compute the bound's verdict instead
	// of asserting the leg's prose. One `check` key carries both behaviours, because the
	// two scripts existed only because Python had no dispatch.
	topicSweepBudgetValueFlag = "--value"

	// topicSweepBudgetDefaultSeconds is the default wall-clock bound for one act leg's
	// sweep loop. Sized from the measurements: a sweep dispatch costs roughly 1.3-2.3 min
	// and the round's non-sweep legs cost several minutes of their own, so 600 s leaves the
	// rest of the tick for them. A backstop for the large sweep set, NOT a per-round
	// allowance.
	topicSweepBudgetDefaultSeconds = 600

	// topicSweepBudgetRefused is the exit code for unusable arguments -- never a verdict.
	topicSweepBudgetRefused = 2

	// topicSweepBudgetTerminal is the exit code for an exhausted budget.
	topicSweepBudgetTerminal = 3
)

// topicSweepBudgetNonNegative reads a count as a non-negative int. A bad one refuses rather
// than defaulting.
func topicSweepBudgetNonNegative(text, flag string) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, fmt.Errorf("--%s is not an integer: '%s'", flag, text)
	}
	if value < 0 {
		return 0, fmt.Errorf("--%s is negative: %d", flag, value)
	}
	return value, nil
}

// topicSweepBudgetProgress renders `<n>/<total>`, or `<n>/?` when no total was passed.
func topicSweepBudgetProgress(swept, total int) string {
	if total == 0 {
		return fmt.Sprintf("%d/?", swept)
	}
	return fmt.Sprintf("%d/%d", swept, total)
}

// topicSweepBudgetRenderTerminal is the TERMINAL line: it names the bound, the reason it
// fired, the overshoot, the last dispatch's duration, the progress and every goal left.
func topicSweepBudgetRenderTerminal(
	elapsed float64, budget, swept, total int, remaining []string, dispatchSeconds *int, reserved bool,
) string {
	left := 0
	if total > 0 && total-swept > 0 {
		left = total - swept
	}
	named := "none named"
	if len(remaining) > 0 {
		named = strings.Join(remaining, ", ")
	}
	cause := fmt.Sprintf("elapsed %ds >= budget %ds", int64(elapsed), budget)
	if reserved {
		cause = fmt.Sprintf("elapsed %ds + last dispatch %ds >= budget %ds",
			int64(elapsed), *dispatchSeconds, budget)
	}
	overshoot := int64(elapsed) - int64(budget)
	if overshoot < 0 {
		overshoot = 0
	}
	last := "none"
	if dispatchSeconds != nil {
		last = fmt.Sprintf("%ds", *dispatchSeconds)
	}
	return fmt.Sprintf(
		"TERMINAL: topic sweep budget exhausted -- %s; overshoot=%ds last-dispatch=%s; "+
			"swept %s goals, %d left unswept: %s -- reported as a failure, never a hold",
		cause, overshoot, last, topicSweepBudgetProgress(swept, total), left, named)
}

// topicSweepBudgetRefuseRemainder reports true when the named remainder does not match
// `total - swept`, and writes the refusal to stderr.
func topicSweepBudgetRefuseRemainder(total, swept int, remaining []string, stderr io.Writer) bool {
	left := 0
	if total > 0 && total-swept > 0 {
		left = total - swept
	}
	if total > 0 && len(remaining) != left {
		fmt.Fprintf(stderr,
			"topic-sweep-budget: REFUSED -- %d goal(s) left unswept but %d `--remaining` "+
				"name(s) given; pass exactly one per unswept goal, and none when none are left "+
				"(a name count that does not match the remainder hides goals while the count "+
				"stays correct)\n", left, len(remaining))
		return true
	}
	return false
}

// topicSweepBudgetValue bounds the topic act leg's sweep loop by wall clock. The caller
// checks it BEFORE each dispatch and stops on TERMINAL: it never sizes the sweep set and
// never drops a goal quietly.
func topicSweepBudgetValue(args []string, stdout, stderr io.Writer) int {
	values := map[string]string{
		"--started-at":       "",
		"--budget-seconds":   strconv.Itoa(topicSweepBudgetDefaultSeconds),
		"--dispatch-seconds": "",
		"--swept":            "0",
		"--total":            "0",
		"--now":              "",
	}
	given := map[string]bool{}
	remaining := []string{}

	i := 0
	for i < len(args) {
		token := args[i]
		name := token
		inline := ""
		hasInline := false
		if before, after, found := strings.Cut(token, "="); found {
			name, inline, hasInline = before, after, true
		}
		isRemaining := name == "--remaining"
		if !isRemaining {
			if _, known := values[name]; !known {
				fmt.Fprintf(stderr, "topic-sweep-budget: REFUSED -- unrecognized argument: %q\n", token)
				return topicSweepBudgetRefused
			}
		}
		var value string
		if hasInline {
			value = inline
			i++
		} else if i+1 < len(args) {
			value = args[i+1]
			i += 2
		} else {
			fmt.Fprintf(stderr, "topic-sweep-budget: REFUSED -- %s given with no value\n", name)
			return topicSweepBudgetRefused
		}
		if isRemaining {
			remaining = append(remaining, value)
			continue
		}
		values[name] = value
		given[name] = true
	}

	refuse := func(msg string) int {
		fmt.Fprintf(stderr, "topic-sweep-budget: REFUSED -- %s\n", msg)
		fmt.Fprint(stderr,
			"  a refused read is not a measurement: take neither the CONTINUE nor the "+
				"TERMINAL branch on it\n")
		return topicSweepBudgetRefused
	}

	if !given["--started-at"] || values["--started-at"] == "" {
		return refuse("the following arguments are required: --started-at")
	}
	started, err := driveAuditBudgetParseStamp(values["--started-at"], "started-at")
	if err != nil {
		return refuse(fmt.Sprintf("--started-at is not an ISO8601 timestamp: '%s'", values["--started-at"]))
	}
	now := time.Now()
	if values["--now"] != "" {
		now, err = driveAuditBudgetParseStamp(values["--now"], "now")
		if err != nil {
			return refuse(fmt.Sprintf("--now is not an ISO8601 timestamp: '%s'", values["--now"]))
		}
	}
	swept, err := topicSweepBudgetNonNegative(values["--swept"], "swept")
	if err != nil {
		return refuse(err.Error())
	}
	total, err := topicSweepBudgetNonNegative(values["--total"], "total")
	if err != nil {
		return refuse(err.Error())
	}
	var dispatchSeconds *int
	if given["--dispatch-seconds"] {
		value, parseErr := topicSweepBudgetNonNegative(values["--dispatch-seconds"], "dispatch-seconds")
		if parseErr != nil {
			return refuse(parseErr.Error())
		}
		dispatchSeconds = &value
	}
	budget, err := strconv.Atoi(strings.TrimSpace(values["--budget-seconds"]))
	if err != nil {
		return refuse(fmt.Sprintf("--budget-seconds is not an integer: '%s'", values["--budget-seconds"]))
	}
	if budget <= 0 {
		return refuse(fmt.Sprintf("--budget-seconds must be positive: %d", budget))
	}

	elapsed := now.Sub(started).Seconds()
	if elapsed < 0 {
		fmt.Fprintf(stderr,
			"topic-sweep-budget: REFUSED -- --started-at is %ds in the future (clock skew, "+
				"or the wrong stamp); an unreadable elapsed time is not a budget verdict\n",
			int64(-elapsed))
		return topicSweepBudgetRefused
	}

	if elapsed >= float64(budget) {
		if topicSweepBudgetRefuseRemainder(total, swept, remaining, stderr) {
			return topicSweepBudgetRefused
		}
		fmt.Fprintln(stdout, topicSweepBudgetRenderTerminal(
			elapsed, budget, swept, total, remaining, dispatchSeconds, false))
		return topicSweepBudgetTerminal
	}

	// The reservation: the bound is not crossed yet, but the next dispatch would be.
	if dispatchSeconds != nil && elapsed+float64(*dispatchSeconds) >= float64(budget) {
		if topicSweepBudgetRefuseRemainder(total, swept, remaining, stderr) {
			return topicSweepBudgetRefused
		}
		fmt.Fprintln(stdout, topicSweepBudgetRenderTerminal(
			elapsed, budget, swept, total, remaining, dispatchSeconds, true))
		return topicSweepBudgetTerminal
	}

	fmt.Fprintf(stdout, "CONTINUE elapsed=%ds remaining=%ds swept=%s\n",
		int64(elapsed), int64(float64(budget)-elapsed), topicSweepBudgetProgress(swept, total))
	return 0
}

// topicSweepBudgetSplitValue removes the mode flag and reports whether it was present.
func topicSweepBudgetSplitValue(args []string) ([]string, bool) {
	rest := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		if a == topicSweepBudgetValueFlag {
			found = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, found
}
