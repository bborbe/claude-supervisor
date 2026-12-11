// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closeworker is the Go close path — `close-worker.py`'s replacement.
package closeworker

import "io"

// Args is one close invocation.
type Args struct {
	// SessionID is the positional target.
	SessionID string
	// DryRun runs every check and closes nothing.
	DryRun bool
	// SessionsDir overrides the registry directory.
	SessionsDir string
	// Self marks the caller as closing ITS OWN session, which exempts
	// busy-target only.
	Self bool
}

// UsageExitCode is the argparse usage failure: 2, distinct from 1 (refusal) and
// 0 (closed).
const UsageExitCode = 2

// ParseArgs is `parser.parse_args()`.
//
// Parsed by hand rather than with the `flag` package on purpose: Go's flag stops
// at the first non-flag argument, so `close-worker <sid> --dry-run` would leave
// `--dry-run` unparsed and silently close for real. Python's argparse accepts the
// flags in any position, and the caller's own command file writes them after the
// id, so the difference is not academic.
//
// A missing positional is a USAGE failure (2), not a refusal (1) — the Python
// returns 2 for it. The empty check is the Python's `(args.session_id or "").strip()`,
// so a whitespace-only id is a usage failure too, never an unknown-session refusal.
func ParseArgs(argv []string, errOut io.Writer) (Args, int, bool) {
	var (
		args       Args
		positional []string
	)
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--dry-run":
			args.DryRun = true
		case "--self":
			args.Self = true
		case "--sessions-dir":
			if i+1 >= len(argv) {
				return Args{}, UsageExitCode, false
			}
			i++
			args.SessionsDir = argv[i]
		default:
			positional = append(positional, argv[i])
		}
	}
	if len(positional) == 0 {
		return Args{}, UsageExitCode, false
	}
	args.SessionID = trimSpace(positional[0])
	if args.SessionID == "" {
		return Args{}, UsageExitCode, false
	}
	return args, 0, true
}

// trimSpace is `str.strip()` for the session id, written out so the contract is
// visible at the call site rather than buried behind an import.
func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && isSpace(value[start]) {
		start++
	}
	for end > start && isSpace(value[end-1]) {
		end--
	}
	return value[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}
