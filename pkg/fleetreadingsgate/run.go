// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetreadingsgate is the Go port of `scripts/fleet-readings-gate.py`: the
// gate that decides whether the fleet readings block would render differently.
//
// Contract: stdout carries `CHANGE <reason>` or `NOCHANGE`; every failure path writes
// to stderr only and exits `2`; a successful resolve prints `park: <basis>` on stderr.
// Exit codes: `0` no change, `10` change, `2` failure. Fail-open, never fail-closed.
//
// The digest covers the readings' inputs: task pages, goal/topic/objective pages, the
// four current periodic plans, manager-liveness records and derived states, next-focus
// dismissals, plugin state, live membership and entrypoints, service states, the alert
// firing set, capacity, the keeper episode day and the calendar day (UTC and local).
package fleetreadingsgate

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Run is `claude-wrapper fleet-readings-gate` — the script's CLI surface, kept
// byte-identical: same arguments, stdout, stderr and exit codes.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	args, code, ok := parseArgs(argv, stdout, stderr)
	if !ok {
		return code
	}
	if !isDir(args.tasksDir) {
		fmt.Fprintf(stderr, "fleet-readings-gate: not a directory: %s\n", args.tasksDir)
		return exitFailed
	}
	vault := args.vault
	if vault == "" {
		abs, err := filepath.Abs(args.tasksDir)
		if err != nil {
			abs = args.tasksDir
		}
		vault = filepath.Dir(abs)
	}
	state := args.state
	if state == "" {
		state = defaultStatePath(args.session)
	}
	readState := state
	if args.state == "" && !pathExists(state) {
		legacy := legacyStatePath(args.session)
		if pathExists(legacy) {
			readState = legacy
		}
	}
	nowDT := clock().Now().Time().UTC()
	if args.now != "" {
		parsed := parseDT(args.now)
		if parsed == nil {
			fmt.Fprintf(stderr, "fleet-readings-gate: bad --now: %s\n", args.now)
			return exitFailed
		}
		nowDT = *parsed
	}
	if args.save {
		return runSave(state, stdout, stderr)
	}
	return runCheck(ctx, args, vault, state, readState, nowDT, stdout, stderr)
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// decideVerdict mirrors the script's stored-digest / frozen-crossing comparison.
func decideVerdict(stored *string, digest string, frozenCrossing bool) (string, string) {
	switch {
	case stored == nil:
		return "CHANGE", "no readable stored digest (first run or unreadable state)"
	case frozenCrossing:
		return "CHANGE", "frozen-file threshold crossed"
	case *stored == digest:
		return "NOCHANGE", ""
	default:
		return "CHANGE", "readings inputs moved"
	}
}

func runSave(state string, stdout, stderr io.Writer) int {
	digest := pendingDigest(state)
	basis := "check-time digest"
	if digest == nil {
		if pathExists(pendingPath(state)) {
			fmt.Fprint(stderr, "save: stale pending ignored — baseline not advanced\n")
			clearPending(state)
			return exitNoChange
		}
		fmt.Fprint(stderr,
			"save: refused — no pending digest (the --check did not complete); "+
				"baseline not advanced\n")
		return exitFailed
	}
	if err := saveState(state, *digest, basis); err != nil {
		fmt.Fprintf(stderr, "fleet-readings-gate: refused: cannot write digest store: %s\n", err.Error())
		return exitFailed
	}
	clearPending(state)
	fmt.Fprintln(stdout, "saved")
	return exitNoChange
}

func runCheck(
	ctx context.Context,
	args *cliArgs,
	vault, state, readState string,
	nowDT time.Time,
	stdout, stderr io.Writer,
) int {
	terms, err := collectInputs(ctx, args.tasksDir, vault, nowDT, collectOptions{
		pluginRoot:   args.pluginRoot,
		alertsScript: args.alertsScript,
	})
	if err != nil {
		clearPending(state)
		fmt.Fprintf(stderr, "fleet-readings-gate: refused: %s\n", pythonErrorName(err))
		return exitFailed
	}
	digest := digestOf(terms)
	basis := fmt.Sprintf("%d terms", len(terms))
	if err := writePending(state, digest); err != nil {
		fmt.Fprintf(
			stderr, "fleet-readings-gate: refused: cannot write pending digest: %s\n", err.Error(),
		)
		return exitFailed
	}
	verdict, reason := decideVerdict(storedDigest(readState), digest, args.frozenCross)
	if verdict == "CHANGE" {
		fmt.Fprintf(stdout, "CHANGE %s\n", reason)
	} else {
		fmt.Fprintln(stdout, "NOCHANGE")
	}
	fmt.Fprintf(stderr, "park: %s\n", basis)
	if verdict == "CHANGE" {
		return exitChange
	}
	return exitNoChange
}
