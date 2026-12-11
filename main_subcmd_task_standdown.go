// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// `claude-wrapper task-standdown` — `task-standdown.py`'s marker write behind a
// verb, so `commands/stop.md` and the Python callers reach it without a `python3`
// invocation.
//
// `--dry-run` exists because the SC that covers this verb needs a probe a stub
// cannot satisfy: the dry run must PRINT the path the real write would touch,
// and a non-dry run must actually create it. The path comes from
// `StanddownMarkerPath`, the same derivation the write uses, so the two cannot
// drift.
func init() {
	registerSubcommand("task-standdown", func(argv []string) int {
		return runTaskStanddown(argv, os.Stdout, os.Stderr)
	})
}

// taskStanddownResult is the JSON shape a caller parses. `slug` is absent on a
// dry run — nothing was written, so there is no marker to name.
type taskStanddownResult struct {
	Path   string `json:"path"`
	Slug   string `json:"slug,omitempty"`
	DryRun bool   `json:"dry_run"`
}

// runTaskStanddown dispatches one invocation:
// `task-standdown --subject <name> [--branch task] [--dry-run] [--json]`.
func runTaskStanddown(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("task-standdown", flag.ContinueOnError)
	fs.SetOutput(errOut)
	subject := fs.String("subject", "", "subject to stand down")
	branch := fs.String("branch", "task", "branch the marker is written under")
	dryRun := fs.Bool("dry-run", false, "print the marker path; write nothing")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")

	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *subject == "" {
		fmt.Fprintln(errOut,
			"usage: claude-wrapper task-standdown --subject <name> [--branch task] [--dry-run] [--json]")
		return 2
	}

	config := managerliveness.ConfigFromEnv(os.LookupEnv)
	result := taskStanddownResult{
		Path:   managerliveness.StanddownMarkerPath(config.StateDir, *subject, *branch),
		DryRun: *dryRun,
	}

	if !*dryRun {
		slug, err := pkg.NewStanddownMarkerWriter().
			WriteStanddown(context.Background(), *subject, *branch)
		if err != nil {
			fmt.Fprintf(errOut, "task-standdown: %v\n", err)
			return 1
		}
		result.Slug = slug
	}

	if *asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			fmt.Fprintf(errOut, "task-standdown: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintln(out, result.Path)
	return 0
}
