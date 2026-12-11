// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeworker

import (
	"context"
	"fmt"
	"io"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// Run is `close-worker.py`'s `main()`: parse, run the guard sequence, print, and
// return the exit code.
//
// The deps are injected rather than built here so the binary and a test drive the
// same function. A deps value with no anchor or lister makes RunClose refuse
// `not-wired`, which is deliberate: a close that ran with its guards disabled
// would look guarded and not be.
//
// ⚠️ The outcome is DRY-RUN ONLY: nothing is signalled. The real close is not
// ported, so this must not be wired in as the close yet.
func Run(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	deps managerfleet.CloseDeps,
) int {
	args, code, ok := ParseArgs(argv, errOut)
	if !ok {
		fmt.Fprintln(errOut, "❌ usage: close-worker <session-id> [--dry-run] [--self] [--sessions-dir DIR]")
		return code
	}
	if args.SessionsDir != "" {
		deps.RegistryDir = args.SessionsDir
	}

	verdict := managerfleet.RunClose(ctx, deps, args.SessionID, args.DryRun, args.Self)
	// A refusal prints the token first, then the sentence — the token is the
	// caller's contract and must be the first stdout line.
	if verdict.Token != "" {
		fmt.Fprintln(out, verdict.Token)
		if verdict.Detail != "" {
			fmt.Fprintf(out, "❌ %s: %s\n", verdict.Token, verdict.Detail)
		}
	}
	// A close outcome prints its lines: the header, then `self-close` if the
	// caller was closing itself.
	for _, line := range verdict.Lines {
		fmt.Fprintln(out, line)
	}
	return verdict.ExitCode
}
