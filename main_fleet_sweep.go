// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The fleet-sweep helpers are four one-shot reads the fleet-sweep and goal-sweep
// readers call. They are flag modes on the installed binary rather than four separate
// binaries, so a command step names the binary it already has — the same shape
// `-crashed-managers-mode` takes.
//
// Each mode is a pure read: it never builds the supervisor, binds no listener and
// writes no state.

// fleetSweepListFlag collects a repeatable string flag.
type fleetSweepListFlag []string

// String renders the collected values for the flag package's usage output.
func (f *fleetSweepListFlag) String() string { return fmt.Sprint(*f) }

// Set appends one value.
func (f *fleetSweepListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var (
	// sweep-buckets
	sweepBucketsMode = flag.String("sweep-buckets-mode", "",
		"read the wrapper's sweep buckets and exit: text (the pages= line) or json")
	sweepBucketsBaseURL = flag.String("sweep-buckets-base-url", "",
		"wrapper base URL (default: $SUPERVISOR_WRAPPER_URL or http://localhost:18090)")
	sweepBucketsSubjects fleetSweepListFlag

	// expired-defer
	expiredDeferMode = flag.String("expired-defer-mode", "",
		"count tasks at in_progress with a lapsed defer_date and exit: text, json or check")
	expiredDeferToday = flag.String("expired-defer-today", "",
		"YYYY-MM-DD to treat as today (default: the local date)")
	expiredDeferRoots fleetSweepListFlag

	// a2a-liveness
	a2aLivenessTask = flag.String("a2a-liveness-task", "",
		"resolve one task's remote row to LIVE / FINISHED / ORPHAN / UNVERIFIED / NOT-REMOTE and exit")
	a2aLivenessEndpoint = flag.String("a2a-liveness-endpoint", "",
		"attention store base URL (default: $ATTENTION_STORE_URL or http://localhost:18080)")
	a2aLivenessScriptsDir = flag.String("a2a-liveness-scripts-dir", "",
		"directory holding session-ids.py and session-liveness.py (default: the deployed marketplace clone)")

	// unclaimable-tasks
	unclaimableTasksMode = flag.String("unclaimable-tasks-mode", "",
		"render the digest's unclaimable: section and exit: text or json")
	unclaimableTasksSince = flag.String("unclaimable-tasks-since", pkg.UnclaimableDefaultSince,
		"earliest window date counted as recent")
	unclaimableTasksLimit = flag.Int("unclaimable-tasks-limit", 10,
		"max recent rows to print")
	unclaimableTasksRoots fleetSweepListFlag
)

func init() {
	flag.Var(&sweepBucketsSubjects, "sweep-buckets-subject",
		"subject to read; repeatable, at least one required")
	flag.Var(&expiredDeferRoots, "expired-defer-root",
		"task root to scan; repeatable (default: the three vault task roots)")
	flag.Var(&unclaimableTasksRoots, "unclaimable-tasks-root",
		"directory to scan instead of the configured vaults; repeatable")
}

// maybeRunFleetSweepHelpers runs whichever fleet-sweep helper mode is selected and
// exits the process. It is one call site so main gains one line, not four.
func maybeRunFleetSweepHelpers(ctx context.Context) {
	if *sweepBucketsMode != "" {
		os.Exit(runSweepBucketsMode(ctx))
	}
	if *expiredDeferMode != "" {
		os.Exit(runExpiredDeferMode(ctx))
	}
	if *a2aLivenessTask != "" {
		os.Exit(runA2ALivenessMode(ctx))
	}
	if *unclaimableTasksMode != "" {
		os.Exit(runUnclaimableTasksMode(ctx))
	}
}

func runSweepBucketsMode(ctx context.Context) int {
	mode := *sweepBucketsMode
	if mode != "text" && mode != "json" {
		fmt.Fprintf(os.Stderr, "unknown -sweep-buckets-mode %q (want text or json)\n", mode)
		return pkg.SweepBucketsExitUsage
	}
	return pkg.RunSweepBuckets(ctx, pkg.SweepBucketsConfig{
		Subjects:   sweepBucketsSubjects,
		BaseURL:    *sweepBucketsBaseURL,
		BaseURLEnv: os.Getenv("SUPERVISOR_WRAPPER_URL"),
		JSON:       mode == "json",
	}, os.Stdout, os.Stderr)
}

// expiredDeferDefaultRoots are the three task roots the vault's regression metric names.
// `private-agent` keeps its tasks under `tasks/`; the two Obsidian vaults use the
// numbered `25 Tasks/`. They live here rather than in `pkg` so the library carries no
// home-directory path.
func expiredDeferDefaultRoots() []string {
	return []string{
		expandHome("~/Documents/Obsidian/private-personal/25 Tasks"),
		expandHome("~/Documents/Obsidian/private-agent/tasks"),
		expandHome("~/Documents/Obsidian/seibert-personal/25 Tasks"),
	}
}

func runExpiredDeferMode(ctx context.Context) int {
	mode := *expiredDeferMode
	if mode != "text" && mode != "json" && mode != "check" {
		fmt.Fprintf(os.Stderr, "unknown -expired-defer-mode %q (want text, json or check)\n", mode)
		return pkg.ExpiredDeferExitUsage
	}
	roots := expiredDeferRoots
	if len(roots) == 0 {
		roots = expiredDeferDefaultRoots()
	}
	return pkg.RunExpiredDefer(ctx, pkg.ExpiredDeferConfig{
		Roots: roots,
		Today: *expiredDeferToday,
		JSON:  mode == "json",
		Check: mode == "check",
	}, os.Stdout, os.Stderr)
}

func runA2ALivenessMode(ctx context.Context) int {
	return pkg.RunA2ALiveness(ctx, pkg.A2ALivenessConfig{
		TaskFile:    *a2aLivenessTask,
		Endpoint:    *a2aLivenessEndpoint,
		EndpointEnv: os.Getenv("ATTENTION_STORE_URL"),
		ScriptsDir:  *a2aLivenessScriptsDir,
	}, os.Stdout, os.Stderr)
}

func runUnclaimableTasksMode(ctx context.Context) int {
	mode := *unclaimableTasksMode
	if mode != "text" && mode != "json" {
		fmt.Fprintf(os.Stderr, "unknown -unclaimable-tasks-mode %q (want text or json)\n", mode)
		return pkg.UnclaimableExitUsage
	}
	return pkg.RunUnclaimableTasks(ctx, pkg.UnclaimableConfig{
		Since: *unclaimableTasksSince,
		Limit: *unclaimableTasksLimit,
		Roots: unclaimableTasksRoots,
		JSON:  mode == "json",
	}, os.Stdout, os.Stderr)
}
