// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// sweep-buckets is a one-shot read the fleet-sweep reader calls. It is a flag mode on
// the installed binary rather than a separate binary, so a command step names the binary
// it already has — the same shape `-crashed-managers-mode` takes.
//
// The mode is a pure read: it never builds the supervisor, binds no listener and writes
// no state.

// sweepBucketsListFlag collects a repeatable string flag.
type sweepBucketsListFlag []string

// String renders the collected values for the flag package's usage output.
func (f *sweepBucketsListFlag) String() string { return fmt.Sprint(*f) }

// Set appends one value.
func (f *sweepBucketsListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var (
	sweepBucketsMode = flag.String("sweep-buckets-mode", "",
		"read the wrapper's sweep buckets and exit: text (the pages= line) or json")
	sweepBucketsBaseURL = flag.String("sweep-buckets-base-url", "",
		"wrapper base URL (default: $SUPERVISOR_WRAPPER_URL or http://localhost:18090)")
	sweepBucketsSubjects sweepBucketsListFlag
)

func init() {
	flag.Var(&sweepBucketsSubjects, "sweep-buckets-subject",
		"subject to read; repeatable, at least one required")
}

// maybeRunSweepBuckets runs the one-shot read and exits when its mode flag is set.
func maybeRunSweepBuckets(ctx context.Context) {
	if *sweepBucketsMode == "" {
		return
	}
	os.Exit(runSweepBucketsMode(ctx))
}

func runSweepBucketsMode(ctx context.Context) int {
	mode := *sweepBucketsMode
	if mode != "text" && mode != "json" {
		fmt.Fprintf(os.Stderr, "unknown -sweep-buckets-mode %q (want text or json)\n", mode)
		return pkg.SweepBucketsExitUsage
	}
	return pkg.RunSweepBuckets(ctx, pkg.SweepBucketsConfig{
		Subjects:   sweepBucketsSubjects,
		BaseURL:    *sweepBucketsBaseURL,
		BaseURLEnv: os.Getenv("SUPERVISOR_WRAPPER_URL"),
		JSON:       mode == "json",
	}, os.Stdout, os.Stderr)
}
