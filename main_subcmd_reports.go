// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The first two `claude-wrapper <name>` helpers, ported from the Python scripts a
// command or agent runs by hand. Each runner only parses arguments and delegates to
// its pkg implementation, so the behaviour is testable without a process.

// init registers this batch with the subcommand dispatcher.
func init() {
	registerSubcommand("closure-name-safe", func(argv []string) int {
		return runClosureNameSafe(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("pane-less-report", func(argv []string) int {
		return runPaneLessReport(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("stamp-check", func(argv []string) int {
		return runStampCheck(argv, os.Stdout, os.Stderr)
	})
}

// runStampCheck is `stamp-check <tasks_dir> [--json]`. The flag may follow the
// positional (the callers write it that way and argparse accepts it), so it is
// lifted out before the FlagSet would stop at the positional.
func runStampCheck(argv []string, out, errOut io.Writer) int {
	var asJSON bool
	var positional []string
	for _, arg := range argv {
		if arg == "--json" || arg == "-json" {
			asJSON = true
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) != 1 {
		fmt.Fprintln(errOut, "usage: stamp-check <tasks_dir> [--json]")
		return 2
	}
	return pkg.RunStampCheck(positional[0], asJSON, out, errOut)
}

// runClosureNameSafe is `closure-name-safe <name>`: exit 0 safe, 1 unsafe, 2 usage.
func runClosureNameSafe(argv []string, out, errOut io.Writer) int {
	if len(argv) != 1 {
		fmt.Fprintln(errOut, "usage: closure-name-safe <name>")
		return 2
	}
	name := argv[0]
	offenders := pkg.ClosureNameOffenders(name)
	if len(offenders) == 0 {
		fmt.Fprintf(out, "SAFE: %s\n", pkg.PyRepr(name))
		return 0
	}
	shown := make([]string, 0, len(offenders))
	for _, char := range offenders {
		shown = append(shown, pkg.PyReprRune(char))
	}
	fmt.Fprintf(out, "UNSAFE: %s carries %s — do not interpolate it into a shell word\n",
		pkg.PyRepr(name), strings.Join(shown, " "))
	return 1
}

// runPaneLessReport is `pane-less-report --session … --pane …`.
func runPaneLessReport(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("pane-less-report", flag.ContinueOnError)
	flags.SetOutput(errOut)
	session := flags.String("session", "", "the manager's session id")
	pane := flags.String("pane", "", "the pane the round resolved; empty = pane-less")
	stateDir := flags.String("state-dir", pkg.PaneLessStateDir(), "state directory")
	threshold := flags.Int("threshold", pkg.PaneLessDefaultThreshold,
		"consecutive pane-less rounds before reporting")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunPaneLessReport(pkg.PaneLessReportConfig{
		Session:   *session,
		Pane:      *pane,
		StateDir:  *stateDir,
		Threshold: *threshold,
	}, out, errOut)
}
