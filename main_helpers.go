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

// helperCommand dispatches the one-shot helper subcommands ported out of Python.
//
// The shape is `claude-wrapper <name> <args…>`, so the arguments each helper takes
// are the ones its Python script took — a caller swaps `python3 …/criterion-gate.py`
// for `claude-wrapper criterion-gate` and changes nothing else. `flag.Parse` stops
// at the first non-flag word, which is why the name lands in `flag.Args()` and the
// rest of the line is passed through untouched.
//
// It reports whether a helper ran, and the exit code it wants. A name that is not
// a helper is not an error: the daemon path owns the process and a stray
// positional word must not turn a running daemon into a usage failure.
func helperCommand(args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "criterion-gate":
		return criteriagate.RunCLI(os.Stdin, stdout, stderr, args[1:]), true
	case "stuck-idle":
		return stuckidle.RunCLI(stdout, stderr, args[1:]), true
	case "reap-line":
		return reapline.RunCLI(stdout, stderr, args[1:], nowFunc), true
	case "keepalive-resumes":
		return keepaliveresumes.RunCLI(stdout, stderr, args[1:]), true
	default:
		return 0, false
	}
}

// nowFunc is the clock the reap line's stamp is taken from.
func nowFunc() time.Time {
	return libtime.NewCurrentDateTime().Now().Time()
}
