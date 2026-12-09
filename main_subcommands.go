// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import "sort"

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
