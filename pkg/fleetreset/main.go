// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"fmt"
	"io"
	"strconv"
)

// ConfirmToken is the value `--confirm` must carry before anything is cleared.
const ConfirmToken = "fleet-reset"

// Args is the verb's parsed input.
type Args struct {
	Root           string
	Confirm        string
	DryRun         bool
	StripTaskLinks bool
	TaskDirs       []string
	Grace          float64
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stores     func(root string) Stores
	TaskDirs   func(explicit []string) []string
	Stop       func(stores Stores, dryRun bool, grace float64) ([]string, []Survivor, int)
	ClearDir   func(dir string, dryRun bool) (int, int)
	ClearFile  func(path string, before int, dryRun bool) (int, int)
	CountHolds func(path string) int
	FileCount  func(path string) int
	Registry   func(dir string) []RegistryEntry
	Snapshot   func(ids []string) *LinkState
	Strip      func(dirs []string, dryRun bool, state *LinkState) (int, int, int)
	Out        io.Writer
}

// Main runs the verb and returns its exit code.
//
// ⚠️ **The confirm token is checked BEFORE anything is read**, so a refused run cannot even
// measure the fleet: a destructive verb that reports counts before refusing has told the
// operator the fleet is there and then declined to act on it, which is worse than silence.
func Main(args Args, deps MainDeps) int {
	if !args.DryRun && args.Confirm != ConfirmToken {
		_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: refusing to act without --confirm %s. "+
			"Nothing was read and nothing was changed.\n", ConfirmToken)
		return 2
	}
	dirs := []string{}
	if args.StripTaskLinks {
		dirs = deps.TaskDirs(args.TaskDirs)
		if len(dirs) == 0 {
			_, _ = fmt.Fprintln(deps.Out,
				"❌ fleet-reset: --strip-task-links found no task directory; pass --task-dir.")
			return 2
		}
	}
	stores := deps.Stores(args.Root)

	// ⚠️ The snapshot is taken BEFORE any destructive step, so a dry run and a real run
	// decide from the same fleet state.
	var state *LinkState
	if args.StripTaskLinks {
		state = deps.Snapshot(AllSessionIDs(dirs))
	}

	_, _ = fmt.Fprintf(deps.Out, "fleet-reset: root %s%s%s\n", stores.Root,
		flagLabel(args.DryRun, " · dry-run"),
		flagLabel(args.StripTaskLinks, " · strip-task-links"))

	_, _ = fmt.Fprintln(deps.Out, "1. sessions — stop before the registry is cleared")
	lines, survivors, kept := deps.Stop(stores, args.DryRun, args.Grace)
	for _, line := range lines {
		_, _ = fmt.Fprintln(deps.Out, line)
	}
	after := kept
	if !args.DryRun {
		after = len(deps.Registry(stores.Sessions))
	}
	_, _ = fmt.Fprintf(deps.Out, "   sessions         %d → %d\n",
		len(deps.Registry(stores.Sessions)), after)

	_, _ = fmt.Fprintln(deps.Out, "2. five stores")
	wmBefore, wmAfter := deps.ClearDir(stores.WorkerManager, args.DryRun)
	oiBefore, oiAfter := deps.ClearDir(stores.OpenItems, args.DryRun)
	hBefore, hAfter := deps.ClearFile(stores.Holds, deps.CountHolds(stores.Holds), args.DryRun)
	sBefore, sAfter := deps.ClearFile(stores.Snapshot, deps.FileCount(stores.Snapshot), args.DryRun)
	_, _ = fmt.Fprintf(deps.Out, "   worker-manager   %d → %d\n", wmBefore, wmAfter)
	_, _ = fmt.Fprintf(deps.Out, "   open-items       %d → %d\n", oiBefore, oiAfter)
	_, _ = fmt.Fprintf(deps.Out, "   session-holds    %d → %d\n", hBefore, hAfter)
	_, _ = fmt.Fprintf(deps.Out, "   fleet-snapshot   %d → %d\n", sBefore, sAfter)

	if args.StripTaskLinks {
		_, _ = fmt.Fprintln(deps.Out, "3. task-link strip (separate opt-in)")
		_, _ = fmt.Fprintf(deps.Out, "   task dirs        %d\n", len(dirs))
		candidates, stripped, keptLive := deps.Strip(dirs, args.DryRun, state)
		suffix := ""
		if !args.DryRun {
			suffix = " → " + strconv.Itoa(stripped) + " stripped"
		}
		_, _ = fmt.Fprintf(deps.Out, "   candidates       %d%s (kept live: %d)\n",
			candidates, suffix, keptLive)
	} else {
		_, _ = fmt.Fprintln(deps.Out,
			"3. task-link strip — NOT requested (state-only run; task files untouched)")
	}

	// ⚠️ **A survivor exits non-zero.** The Python returns the survivor list and `sys.exit`
	// turns a non-empty list into exit 1; a port that returned 0 would report a clean reset
	// over a process that is still running.
	if len(survivors) > 0 {
		return 1
	}
	return 0
}

// flagLabel is the suffix or "".
func flagLabel(enabled bool, label string) string {
	if enabled {
		return label
	}
	return ""
}
