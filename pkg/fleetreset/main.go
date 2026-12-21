// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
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
	Lock       func(stores Stores, dryRun bool) (func(), error)
	TaskVaults func(explicit []string) []VaultRef
	Stop       func(stores Stores, dryRun bool, grace float64) ([]string, []Survivor, int)
	ClearDir   func(dir string, dryRun bool) (int, int)
	ClearFile  func(path string, before int, dryRun bool) (int, int)
	CountHolds func(path string) int
	FileCount  func(path string) int
	Registry   func(dir string) []RegistryEntry
	Snapshot   func(stores Stores, ids []string) *LinkState
	// Sessions lists the linked non-terminal session ids across the vaults, read
	// through vault-api. An error fails the run closed: a snapshot built from an
	// outage would probe nothing.
	Sessions func(ctx context.Context, vaults []VaultRef) ([]string, error)
	Strip    func(ctx context.Context, vaults []VaultRef, dryRun bool, state *LinkState) (int, int, int, error)
	Out      io.Writer
}

// Main runs the verb and returns its exit code.
//
// ⚠️ **The confirm token is checked BEFORE anything is read**, so a refused run cannot even
// measure the fleet: a destructive verb that reports counts before refusing has told the
// operator the fleet is there and then declined to act on it, which is worse than silence.
func Main(args Args, deps MainDeps) int {
	if !args.DryRun && args.Confirm != ConfirmToken {
		_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: refusing to act without --confirm %s. "+
			"Nothing was changed. Run --dry-run first to see the plan.\n", ConfirmToken)
		return 2
	}
	root := expandHome(args.Root)
	if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) == "/" {
		_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: refusing invalid root %q\n", args.Root)
		return 2
	}
	ctx := context.Background()
	stores := deps.Stores(args.Root)
	vaults := []VaultRef{}
	if args.StripTaskLinks {
		vaults = deps.TaskVaults(args.TaskDirs)
		if len(vaults) == 0 {
			_, _ = fmt.Fprintln(deps.Out,
				"❌ fleet-reset: --strip-task-links found no task directory; pass --task-dir.")
			return 2
		}
	}
	if deps.Lock != nil {
		release, err := deps.Lock(stores, args.DryRun)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: lock failed: %v\n", err)
			return 1
		}
		defer release()
	}

	// ⚠️ The snapshot is taken BEFORE any destructive step, so a dry run and a real run
	// decide from the same fleet state.
	var state *LinkState
	if args.StripTaskLinks {
		ids, scanErr := deps.Sessions(ctx, vaults)
		if scanErr != nil {
			_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: task scan failed: %v\n", scanErr)
			return 1
		}
		state = deps.Snapshot(stores, ids)
	}

	mode := " · state-only"
	if args.StripTaskLinks {
		mode = " · strip-task-links"
	}
	_, _ = fmt.Fprintf(deps.Out, "🧨 FLEET RESET · root %s%s%s\n", stores.Root,
		flagLabel(args.DryRun, " · dry-run"), mode)

	_, _ = fmt.Fprintln(deps.Out, "1. sessions — stop before the registry is cleared")
	sessionsBefore := len(deps.Registry(stores.Sessions))
	lines, survivors, kept := deps.Stop(stores, args.DryRun, args.Grace)
	for _, line := range lines {
		_, _ = fmt.Fprintln(deps.Out, line)
	}
	after := kept
	if !args.DryRun {
		after = len(deps.Registry(stores.Sessions))
	}
	_, _ = fmt.Fprintf(deps.Out, "   sessions         %d → %d\n", sessionsBefore, after)

	_, _ = fmt.Fprintln(deps.Out, "2. five stores")
	wmBefore, wmAfter := deps.ClearDir(stores.WorkerManager, args.DryRun)
	oiBefore, oiAfter := deps.ClearDir(stores.OpenItems, args.DryRun)
	if stores.LegacyOpenItems != "" {
		lb, la := deps.ClearDir(stores.LegacyOpenItems, args.DryRun)
		oiBefore, oiAfter = oiBefore+lb, oiAfter+la
	}
	hBefore, hAfter := deps.ClearFile(stores.Holds, deps.CountHolds(stores.Holds), args.DryRun)
	if stores.LegacyHolds != "" {
		lb, la := deps.ClearFile(stores.LegacyHolds, deps.CountHolds(stores.LegacyHolds), args.DryRun)
		hBefore, hAfter = hBefore+lb, hAfter+la
	}
	sBefore, sAfter := deps.ClearFile(stores.Snapshot, deps.FileCount(stores.Snapshot), args.DryRun)
	_, _ = fmt.Fprintf(deps.Out, "   worker-manager   %d → %d\n", wmBefore, wmAfter)
	_, _ = fmt.Fprintf(deps.Out, "   open-items       %d → %d\n", oiBefore, oiAfter)
	_, _ = fmt.Fprintf(deps.Out, "   session-holds    %d → %d\n", hBefore, hAfter)
	_, _ = fmt.Fprintf(deps.Out, "   fleet-snapshot   %d → %d\n", sBefore, sAfter)
	storeFailed := wmAfter > 0 || oiAfter > 0 || hAfter > 0 || sAfter > 0
	if storeFailed {
		_, _ = fmt.Fprintln(deps.Out, "❌ fleet-reset: a store could not be cleared; see counts above")
	}

	stripFailed := false
	if args.StripTaskLinks {
		_, _ = fmt.Fprintln(deps.Out, "3. task-link strip (separate opt-in)")
		_, _ = fmt.Fprintf(deps.Out, "   task dirs        %d\n", len(vaults))
		candidates, stripped, keptLive, stripErr := deps.Strip(ctx, vaults, args.DryRun, state)
		suffix := ""
		if !args.DryRun {
			suffix = " → " + strconv.Itoa(stripped) + " stripped"
		}
		_, _ = fmt.Fprintf(deps.Out, "   candidates       %d%s (kept live: %d)\n",
			candidates, suffix, keptLive)
		if stripErr != nil {
			stripFailed = true
			_, _ = fmt.Fprintf(deps.Out, "❌ fleet-reset: task-link strip failed: %v\n", stripErr)
		}
	} else {
		_, _ = fmt.Fprintln(deps.Out,
			"3. task-link strip — NOT requested (state-only run; task files untouched)")
	}

	// ⚠️ **A survivor exits 3, not 1.** The Python prints a warning naming each survivor and
	// returns 3; the released CHANGELOG records the same contract. A port returning 0 would
	// report a clean reset over a process that is still running, and returning 1 would
	// collide with the store-failure code the callers already branch on.
	if len(survivors) > 0 {
		labels := make([]string, 0, len(survivors))
		for _, survivor := range survivors {
			labels = append(labels, fmt.Sprintf("%s (pid %d)", survivor.Label, survivor.PID))
		}
		_, _ = fmt.Fprintf(deps.Out, "⚠️ %d session(s) survived the stop and kept their registry "+
			"entry: %s\n", len(survivors), strings.Join(labels, ", "))
	}
	if storeFailed || stripFailed {
		return 1
	}
	if len(survivors) > 0 {
		return 3
	}
	_, _ = fmt.Fprintf(deps.Out, "✅ fleet-reset complete%s\n",
		flagLabel(args.DryRun, " (dry-run — nothing changed)"))
	return 0
}

// flagLabel is the suffix or "".
func flagLabel(enabled bool, label string) string {
	if enabled {
		return label
	}
	return ""
}
