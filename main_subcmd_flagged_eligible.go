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

// `claude-wrapper flagged-eligible` — the flagged-row eligibility gate (`eligible()` of
// `scripts/flagged-rows.py`) behind a verb, so the Python scripts that loaded the script by
// path reach `pkg.FlaggedEligible` instead.
func init() {
	registerSubcommand("flagged-eligible", func(argv []string) int {
		return runFlaggedEligible(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}

// flaggedEligibleResult is one answer. `reason` is "" when the row is ELIGIBLE (the Python
// `eligible()` returned None) and the consumer's gate token when it is not.
type flaggedEligibleResult struct {
	Reason string `json:"reason"`
}

// flaggedEligibleRequest is one line of a `--batch` stream.
type flaggedEligibleRequest struct {
	Block string `json:"block"`
	Kind  string `json:"kind"`
	Now   string `json:"now"`
}

// runFlaggedEligible is `flagged-eligible [--block TEXT --kind K --now T | --batch]`.
func runFlaggedEligible(argv []string, in io.Reader, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("flagged-eligible", flag.ContinueOnError)
	fs.SetOutput(errOut)
	block := fs.String("block", "", "the page's frontmatter block")
	kind := fs.String("kind", "goal", "row kind: task, goal or topic")
	now := fs.String("now", "", "reference instant (ISO-8601); default now")
	batch := fs.Bool("batch", false, "read newline-delimited JSON requests from stdin")
	_ = fs.Bool("json", false, "emit JSON (the only output mode; accepted for parity)")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *batch {
		return runFlaggedEligibleBatch(in, out, errOut)
	}
	ctx := context.Background()
	instant, err := flaggedEligibleInstant(ctx, *now)
	if err != nil {
		fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
		return 2
	}
	reason := pkg.FlaggedEligible(ctx, *block, *kind, instant, errOut)
	if err := json.NewEncoder(out).Encode(flaggedEligibleResult{Reason: reason}); err != nil {
		fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
		return 1
	}
	return 0
}

// flaggedEligibleInstant resolves the reference instant; empty means now.
func flaggedEligibleInstant(ctx context.Context, value string) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return time.Now(), nil
	}
	return pkg.AsNow(ctx, value)
}

// runFlaggedEligibleBatch answers every request on stdin, one JSON object per line.
func runFlaggedEligibleBatch(in io.Reader, out, errOut io.Writer) int {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	encoder := json.NewEncoder(out)
	ctx := context.Background()
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request flaggedEligibleRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
			return 1
		}
		kind := request.Kind
		if kind == "" {
			kind = "goal"
		}
		instant, err := flaggedEligibleInstant(ctx, request.Now)
		if err != nil {
			fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
			return 1
		}
		reason := pkg.FlaggedEligible(ctx, request.Block, kind, instant, errOut)
		if err := encoder.Encode(flaggedEligibleResult{Reason: reason}); err != nil {
			fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
			return 1
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(errOut, "flagged-eligible: %v\n", err)
		return 1
	}
	return 0
}
