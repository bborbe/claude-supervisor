// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

// `claude-wrapper parked-lever` — one parked-worker lever row. Registered through
// the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("parked-lever", func(argv []string) int {
		return runParkedLever(argv, os.Stdout, os.Stderr)
	})
}

// runParkedLever is
// `parked-lever --pane <id|-> --waits <text> --lever <text> --owner <owner>`.
func runParkedLever(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("parked-lever", flag.ContinueOnError)
	flags.SetOutput(errOut)
	pane := flags.String("pane", "", "pane id, - for headless, ? for unresolved")
	waits := flags.String("waits", "", "what the worker is parked on")
	lever := flags.String("lever", "", "the one act that clears it")
	owner := flags.String("owner", "", "manager | operator | machine: <watcher>")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunParkedLever(pkg.ParkedLeverConfig{
		Pane:  *pane,
		Waits: *waits,
		Lever: *lever,
		Owner: *owner,
	}, pythonJumpLink, out, errOut)
}

// pythonJumpLink resolves a pane id through the in-process jump-link port
// (`pkg/jumplink`, a port of `scripts/jump-link.py`). The line is always usable:
// the port degrades to the `/supervisor:jump <pane>` fallback when no token is
// configured.
func pythonJumpLink(pane string) string {
	return jumplink.Render(jumplink.DefaultDeps(), pane, false)
}
