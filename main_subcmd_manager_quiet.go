// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	stderrors "errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerquiet"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// `claude-wrapper manager-quiet` — the zero-runnable-tasks check for ONE manager's
// subject, ported from `scripts/manager-quiet.py`. Registered through the shared
// dispatcher in `main_subcommands.go`.
//
// The output contract is the Python's, byte for byte: one line on stdout,
// `<verdict>` TAB `<n_runnable>` TAB `<n_quiet>` TAB `<consecutive_quiet>`, then
// at most one action line (`Sleep until …` / `Stood down: …` / `Self-close: …`),
// then an `Exempt:` line when the subject page carries the marker. The
// still-armed reason goes to STDERR so a caller capturing stdout gets the verdict
// tuple and nothing else.
func init() {
	registerSubcommand("manager-quiet", func(argv []string) int {
		return runManagerQuiet(argv, os.Stdout, os.Stderr)
	})
}

// liveWorkerListerFor is the seam the parity test drives.
//
// The live-worker count is the ONE input to the verdict that comes from outside
// the vault and the state dir, and the Python capture recorded it from whatever
// ledger the machine held. Pinning it is what makes `self-close` (readable, zero
// children) reproducible instead of machine-dependent — the same distinction the
// Python draws between `self-close` and `stood-down` (count unreadable).
var liveWorkerListerFor = pkg.NewEnvLiveWorkerLister

// sourcesFor builds the two vault read seams. The production path reads the
// vault-api index — the same sources `sweepGateConfigFromFlags` wires, so this
// check and the sweep cannot disagree about which rows a subject tracks. The
// parity test swaps in the disk sources, because a fixture vault has no index.
var sourcesFor = func() (sweepgate.SubjectSource, sweepgate.TaskSource) {
	// ⚠️ An EMPTY base URL fails every read (vaultapi_client.go:298). The daemon
	// passes its `--vault-api-url` flag; a standalone subcommand has no flag, so
	// it uses the exported default — the same value the flag defaults to, so the
	// two cannot drift.
	vaultAPI := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	return pkg.NewVaultAPISubjectSource(vaultAPI), pkg.NewVaultAPITaskSource(vaultAPI)
}

