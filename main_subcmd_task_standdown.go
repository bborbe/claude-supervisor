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
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// `claude-wrapper task-standdown` — the task tier's stand-down behind a verb, so
// `commands/stop.md` and the Python callers reach it without a `python3`
// invocation. It clears the page's `running` field; it writes no `.stopped`
// marker and no `stopped`/`stop_date` page field.
//
// `--dry-run` exists because the SC that covers this verb needs a probe a stub
// cannot satisfy: the dry run must PRINT the path the real write would touch,
// and a non-dry run must actually create it. The path comes from
// `ResetEpochPath`, the same derivation the write uses, so the two cannot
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
	dryRun := fs.Bool("dry-run", false, "print the reset-epoch path; write nothing")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")
	session := fs.String("session", "",
		"stand the page this session stamped down (clears `running` on it)")
	vaultFlag := fs.String("vault", "",
		"vault name; must agree with the resolved page's own vault")
	clear := fs.Bool("clear", false,
		"release a stand-down: remove `stopped`/`stop_date`/`running` and the marker")

	// `--subject`, `--branch` and `--session` TAKE VALUES: without naming them here the
	// hoist would move a following flag in front of the value and `--subject` would
	// swallow it (`--subject --json` → subject="--json").
	if err := fs.Parse(flagsFirst(argv, "--subject", "--branch", "--session")); err != nil {
		return 2
	}
	if *session != "" {
		return runTaskStanddownSession(context.Background(), *session, *vaultFlag, out, errOut)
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
		Path:   managerliveness.ResetEpochPath(config.StateDir, *subject, *branch),
		DryRun: *dryRun,
	}

	if !*dryRun {
		slug, err := leafMarkerWriter(context.Background(), *subject, *branch)
		if err != nil {
			fmt.Fprintf(errOut, "task-standdown: %v\n", err)
			return 1
		}
		result.Slug = slug
	}

	// The page clear is the stop's page write: it clears `running` (no
	// `stopped`/`stop_date` field, no `.stopped` marker) and is done for the task
	// branch only. The flagged tick and the by-name open read `running`.
	if !*dryRun && *branch == "task" {
		// The page verdict is a plain-text line; a `--json` caller must still receive
		// exactly one JSON object on stdout, so the line goes nowhere in that mode.
		pageOut := out
		if *asJSON {
			pageOut = io.Discard
		}
		if code := stampPageByName(context.Background(), *subject, *vaultFlag, pageOut, errOut); code != 0 {
			return code
		}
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

// stampPageByName writes `running: false` on the page a name resolves to — and no
// `stopped`/`stop_date` field — returning the Python's verdict vocabulary: 0 stamped,
// 1 for `cannot-tell` / `ambiguous` / `no-task`.
//
// ⚠️ `cannot-tell` is a FAILURE verdict, not a success: it covers an unreadable vault
// config, a `--vault` that disagrees with the page's own vault, and a failed write, so
// reporting it as a stamped page would claim a field that is not there.
func stampPageByName(
	ctx context.Context, subject, explicitVault string, out, errOut io.Writer,
) int {
	vaults, err := leafVaultRefs(ctx)
	if err != nil {
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut, "task-standdown: %v\n", err)
		return 1
	}
	path, candidates := pkg.Resolve(subject, vaults)
	if path == "" {
		if len(candidates) > 1 {
			fmt.Fprintln(out, "ambiguous")
			fmt.Fprintf(errOut, "task-standdown: %s matches %d pages\n", subject, len(candidates))
			return 1
		}
		fmt.Fprintln(out, "no-task")
		fmt.Fprintf(errOut, "task-standdown: no page resolves %q\n", subject)
		return 1
	}

	vault := filepath.Base(filepath.Dir(filepath.Dir(path)))
	if vault == "/" || vault == "." || vault == string(filepath.Separator) {
		vault = ""
	}
	// `vault-cli task set` resolves the STEM against whichever vault it is given, so an
	// explicit `--vault` must AGREE with the page's own vault rather than override it: a
	// page resolved in vault A plus `--vault B` writes B's same-titled task — a
	// wrong-target write reached through the very flag meant to prevent one. And a page
	// this process cannot attribute is `cannot-tell`, never "the default is probably
	// right", because a bare stem would land in vault-cli's configured default vault.
	switch {
	case explicitVault != "" && vault != "" && explicitVault != vault:
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut,
			"task-standdown: %s belongs to vault %q but --vault names %q; refusing to write a stem into the wrong vault\n",
			path, vault, explicitVault)
		return 1
	case explicitVault != "":
		vault = explicitVault
	case vault == "":
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut,
			"task-standdown: cannot attribute %s to a configured vault; pass --vault (a bare stem would be written against vault-cli's default vault instead)\n",
			path)
		return 1
	}
	title := strings.TrimSuffix(filepath.Base(path), ".md")

	// The stop clears `running` — the key every current reader prefers. No
	// `stopped`/`stop_date` field is written.
	if output, err := leafFieldWriter(ctx, vault, title, "running", "false", false); err != nil {
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut, "task-standdown: running on %q: %v: %s\n",
			title, err, strings.TrimSpace(output))
		return 1
	}
	warnFlagKeepsRunning(ctx, "task-standdown", "task", title, vault, leafFieldReader, errOut)
	fmt.Fprintf(out, "stopped\t%s\n", path)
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

