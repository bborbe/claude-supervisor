// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// paneWakeGuardReadTimeout bounds one `wezterm cli get-text`.
//
// ⚠️ `--escapes` is NOT optional. `pkg.VisibleIsDim` parses SGR positionally, so a read
// without the escapes cannot tell a dim suggestion from typed text — and this guard's
// whole job is refusing to type into a composer that holds a human's words. The Python
// (`pane-wake-guard.py`'s `read_pane`) passes the same flag for the same reason.
const paneWakeGuardReadTimeout = 10 * time.Second

func init() {
	registerSubcommand("pane-wake-guard", runPaneWakeGuard)
}

// runPaneWakeGuard is `pane-wake-guard.py`'s CLI: one verdict on stdout, and an exit
// code that is NOT a boolean — 0 wake, 1 skip, 2 anything else.
//
// ⚠️ The 2 is load-bearing: `manager-wake.py` treats an unreadable guard differently
// from a refusal — "cannot tell" must not read as "do not wake", or a transport fault
// would silently stop every wake.
func runPaneWakeGuard(argv []string) int {
	flags := flag.NewFlagSet("pane-wake-guard", flag.ContinueOnError)
	paneID := flags.String("pane-id", "", "wezterm pane id")
	textFile := flags.String("text-file", "", "read the screen from this file instead of a pane")
	allowMachineWait := flags.Bool("allow-machine-wait", false, "a sweep-gate wake may pass a declared machine wait")
	subjectState := flags.String("subject-state", "", "`manager-liveness --state`'s first field")
	blockedReason := flags.String("blocked-reason", "", "the subject's own blocked reason")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if (*paneID == "") == (*textFile == "") {
		fmt.Fprintln(os.Stderr, "pane-wake-guard: exactly one of --pane-id or --text-file")
		return 2
	}

	var text *string
	if *textFile != "" {
		body, err := os.ReadFile(*textFile)
		if err != nil {
			// A missing file is the unreadable arm, not a refusal — the same `None`
			// the Python's `open()` failure produces.
			text = nil
		} else {
			value := string(body)
			text = &value
		}
	} else {
		text = readPaneForGuard(*paneID)
	}

	verdict := pkg.PaneGuardVerdictWithReason(text, *allowMachineWait, *subjectState, *blockedReason)
	fmt.Println(verdict)
	switch {
	case pkg.IsWakeVerdict(verdict):
		return 0
	case strings.HasPrefix(verdict, "skip:"):
		return 1
	default:
		return 2
	}
}

// readPaneForGuard is `read_pane()`: the visible screen with escapes, or nil when the
// read could not run. Nil, never an empty string — an empty pane and an unreadable one
// are different verdicts.
func readPaneForGuard(paneID string) *string {
	ctx, cancel := context.WithTimeout(context.Background(), paneWakeGuardReadTimeout)
	defer cancel()
	out, err := exec.CommandContext( // #nosec G204 -- argv, never a shell
		ctx, "wezterm", "cli", "get-text", "--escapes", "--pane-id", paneID,
	).Output()
	if err != nil {
		return nil
	}
	value := string(out)
	return &value
}
