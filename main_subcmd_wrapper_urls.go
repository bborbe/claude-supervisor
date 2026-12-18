// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper wrapper-urls` — every live session's wrapper target, with a
// private-family row flagged when its target is not a loopback wrapper on port
// 18090. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("wrapper-urls", func(argv []string) int {
		return runWrapperURLs(argv, os.Stdout, os.Stderr)
	})
}

// wrapperURLRootsFlag is a repeatable --root flag.
type wrapperURLRootsFlag []string

func (r *wrapperURLRootsFlag) String() string { return fmt.Sprint(*r) }

func (r *wrapperURLRootsFlag) Set(value string) error {
	*r = append(*r, value)
	return nil
}

// runWrapperURLs is `wrapper-urls [--root DIR ...]`. One row per live session:
// `<session id>  <vault>  <cwd>  <wrapper target>[  FLAGGED]`. A record written
// before the wrapper_url field existed prints `unknown` and is not flagged.
func runWrapperURLs(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("wrapper-urls", flag.ContinueOnError)
	flags.SetOutput(errOut)
	var roots wrapperURLRootsFlag
	flags.Var(&roots, "root",
		"session state root (repeatable); default: both family state roots")
	if err := flags.Parse(argv); err != nil {
		return 2
	}

	ctx := context.Background()
	scanRoots := append([]string(nil), roots...)
	if len(scanRoots) == 0 {
		resolved, err := pkg.DefaultWrapperURLRoots(ctx)
		if err != nil {
			fmt.Fprintln(errOut, "UNREADABLE: "+err.Error())
			return 2
		}
		scanRoots = resolved
	}
	rows, err := pkg.ScanWrapperURLs(ctx, scanRoots)
	if err != nil {
		fmt.Fprintln(errOut, "UNREADABLE: "+err.Error())
		return 2
	}
	for _, row := range rows {
		target := row.WrapperURL
		if target == "" {
			target = "unknown"
		}
		suffix := ""
		if row.Flagged {
			suffix = "  FLAGGED"
		}
		fmt.Fprintf(out, "%s  %s  %s  %s%s\n", row.SessionID, row.Vault, row.Cwd, target, suffix)
	}
	return 0
}