// leafFieldReader reads one frontmatter field of a task page. A package variable for
// the reason leafFieldWriter is one: a spec must not read the live vault.
var leafFieldReader = func(ctx context.Context, title, key, vault string) (string, error) {
	output, err := exec.CommandContext(
		ctx, "vault-cli", "--vault", vault, "task", "get", title, key,
	).Output()
	return strings.TrimSpace(string(output)), err
}

// warnFlagKeepsRunning says on errOut when the page just stood down carries the
// operator's flag: such a row counts as running although its page now says
// `running: false`. The stand-down never touches the flag, so without this line the
// caller would read `stopped` on a row that keeps its session. A row on hold or
// deferred past now stays down, so it gets no such line. The verdict on stdout
// is unchanged. An unreadable flag is reported, never guessed.
func warnFlagKeepsRunning(
	ctx context.Context,
	verb, kind, name, vault string,
	read func(ctx context.Context, name, key, vault string) (string, error),
	errOut io.Writer,
) {
	flagValue, err := read(ctx, name, "flag", vault)
	if err == nil && flagValue != "" {
		var setBy string
		setBy, err = read(ctx, name, "flag_set_by", vault)
		var status string
		if err == nil {
			status, err = read(ctx, name, "status", vault)
		}
		var deferDate string
		if err == nil {
			deferDate, err = read(ctx, name, "defer_date", vault)
		}
		if err == nil && pkg.FlagLiftsStandDown(
			status, sweepgate.OperatorFlaggedValue(flagValue, setBy), setBy, deferDate, time.Now()) {
			fmt.Fprintf(errOut,
				"%s: the operator's flag keeps %s %q running: `running: false` is written, but the session is not closed and a closed one is reopened until the operator removes the flag\n",
				verb, kind, name)
			return
		}
	}
	if err != nil {
		fmt.Fprintf(errOut,
			"%s: could not read the flag of %s %q (%v); an operator flag would keep it running\n",
			verb, kind, name, err)
	}
}

// runTaskStanddownSession is `task-standdown.py --session`: resolve the page this
// session stamped, then clear `running` on it.
//
// The verdict vocabulary is the Python's — `stopped`, or `no-task` when no page claims
// the session. `no-task` is NOT a failure: it means the caller is not a worker, which is
// the discriminator `/supervisor:stop` branches on.
// leafMarkerWriter runs the stop path (`manager-liveness --stop`), which records the
// `.reset` epoch the next arm consumes and returns the slug. It writes no `.stopped`
// marker. A package variable for the same reason as the clearer: the real writer touches
// the live sweep-gate state dir, which a spec must not do.
var leafMarkerWriter = func(ctx context.Context, subject, branch string) (string, error) {
	return pkg.NewStanddownMarkerWriter().WriteStanddown(ctx, subject, branch)
}

