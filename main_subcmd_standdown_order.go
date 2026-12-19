// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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
	batch := fs.Bool("batch", false, "read newline-delimited JSON requests from stdin")
	constants := fs.Bool("constants", false, "emit the rule's own truthy set")

	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *batch {
		return runStanddownOrderBatch(os.Stdin, out, errOut)
	}
	if *constants {
		if err := json.NewEncoder(out).Encode(
			map[string]any{"truthy": pkg.StanddownTruthy()}); err != nil {
			fmt.Fprintf(errOut, "standdown-order: %v\n", err)
			return 1
		}
		return 0
	}
	if *file == "" {
		fmt.Fprintln(errOut, "usage: claude-wrapper standdown-order --file <path> [--json]")
		return 2
	}

	row, found, rowErr := standdownOrderRow(*file)
	if rowErr != nil {
		fmt.Fprintf(errOut, "standdown-order: %v\n", rowErr)
		return 1
	}
	result := standdownOrderResult{Skip: found && pkg.IsStoppedRow(row)}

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

// standdownOrderRow resolves the task page's typed vault-api row from its
// filesystem path. found=false is "no such page", which the stand-down predicate
// reads as not stopped; an error is an index outage and fails closed (exit 1).
func standdownOrderRow(path string) (pkg.VaultAPIRow, bool, error) {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	lister := pkg.NewVaultAPILister(client)
	return pkg.VaultRowByFile(context.Background(), client, lister, "task", path)
}

// standdownOrderRequest is one line of a `--batch` stream.
type standdownOrderRequest struct {
	Block string `json:"block"`
	Value string `json:"value"`
	// ParseInstant asks for `ParseInstant(value)` instead of a stop verdict —
	// `close-worker.py` applies the ordering rule to its own flat dict and needs
	// the instant parse, not `IsStopped` on a block.
	ParseInstant bool `json:"parse_instant"`
}

// standdownParseResult is one `parse_instant` answer.
type standdownParseResult struct {
	OK      bool   `json:"ok"`
	Instant string `json:"instant,omitempty"`
}

// runStanddownOrderBatch evaluates every request on stdin and writes one result
// per line, preserving order — one process per row would cost more than the
// interpreter start this port removes.
func runStanddownOrderBatch(in io.Reader, out, errOut io.Writer) int {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	encoder := json.NewEncoder(out)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request standdownOrderRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(errOut, "standdown-order: %v\n", err)
			return 1
		}
		if request.ParseInstant {
			instant, ok := pkg.ParseInstant(request.Value)
			parsed := standdownParseResult{OK: ok}
			if ok {
				parsed.Instant = instant.Format(time.RFC3339)
			}
			if err := encoder.Encode(parsed); err != nil {
				fmt.Fprintf(errOut, "standdown-order: %v\n", err)
				return 1
			}
			continue
		}
		block := request.Block
		if err := encoder.Encode(standdownOrderResult{Skip: pkg.IsStopped(&block)}); err != nil {
			fmt.Fprintf(errOut, "standdown-order: %v\n", err)
			return 1
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "standdown-order: %v\n", err)
		return 1
	}
	return 0
}
