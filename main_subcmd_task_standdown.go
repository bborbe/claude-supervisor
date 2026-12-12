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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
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
	session := fs.String("session", "",
		"stand the page this session stamped down (writes `stopped`/`stop_date` on it)")

	// `--subject`, `--branch` and `--session` TAKE VALUES: without naming them here the
	// hoist would move a following flag in front of the value and `--subject` would
	// swallow it (`--subject --json` → subject="--json").
	if err := fs.Parse(flagsFirst(argv, "--subject", "--branch", "--session")); err != nil {
		return 2
	}
	if *session != "" {
		return runTaskStanddownSession(context.Background(), *session, out, errOut)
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

// runTaskStanddownSession is `task-standdown.py --session`: resolve the page this
// session stamped, then write `stopped: true` + `stop_date` on it.
//
// The verdict vocabulary is the Python's — `stopped`, or `no-task` when no page claims
// the session. `no-task` is NOT a failure: it means the caller is not a worker, which is
// the discriminator `/supervisor:stop` branches on.
func runTaskStanddownSession(ctx context.Context, session string, out, errOut io.Writer) int {
	meta, found := fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}).Meta[session]
	if !found {
		fmt.Fprintln(out, "no-task")
		return 0
	}

	// `vault-cli` defaults to the cwd's vault, which is not the page's. The index
	// carries the path, and a vault root is the tasks/goals folder's parent — the
	// same `<vault>/<tasks_dir>/<title>.md` shape `fleetsessions` walked.
	vault := filepath.Base(filepath.Dir(filepath.Dir(meta.Path)))
	now := time.Now().Format(time.RFC3339)
	for _, pair := range [][2]string{{"stopped", "true"}, {"stop_date", now}} {
		cmd := exec.CommandContext(ctx, "vault-cli", "--vault", vault,
			"task", "set", meta.Title, pair[0], pair[1])
		output, err := cmd.CombinedOutput()
		if err != nil {
			fmt.Fprintf(errOut, "task-standdown: %s on %q: %v: %s\n",
				pair[0], meta.Title, err, strings.TrimSpace(string(output)))
			return 1
		}
	}
	fmt.Fprintf(out, "stopped %s\n", meta.Title)
	return 0
}
