// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadcheck

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

const usageLine = "usage: transport-read-check [-h] [--capture] [tree]"

// Main is the `transport-read-check` CLI. Same arguments, stdout and exit codes as
// the Python: an optional tree path (the label in the output line), and --capture
// to print each site's raw three-state values and exit 0.
func Main(stdout io.Writer, args []string) int {
	tree := ""
	capture := false
	for _, arg := range args {
		switch {
		case arg == "--capture":
			capture = true
		case arg == "-h" || arg == "--help":
			printUsage(stdout)
			return 0
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintln(os.Stderr, usageLine)
			return 2
		case tree == "":
			tree = arg
		default:
			fmt.Fprintln(os.Stderr, usageLine)
			return 2
		}
	}
	if tree == "" {
		if wd, err := os.Getwd(); err == nil {
			tree = wd
		}
	}
	ctx := context.Background()
	if capture {
		fmt.Fprintf(stdout, "== three-state captures — %s\n", tree)
		for _, row := range Capture(ctx) {
			fmt.Fprintf(stdout, "  %s\n", row.Name)
			fmt.Fprintf(stdout, "    broken        -> %s\n", row.Broken)
			fmt.Fprintf(stdout, "    healthy-empty -> %s\n", row.Empty)
		}
		return 0
	}
	checked, failures := Check(ctx)
	if len(failures) > 0 {
		fmt.Fprintf(stdout, "❌ %d/%d checks failed against %s\n\n", len(failures), checked, tree)
		for _, failure := range failures {
			fmt.Fprintf(stdout, "  · %s: %s\n", failure.Label, failure.Detail)
		}
		return 1
	}
	fmt.Fprintf(stdout, "✅ %d/%d checks passed against %s\n", checked, checked, tree)
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Three-state consistency check for every enumerated transport read.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Drives each Go transport-read accessor into the three states a transport read")
	fmt.Fprintln(w, "can be in — broken, healthy-empty, healthy-with-content — and asserts the")
	fmt.Fprintln(w, "accessor tells them apart.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, usageLine)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "positional arguments:")
	fmt.Fprintln(w, "  tree         label for the tree the check runs against (default: current directory)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "options:")
	fmt.Fprintln(w, "  -h, --help   show this help message and exit")
	fmt.Fprintln(w, "  --capture    print each site's raw three-state values and exit")
}
