// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"io"
	"os"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/criteriagate"
	"github.com/bborbe/claude-supervisor/pkg/keepaliveresumes"
	"github.com/bborbe/claude-supervisor/pkg/reapline"
	"github.com/bborbe/claude-supervisor/pkg/stuckidle"
)

// helperCommands is the registry of positional helpers dispatched after
// flag.Parse. Keyed by name like `subcommands`, so the unknown-word guard asks
// the same question this dispatch answers instead of keeping a second list that
// can drift from it.
var helperCommands = map[string]func(args []string, stdout, stderr io.Writer) (int, bool){
	"criterion-gate": func(args []string, stdout, stderr io.Writer) (int, bool) {
		return criteriagate.RunCLI(os.Stdin, stdout, stderr, args), true
	},
	"stuck-idle": func(args []string, stdout, stderr io.Writer) (int, bool) {
		return stuckidle.RunCLI(stdout, stderr, args), true
	},
	"reap-line": func(args []string, stdout, stderr io.Writer) (int, bool) {
		return reapline.RunCLI(stdout, stderr, args, nowFunc), true
	},
	"keepalive-resumes": func(args []string, stdout, stderr io.Writer) (int, bool) {
		return keepaliveresumes.RunCLI(stdout, stderr, args), true
	},
}

// helperCommand dispatches the one-shot helper subcommands ported out of Python.
//
// The shape is `claude-wrapper <name> <args…>`, so the arguments each helper takes
// are the ones its Python script took — a caller swaps `python3 …/criterion-gate.py`
// for `claude-wrapper criterion-gate` and changes nothing else. `flag.Parse` stops
// at the first non-flag word, which is why the name lands in `flag.Args()` and the
// rest of the line is passed through untouched.
//
// It reports whether a helper ran, and the exit code it wants. A name that is not
// a helper is not an error here: the caller decides what a stray positional word
// means — since 2026-12-12 that is `refuseUnknownSubcommand`, which runs after
// this and refuses rather than starting the daemon.
func helperCommand(args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	run, found := helperCommands[args[0]]
	if !found {
		return 0, false
	}
	return run(args[1:], stdout, stderr)
}

// nowFunc is the clock the reap line's stamp is taken from.
func nowFunc() time.Time {
	return libtime.NewCurrentDateTime().Now().Time()
}
