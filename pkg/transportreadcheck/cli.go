// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadcheck

import (
	"context"
	"fmt"
	"io"
	"os"
)

const usageLine = "usage: transport-read-check [-h] [--capture]"

// Main is the `transport-read-check` CLI. It takes no tree argument: the check
// drives the Go accessors compiled into the binary, so there is no tree to read.
// Exit codes match the Python: 0 when every site distinguishes the three states,
// 1 on any failure or a cancelled context, 2 on a usage error.
func Main(ctx context.Context, stdout io.Writer, args []string) int {
	capture, exit := parseArgs(ctx, stdout, args)
	if exit >= 0 {
		return exit
	}
	if capture {
		return printCapture(ctx, stdout)
	}
	checked, failures := Check(ctx)
	if len(failures) > 0 {
		return printFailures(ctx, stdout, checked, failures)
	}
	fmt.Fprintf(stdout, "✅ %d/%d checks passed\n", checked, checked)
	return 0
}

// parseArgs parses the CLI arguments. exit is -1 when the caller should run the
// check, otherwise the exit code to return.
func parseArgs(ctx context.Context, stdout io.Writer, args []string) (capture bool, exit int) {
	for _, arg := range args {
		select {
		case <-ctx.Done():
			return false, 1
		default:
		}
		switch arg {
		case "--capture":
			capture = true
		case "-h", "--help":
			printUsage(stdout)
			return false, 0
		default:
			fmt.Fprintln(os.Stderr, usageLine)
			return false, 2
		}
	}
	return capture, -1
}

func printCapture(ctx context.Context, stdout io.Writer) int {
	fmt.Fprintln(stdout, "== three-state captures")
	for _, row := range Capture(ctx) {
		select {
		case <-ctx.Done():
			fmt.Fprintf(stdout, "❌ cancelled: %v\n", ctx.Err())
			return 1
		default:
		}
		fmt.Fprintf(stdout, "  %s\n", row.Name)
		fmt.Fprintf(stdout, "    broken        -> %s\n", row.Broken)
		fmt.Fprintf(stdout, "    healthy-empty -> %s\n", row.Empty)
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stdout, "❌ cancelled: %v\n", err)
		return 1
	}
	return 0
}

func printFailures(ctx context.Context, stdout io.Writer, checked int, failures []Failure) int {
	fmt.Fprintf(stdout, "❌ %d/%d checks failed\n\n", len(failures), checked)
	for _, failure := range failures {
		select {
		case <-ctx.Done():
			return 1
		default:
		}
		fmt.Fprintf(stdout, "  · %s: %s\n", failure.Label, failure.Detail)
	}
	return 1
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Three-state consistency check for every enumerated transport read.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Drives each Go transport-read accessor into the three states a transport read")
	fmt.Fprintln(w, "can be in — broken, healthy-empty, healthy-with-content — and asserts the")
	fmt.Fprintln(w, "accessor tells them apart. It takes no tree argument: the accessors are")
	fmt.Fprintln(w, "compiled into the binary.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, usageLine)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "options:")
	fmt.Fprintln(w, "  -h, --help   show this help message and exit")
	fmt.Fprintln(w, "  --capture    print each site's raw three-state values and exit")
}
