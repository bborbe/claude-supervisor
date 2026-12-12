// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// subcommand is one one-shot helper reachable as `claude-wrapper <name> …`.
//
// The Python it replaces was invoked as `python3 scripts/<name>.py …`; the port
// keeps the arguments, stdout and exit codes and moves the entry point onto the
// installed binary, so no interpreter start sits on the caller's path.
type subcommand struct {
	name string
	run  func(argv []string) int
}

// subcommands is the registry of command-invoked helpers, keyed by name. A name
// here is reserved: `claude-wrapper <name>` never starts the daemon.
//
// ⚠️ Register from the helper's own file with `registerSubcommand` in an
// `init()`, never by editing a shared literal. Two ports land in parallel and a
// shared slice literal is a guaranteed merge conflict; an `init()` append is not.
var subcommands = map[string]func(argv []string) int{}

// registerSubcommand adds one helper to the dispatch table.
func registerSubcommand(name string, run func(argv []string) int) {
	subcommands[name] = run
}

// subcommandNames returns the registered names, sorted — for usage and tests.
func subcommandNames() []string {
	names := make([]string, 0, len(subcommands))
	for name := range subcommands {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// dispatchSubcommand runs a helper named as argv[1] and reports whether it did.
//
// It runs BEFORE flag.Parse so a helper's own flags never reach the daemon's flag
// set: `claude-wrapper stamp-check <dir> --json` would otherwise fail on the
// unknown flag `--json`, and every helper flag would have to be registered on the
// daemon's global set.
func dispatchSubcommand(argv []string) (int, bool) {
	if len(argv) < 2 {
		return 0, false
	}
	run, found := subcommands[argv[1]]
	if !found {
		return 0, false
	}
	return run(argv[2:]), true
}

// unknownSubcommandExit is the exit code a mistyped subcommand returns: 2, the
// shell's "misuse" convention. Deliberately not 1, so a caller can tell "you
// typed a command I do not know" from "the command ran and failed".
const unknownSubcommandExit = 2

// refuseUnknownSubcommand rejects a leftover positional word instead of starting
// the daemon, and reports whether it did.
//
// It runs AFTER every one-shot handler — dispatchSubcommand's registered helpers,
// main.go's pre-flag handlers (asked-ledger, check, send-delivery-drill) and
// helperCommand's positional helpers — and BEFORE anything binds the listener. A
// word still unclaimed at that point cannot be a helper, so the only two readings
// are "typo" and "start the daemon anyway"; the second is what spawned the
// 2026-12-10 orphans.
//
// The defect it closes: a stale build that registered no `manager-liveness`
// subcommand fell through to daemon mode, so `claude-wrapper manager-liveness …`
// booted a second daemon; its liveness tick spawned a child, the caller's
// subprocess timeout killed the daemon, and the child was orphaned to ppid 1.
// Failing loudly beats spawning.
func refuseUnknownSubcommand(args []string, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	word := args[0]
	if strings.HasPrefix(word, "-") {
		// A leftover flag is flag.Parse's business, not a mistyped subcommand.
		return 0, false
	}
	if _, registered := subcommands[word]; registered {
		// Unreachable through main(), where dispatchSubcommand runs first. Kept so
		// the guard is correct on its own rather than only in main()'s ordering.
		return 0, false
	}
	if _, handled := preFlagCommands[word]; handled {
		return 0, false
	}
	if _, handled := helperCommands[word]; handled {
		return 0, false
	}
	fmt.Fprintf(stderr, "claude-wrapper: unknown subcommand %q\n", word)
	fmt.Fprintf(stderr, "known commands: %s\n", strings.Join(subcommandNames(), " "))
	fmt.Fprintf(stderr, "usage: claude-wrapper <command> [args…]\n")
	fmt.Fprintf(stderr, "       claude-wrapper [flags]   # start the daemon\n")
	return unknownSubcommandExit, true
}
