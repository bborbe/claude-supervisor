// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper parked-lever` — one parked-worker lever row. Registered through
// the shared dispatcher in `main_subcommands.go`.

// parkedLeverJumpLinkTimeout is the resolver's budget, as in the Python.
const parkedLeverJumpLinkTimeout = 10 * time.Second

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

// pythonJumpLink resolves a pane id through `jump-link.py`, the sibling script this
// helper composes. An empty answer makes the caller print the `/supervisor:jump`
// fallback, exactly as the Python does when the subprocess fails or says nothing.
//
// The script path comes from the plugin root the step files already name: the env
// override first, then the marketplace checkout.
func pythonJumpLink(pane string) string {
	script := jumpLinkScriptPath()
	if script == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), parkedLeverJumpLinkTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "python3", script, pane)
	output, err := command.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// jumpLinkScriptPath is the first existing `jump-link.py` candidate, or "".
func jumpLinkScriptPath() string {
	candidates := []string{}
	if root := os.Getenv("CLAUDE_PLUGIN_ROOT"); root != "" {
		candidates = append(candidates, filepath.Join(root, "scripts", "jump-link.py"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".claude", "plugins",
			"marketplaces", "claude-supervisor", "scripts", "jump-link.py"))
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}
