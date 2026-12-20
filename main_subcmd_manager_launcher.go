// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper manager-launcher` — print the launcher a MANAGER session opens on, and
// why. The Go home of `scripts/manager-launcher.py`'s CLI, so the Python callers that
// loaded the script by path reach `pkg.ManagerLauncherResolveOwn` instead.
func init() {
	registerSubcommand("manager-launcher", func(argv []string) int {
		return runManagerLauncher(argv, os.Stdout, os.Stderr)
	})
}

// runManagerLauncher is `manager-launcher <launcher> [<page>] [--default-source S]`.
//
// Prints `<launcher path>\t<source>`; source one of `subject` / `manager-default` /
// `claude-sibling` / `vault`; exits 1 with a reason on stderr when the result is unsafe or
// missing.
func runManagerLauncher(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("manager-launcher", flag.ContinueOnError)
	fs.SetOutput(errOut)
	defaultSource := fs.String("default-source", "vault",
		"provenance of the handed-in launcher: manager-default or vault")
	if err := fs.Parse(flagsFirst(argv, "--default-source")); err != nil {
		return 2
	}
	args := fs.Args()
	if len(args) < 1 {
		fmt.Fprintln(errOut,
			"usage: claude-wrapper manager-launcher <launcher> [<page>] [--default-source manager-default|vault]")
		return 2
	}
	launcher := args[0]
	page := ""
	if len(args) > 1 {
		page = args[1]
	}
	if *defaultSource != "manager-default" && *defaultSource != "vault" {
		fmt.Fprintln(errOut, "manager-launcher: --default-source must be manager-default or vault")
		return 2
	}
	own := ""
	if page != "" {
		own = pkg.FlaggedField(pkg.FlaggedReadBlock(page), "manager_launcher")
	}
	name, source := pkg.ManagerLauncherResolveOwn(launcher, own, *defaultSource)
	if name == "" {
		fmt.Fprintln(errOut, source)
		return 1
	}
	fmt.Fprintf(out, "%s\t%s\n", name, source)
	return 0
}
