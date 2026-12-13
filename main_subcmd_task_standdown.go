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
	clear := fs.Bool("clear", false,
		"release a stand-down: remove `stopped`/`stop_date`/`running` and the marker")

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
			"usage: claude-wrapper task-standdown --subject <name> [--branch task] [--dry-run] [--json] [--clear]")
		return 2
	}
	if *clear {
		return runTaskStanddownClear(context.Background(), *subject, out, errOut)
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

// leafFieldWriter writes or clears one frontmatter field on a page, returning the
// command's combined output for the caller's error message.
//
// A package variable for the reason the deleted Python suite injected `set_field` /
// `remove_field` rather than running the CLI: a spec that ran the real `vault-cli`
// would mutate a real vault page, and a spec that asserted a fake CLI's argv would
// assert the shape of the call rather than the verdict. With this seam the 16
// `test_task_standdown.py` cases — the by-name stamp, the vault-disagreement refusals
// and the `cannot-tell` arms — can assert verdicts.
var leafFieldWriter = func(
	ctx context.Context, vault, title, key, value string, clear bool,
) (string, error) {
	args := []string{"--vault", vault, "task", "set", title, key, value}
	if clear {
		args = []string{"--vault", vault, "task", "clear", title, key}
	}
	output, err := exec.CommandContext(ctx, "vault-cli", args...).CombinedOutput()
	return string(output), err
}

// runTaskStanddownSession is `task-standdown.py --session`: resolve the page this
// session stamped, then write `stopped: true` + `stop_date` on it.
//
// The verdict vocabulary is the Python's — `stopped`, or `no-task` when no page claims
// the session. `no-task` is NOT a failure: it means the caller is not a worker, which is
// the discriminator `/supervisor:stop` branches on.
// leafMarkerClearer removes the `task--<slug>.stopped` state marker. A package variable
// for the same reason as the field writer: the real clearer shells out to the script
// that owns the marker's path, so a spec calling it would touch the live sweep gate.
var leafMarkerClearer = func(ctx context.Context, subject, branch string) error {
	return pkg.NewStanddownMarkerWriter().ClearStanddown(ctx, subject, branch)
}

// leafTaskIndex resolves the page a session stamped. A package variable for the same
// reason as `leafFieldWriter`: `fleetsessions.BuildTaskIndex` walks the configured
// vaults, so a spec that called it would read the real fleet rather than the case.
var leafTaskIndex = func(ctx context.Context) map[string]fleetsessions.TaskMeta {
	return fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}).Meta
}

func runTaskStanddownSession(ctx context.Context, session string, out, errOut io.Writer) int {
	meta, found := leafTaskIndex(ctx)[session]
	if !found {
		fmt.Fprintln(out, "no-task")
		return 0
	}

	// `vault-cli` defaults to the cwd's vault, which is not the page's. The index
	// carries the path, and a vault root is the tasks/goals folder's parent — the
	// same `<vault>/<tasks_dir>/<title>.md` shape `fleetsessions` walked.
	vault := filepath.Base(filepath.Dir(filepath.Dir(meta.Path)))
	now := time.Now().Format(time.RFC3339)

	// ⚠️ `running: false` is written FIRST, and it is written at all — both are the
	// Python's, and both are load-bearing. `running` is the key every current reader
	// PREFERS, with `stopped` as the legacy fallback; a `stopped: true` written before a
	// FAILED `running` write would sit beside a stale `running: true` that wins, so the
	// stop would report success and read as running. Writing the operative key first
	// makes a failure leave nothing behind.
	for _, pair := range [][2]string{{"running", "false"}, {"stopped", "true"}} {
		output, err := leafFieldWriter(ctx, vault, meta.Title, pair[0], pair[1], false)
		if err != nil {
			fmt.Fprintf(out, "cannot-tell\t%s\n", meta.Path)
			fmt.Fprintf(errOut, "task-standdown: %s on %q: %v: %s\n",
				pair[0], meta.Title, err, strings.TrimSpace(output))
			return 1
		}
	}

	// The date is informational, so a failure here is REPORTED and does not undo the
	// stop: `stopped` and `running` are the operative keys and every reader gates on them.
	if output, err := leafFieldWriter(ctx, vault, meta.Title, "stop_date", now, false); err != nil {
		fmt.Fprintf(out, "stopped\t%s\n", meta.Path)
		fmt.Fprintf(errOut,
			"⚠️ stop_date was not written (%v: %s); stopped stands and is what the readers honour\n",
			err, strings.TrimSpace(output))
		return 0
	}
	fmt.Fprintf(out, "stopped %s\n", meta.Title)
	return 0
}

// runTaskStanddownClear is `task-standdown.py --clear`: release a stand-down.
//
// Three page fields go with the marker, and `running` goes with them because a
// page left at `running: false` retires a subject the operator just released —
// absent `running` plus no marker is the awake state.
//
// The verdict vocabulary is the Python's: `cleared`, or one of `no-task` /
// `ambiguous` / `cannot-tell`, each of which is a failure verdict except `no-task`
// (nothing to release). Every one of them exits non-zero, so a caller cannot read
// a refusal as a release.
func runTaskStanddownClear(
	ctx context.Context, subject string, out, errOut io.Writer,
) int {
	vaults, err := leafVaultRefs(ctx)
	if err != nil {
		fmt.Fprintln(out, "cannot-tell\t")
		fmt.Fprintf(errOut, "task-standdown: %v\n", err)
		return 1
	}
	path, candidates := pkg.Resolve(subject, vaults)
	if path == "" {
		if len(candidates) > 1 {
			fmt.Fprintln(out, "ambiguous\t")
			fmt.Fprintf(errOut, "task-standdown: %s matches %d pages\n", subject, len(candidates))
			return 1
		}
		fmt.Fprintln(out, "no-task\t")
		fmt.Fprintf(errOut, "task-standdown: no page resolves %q\n", subject)
		return 1
	}

	// `vault-cli` defaults to the cwd's vault, which is not the page's. The path is
	// `<vault>/<tasks_dir>/<title>.md`, the shape `fleetsessions` walks.
	vault := filepath.Base(filepath.Dir(filepath.Dir(path)))
	title := strings.TrimSuffix(filepath.Base(path), ".md")

	for _, key := range []string{"stopped", "stop_date", "running"} {
		output, err := leafFieldWriter(ctx, vault, title, key, "", true)
		if err != nil {
			fmt.Fprintf(out, "cannot-tell\t%s\n", path)
			fmt.Fprintf(errOut, "task-standdown: clear %s on %q: %v: %s\n",
				key, title, err, strings.TrimSpace(output))
			return 1
		}
	}

	// The marker last: a page already released with the marker still standing reads
	// as stood-down to the keep-alive, so the failure has to be reported, not hidden.
	if err := leafMarkerClearer(ctx, subject, "task"); err != nil {
		fmt.Fprintf(out, "cannot-tell\t%s\n", path)
		fmt.Fprintf(errOut, "task-standdown: %v\n", err)
		return 1
	}

	fmt.Fprintf(out, "cleared %s\n", title)
	return 0
}