// runManagerQuiet is
// `manager-quiet --subject <goal|topic> --vault <abs> [--today D] [--state-dir D]
// [--read-only] [--reset]`.
func runManagerQuiet(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("manager-quiet", flag.ContinueOnError)
	// argparse prints `--help` to STDOUT; `flag` writes usage to whatever output
	// the set holds. Route help to stdout and everything else to stderr so the
	// two streams match the Python's.
	helpRequested := false
	for _, arg := range argv {
		if arg == "-h" || arg == "--help" {
			helpRequested = true
			break
		}
	}
	if helpRequested {
		flags.SetOutput(out)
	} else {
		flags.SetOutput(errOut)
	}
	subject := flags.String("subject", "", "the goal or topic to check")
	vault := flags.String("vault", "", "the vault root, absolute")
	today := flags.String("today", "", "YYYY-MM-DD or a full datetime; defaults to now")
	stateDir := flags.String("state-dir", "", "override the quiet-counter directory")
	readOnly := flags.Bool("read-only", false,
		"report the verdict without recording a tick or moving the counter — "+
			"for callers that only read (the wake)")
	reset := flags.Bool("reset", false, "clear the counter and exit")
	if err := flags.Parse(argv); err != nil {
		// `--help` is a SUCCESSFUL invocation, not a misuse: Python's argparse
		// exits 0 on it, and this subcommand's parity contract is the Python's.
		// Returning 2 here would also make `manager-quiet --help` indistinguishable
		// from an unreadable vault.
		if stderrors.Is(err, flag.ErrHelp) {
			return managerquiet.ExitOK
		}
		return managerquiet.ExitUnreadable
	}
	// ⚠️ Go's `flag.Parse` STOPS at the first non-flag argument and silently
	// ignores everything after it — so `manager-quiet --subject X --vault Y stray
	// --read-only` would drop `--read-only` and take a RECORDING tick, writing the
	// counter the caller meant to only read. argparse refuses the same invocation
	// with exit 2. Refuse anything left over.
	if flags.NArg() > 0 {
		fmt.Fprintf(errOut, "manager-quiet: unrecognized arguments: %s\n",
			strings.Join(flags.Args(), " "))
		return managerquiet.ExitUnreadable
	}
	if *subject == "" || *vault == "" {
		fmt.Fprintln(errOut, "manager-quiet: --subject and --vault are required")
		return managerquiet.ExitUnreadable
	}

	ctx := context.Background()

	if *reset {
		slug, err := sweepgate.Slug(ctx, *subject)
		if err != nil {
			fmt.Fprintln(errOut, err.Error())
			return managerquiet.ExitUnreadable
		}
		resolved := managerquiet.ResolveStateDir(*stateDir)
		if err := managerquiet.WriteQuietState(ctx, slug, 0, 0, resolved); err != nil {
			fmt.Fprintln(errOut, err.Error())
			return managerquiet.ExitUnreadable
		}
		return managerquiet.ExitOK
	}

	// Default to the CURRENT INSTANT: local midnight would keep a row quiet until
	// the next day even after its defer time passed.
	todayKey := time.Now()
	if *today != "" {
		parsed, ok, err := pkg.ParseDeferDate(ctx, *today)
		if err != nil || !ok {
			// A bad --today must REFUSE, never fall through as "now": that would
			// read future defers as quiet and stand the manager down, the opposite
			// of this check's fail-toward-armed invariant.
			fmt.Fprintf(errOut, "manager-quiet: REFUSED — bad --today: %s\n", *today)
			return managerquiet.ExitUnreadable
		}
		todayKey = parsed
	}

	// The vault check runs BEFORE resolution so a caller error is not reported as
	// an unresolvable subject — see managerquiet.VaultRootError.
	if badVault := managerquiet.VaultRootError(*vault); badVault != "" {
		fmt.Fprintln(errOut, badVault)
		return managerquiet.ExitUnreadable
	}

	lister := liveWorkerListerFor()
	subjects, tasks := sourcesFor()
	result, err := managerquiet.Tick(ctx, managerquiet.Options{
		Vault:    *vault,
		Subject:  *subject,
		Today:    todayKey,
		StateDir: *stateDir,
		Record:   !*readOnly,
		Subjects: subjects,
		Tasks:    tasks,
		SessionID: managerquiet.SessionIDFromEnv(),
		LiveWorkers: func(ctx context.Context, sessionID string) (int, bool) {
			workers, known := lister.LiveWorkers(ctx, sessionID)
			if !known {
				return 0, false
			}
			return len(workers), true
		},
		Stderr: errOut,
	})
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return managerquiet.ExitUnreadable
	}

	fmt.Fprintf(out, "%s\t%d\t%d\t%d\n",
		result.Verdict, len(result.Runnable), len(result.Quiet), result.ConsecutiveQuiet)
	switch result.Verdict {
	case managerquiet.VerdictSleepUntil:
		// The wake instant comes from the SAME read that produced the verdict — a
		// caller that recomputed it could arm the wakeup for a different date than
		// the one the sleep was decided on.
		fmt.Fprintf(out, "Sleep until %s\n", result.Trigger)
	case managerquiet.VerdictStoodDown:
		fmt.Fprintf(out, "Stood down: zero runnable tasks; reopen on %s\n", result.Trigger)
	case managerquiet.VerdictSelfClose:
		// The wait-then-close arm: every task terminal and no live worker. The
		// step closes this session with `close-worker.py --self` AFTER
		// `manager-receipt.py --finish`.
		fmt.Fprintln(out,
			"Self-close: every task terminal, no live workers — close this session "+
				"(close-worker.py --self)")
	}
	if result.Exempt.Reason != "" {
		// LAST, never between the verdict and the action line:
		// `commands/steps/round-quiet.md` calls the second line the action line and
		// tells the round to print it verbatim, so an `Exempt:` line printed earlier
		// would displace the stand-down report in the exempt+stood-down case.
		fmt.Fprintf(out, "Exempt: %s — %s\n", managerquiet.ExemptKey, result.Exempt.Reason)
	}
	if len(result.Runnable) > 0 {
		// The reason a subject is still armed is the row that kept it armed; a
		// bare count would send a reader looking for which task it was.
		fmt.Fprintf(errOut, "runnable: %s\n", strings.Join(result.Runnable, ", "))
	}
	return managerquiet.ExitOK
}
