// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper standdown-order` — `standdown-order.py`'s `is_stopped(block)`
// behind a verb, so `open-queue.py`, `worker-keepalive.py` and `close-worker.py`
// reach the rule without loading the script by path.
//
// The rule it carries is the one that must not drift: skip when `stopped` is
// truthy AND any of (no readable `stop_date`, the flag does not admit, no
// readable `flag_set_at`, `stop_date` strictly newer than `flag_set_at`). A tie
// opens the row.
func init() {
	registerSubcommand("standdown-order", func(argv []string) int {
		return runStanddownOrder(argv, os.Stdout, os.Stderr)
	})
}

// standdownOrderResult is the JSON shape a caller parses. `skip` is the whole
// answer the Python function returns, named the same way its callers use it.
type standdownOrderResult struct {
	Skip bool `json:"skip"`
}

// runStanddownOrder dispatches one invocation:
// `standdown-order --file <path> [--json]`.
func runStanddownOrder(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("standdown-order", flag.ContinueOnError)
	fs.SetOutput(errOut)
	file := fs.String("file", "", "page whose frontmatter block is read")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")

	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *file == "" {
		fmt.Fprintln(errOut, "usage: claude-wrapper standdown-order --file <path> [--json]")
		return 2
	}

	result := standdownOrderResult{Skip: pkg.IsStopped(readFrontmatterBlock(*file))}

	if *asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			fmt.Fprintf(errOut, "standdown-order: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(out, "skip=%t\n", result.Skip)
	return 0
}