// leafMarkerClearer removes the `task--<slug>.stopped` state marker. A package variable
// for the same reason as the field writer: the real clearer shells out to the script
// that owns the marker's path, so a spec calling it would touch the live sweep gate.
var leafMarkerClearer = func(ctx context.Context, subject, branch string) error {
	return pkg.NewStanddownMarkerWriter().ClearStanddown(ctx, subject, branch)
}

// leafHandedOff reports whether the task this session stamped has since moved to another
// session. A seam because the real check goes through the vault-api reader, and a spec
// must not need a running service to assert a verdict.
var leafHandedOff = func(ctx context.Context, session string) (bool, error) {
	refs, err := leafVaultRefs(ctx)
	if err != nil {
		return false, err
	}
	vaults := make([]pkg.Vault, 0, len(refs))
	for _, ref := range refs {
		vaults = append(vaults, pkg.Vault{Path: ref.Path, TasksDir: ref.TasksDir})
	}
	return pkg.TaskHandedOffBySessionID(ctx, pkg.VaultAPIClientFromEnv(""), vaults, session)
}

// leafTaskIndex resolves the page a session stamped. A package variable for the same
// reason as `leafFieldWriter`: `fleetsessions.BuildTaskIndex` walks the configured
// vaults, so a spec that called it would read the real fleet rather than the case.
var leafTaskIndex = func(ctx context.Context) map[string]fleetsessions.TaskMeta {
	return fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}).Meta
}

func runTaskStanddownSession(
	ctx context.Context, session, explicitVault string, out, errOut io.Writer,
) int {
	meta, found := leafTaskIndex(ctx)[session]
	if !found {
		// ⚠️ `no-task` would otherwise cover BOTH "no task claims this session" and "the
		// task moved to another session", and those are different answers: the Python
		// reported `handed-off` and exited 1, because the task belongs to a successor and
		// stopping it would stop someone else's work.
		if handedOff, err := leafHandedOff(ctx, session); err == nil && handedOff {
			fmt.Fprintf(out, "handed-off\t\n")
			fmt.Fprintln(errOut,
				"this session handed the task off; its current owner holds it as claude_session_id — refusing to stop a task this session no longer owns")
			return 1
		}
		fmt.Fprintln(out, "no-task")
		return 0
	}

	// `vault-cli` defaults to the cwd's vault, which is not the page's. The index
	// carries the path, and a vault root is the tasks/goals folder's parent — the
	// same `<vault>/<tasks_dir>/<title>.md` shape `fleetsessions` walked.
	vault := filepath.Base(filepath.Dir(filepath.Dir(meta.Path)))
	if vault == "/" || vault == "." || vault == string(filepath.Separator) {
		vault = ""
	}
	// The same agreement rule as the by-name path: `--vault` may name the vault an
	// unattributable path could not, but it may not contradict one the path resolves.
	switch {
	case explicitVault != "" && vault != "" && explicitVault != vault:
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut,
			"task-standdown: %s belongs to vault %q but --vault names %q; refusing to write a stem into the wrong vault\n",
			meta.Path, vault, explicitVault)
		return 1
	case explicitVault != "":
		vault = explicitVault
	case vault == "":
		fmt.Fprintln(out, "cannot-tell")
		fmt.Fprintf(errOut,
			"task-standdown: cannot attribute %s to a configured vault; pass --vault (a bare stem would be written against vault-cli's default vault instead)\n",
			meta.Path)
		return 1
	}
	// The stop clears `running` — the key every current reader prefers. No
	// `stopped`/`stop_date` field is written.
	if output, err := leafFieldWriter(ctx, vault, meta.Title, "running", "false", false); err != nil {
		fmt.Fprintf(out, "cannot-tell\t%s\n", meta.Path)
		fmt.Fprintf(errOut, "task-standdown: running on %q: %v: %s\n",
			meta.Title, err, strings.TrimSpace(output))
		return 1
	}
	warnFlagKeepsRunning(ctx, "task-standdown", "task", meta.Title, vault, leafFieldReader, errOut)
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
