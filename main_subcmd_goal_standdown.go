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

	"github.com/bborbe/errors"
)

// `claude-wrapper goal-standdown` — the goal tier's deliberate-stop page clear, the Go home
// of `scripts/goal-standdown.py`. It clears `running: false` on the goal page the name
// resolves to, clears the legacy `stopped`/`stop_date`/`running` fields and the stand-down
// marker on `--clear`, and reports what it would do on `--check`.
//
// Output — one line on stdout, `<verdict>` TAB `<name-or-empty>`:
//
//	stopped       `running: false` written
//	cleared       both keys removed, and the `<goal--slug>.stopped` marker with them
//	would-stamp   `--check`: the goal is unstamped, a stamp would write `running: false`
//	would-clear   `--check`: the goal is stamped, a clear would remove both keys and the marker
//	no-goal       no goal named <subject> resolves in the vault
//	ambiguous     the name matched more than one goal
//	cannot-tell   the vault read or the write failed
//
// Exit codes: 0 for `stopped`/`cleared`/`would-stamp`/`would-clear`, 1 for every refusal,
// 2 for usage.
func init() {
	registerSubcommand("goal-standdown", func(argv []string) int {
		return runGoalStanddown(argv, os.Stdout, os.Stderr)
	})
}

// goalStanddownExec runs one command and returns stdout, stderr, the exit code, and whether
// it ran at all (false on a start error or timeout — the Python's `run()` returning None).
// A package variable so a spec can assert verdicts without touching the live vault.
var goalStanddownExec = func(
	ctx context.Context, timeout time.Duration, name string, args ...string,
) (string, string, int, bool) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, name, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0, true
	}
	if ctxErr := cmdCtx.Err(); ctxErr == context.DeadlineExceeded {
		return "", "", 0, false
	}
	var exitErr *exec.ExitError
	if ok := asExitError(err, &exitErr); ok {
		return stdout.String(), stderr.String(), exitErr.ExitCode(), true
	}
	return "", "", 0, false
}

// asExitError narrows a wait error to its exit code without importing errors here.
func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return false
	}
	*target = exitErr
	return true
}

// goalStanddownConfig is the parsed CLI.
type goalStanddownConfig struct {
	subject string
	vault   string
	clear   bool
	check   bool
}

// runGoalStanddown is `goal-standdown --subject <goal> [--vault <name-or-path>] [--clear] [--check]`.
func runGoalStanddown(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("goal-standdown", flag.ContinueOnError)
	fs.SetOutput(errOut)
	subject := fs.String("subject", "", "goal name")
	vaultFlag := fs.String("vault", "", "vault name or absolute path (default: vault-cli's)")
	clearFlag := fs.Bool("clear", false, "clear the marker")
	checkFlag := fs.Bool("check", false, "report what would be stamped or cleared; write nothing")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	cfg := goalStanddownConfig{
		subject: strings.TrimSpace(*subject),
		vault:   *vaultFlag,
		clear:   *clearFlag,
		check:   *checkFlag,
	}
	if cfg.subject == "" {
		fmt.Fprintln(errOut, "goal-standdown: error: --subject is required")
		return 2
	}
	if cfg.check && cfg.clear {
		fmt.Fprintln(errOut, "goal-standdown: error: --check and --clear are mutually exclusive")
		return 2
	}
	vault, vaultErr := goalStanddownResolveVault(context.Background(), cfg.vault)
	if vaultErr != "" {
		fmt.Fprintf(errOut, "goal-standdown: error: --vault: %s\n", vaultErr)
		return 2
	}
	cfg.vault = vault

	switch {
	case cfg.check:
		return goalStanddownCheck(context.Background(), cfg, out, errOut)
	case cfg.clear:
		return goalStanddownClear(context.Background(), cfg, out, errOut)
	default:
		return goalStanddownStamp(context.Background(), cfg, out, errOut)
	}
}

// goalStanddownRun runs one command, reporting whether it ran.
func goalStanddownRun(
	ctx context.Context, timeout time.Duration, name string, args ...string,
) (string, string, int, bool) {
	return goalStanddownExec(ctx, timeout, name, args...)
}

// goalStanddownGoals returns the vault's goal names, or (nil, false) when the list is
// unreadable — the Python's `None` third state.
func goalStanddownGoals(ctx context.Context, vault string) ([]string, bool) {
	args := []string{"goal", "list", "--output", "json"}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, _, code, ok := goalStanddownRun(ctx, 30*time.Second, "vault-cli", args...)
	if !ok || code != 0 {
		return nil, false
	}
	var payload any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return nil, false
	}
	if payload == nil {
		return []string{}, true
	}
	list, isList := payload.([]any)
	if !isList {
		return nil, false
	}
	names := make([]string, 0, len(list))
	for _, entry := range list {
		record, isRecord := entry.(map[string]any)
		if !isRecord {
			continue
		}
		name, _ := record["name"].(string)
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	return names, true
}

// goalStanddownResolveMatch mirrors the Python `resolve(subject, names)` — exact match
// first, then a case-insensitive pass; more than one match at either tier is ambiguous.
func goalStanddownResolveMatch(subject string, names []string) (string, bool, string) {
	exact := []string{}
	folded := []string{}
	for _, name := range names {
		if name == subject {
			exact = append(exact, name)
		}
		if strings.EqualFold(name, subject) {
			folded = append(folded, name)
		}
	}
	for _, matches := range [][]string{exact, folded} {
		if len(matches) == 1 {
			return matches[0], false, ""
		}
		if len(matches) > 1 {
			return "", true, "ambiguous name"
		}
	}
	return "", false, fmt.Sprintf("no goal named %q", subject)
}

// goalStanddownConfigVaults returns `[(name, path), ...]` from `vault-cli config list`, or
// (nil, false) when unreadable.
func goalStanddownConfigVaults(ctx context.Context) ([][2]string, bool) {
	stdout, _, code, ok := goalStanddownRun(
		ctx, 30*time.Second, "vault-cli", "config", "list", "--output", "json")
	if !ok || code != 0 {
		return nil, false
	}
	var payload any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return nil, false
	}
	list, isList := payload.([]any)
	if !isList {
		return nil, false
	}
	vaults := make([][2]string, 0, len(list))
	for _, entry := range list {
		record, isRecord := entry.(map[string]any)
		if !isRecord {
			continue
		}
		name, _ := record["name"].(string)
		path, _ := record["path"].(string)
		name, path = strings.TrimSpace(name), strings.TrimSpace(path)
		if name != "" && path != "" {
			vaults = append(vaults, [2]string{name, path})
		}
	}
	return vaults, true
}

// goalStanddownResolveVault passes a registered name through and maps an absolute path to
// its registered name; refused only when no registered vault owns it.
func goalStanddownResolveVault(ctx context.Context, arg string) (string, string) {
	if arg == "" {
		return "", ""
	}
	if !filepath.IsAbs(arg) {
		return arg, ""
	}
	vaults, ok := goalStanddownConfigVaults(ctx)
	if !ok {
		return "", "cannot read `vault-cli config list`"
	}
	target := realPathForCompare(arg)
	for _, entry := range vaults {
		if realPathForCompare(entry[1]) == target {
			return entry[0], ""
		}
	}
	return "", fmt.Sprintf("no registered vault matches %q", arg)
}

// realPathForCompare resolves symlinks where it can, falling back to the cleaned path.
func realPathForCompare(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// goalStanddownShow returns the goal's name and fields from `vault-cli goal show`.
// ok is false only when the read could not be performed.
func goalStanddownShow(ctx context.Context, subject, vault string) (string, map[string]string, bool) {
	args := []string{"goal", "show", subject}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, _, code, ok := goalStanddownRun(ctx, 30*time.Second, "vault-cli", args...)
	if !ok {
		return "", nil, false
	}
	if code != 0 {
		return "", map[string]string{}, true
	}
	name := ""
	fields := map[string]string{}
	for index, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if index == 0 && key == "goal" {
			name = value
			continue
		}
		fields[key] = value
	}
	return name, fields, true
}

// goalStanddownGetField reads one field of the goal page through `vault-cli goal get`.
func goalStanddownGetField(ctx context.Context, name, key, vault string) (string, error) {
	args := []string{"goal", "get", name, key}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	stdout, stderr, code, ok := goalStanddownRun(ctx, 30*time.Second, "vault-cli", args...)
	if !ok {
		return "", errors.Errorf(ctx, "vault-cli did not run")
	}
	if code != 0 {
		return "", errors.Errorf(ctx, "exit %d: %s", code, lastNonEmptyLine(stderr))
	}
	return strings.TrimSpace(stdout), nil
}

// goalStanddownSetField runs one `vault-cli goal set`; "" on success, a reason on failure.
func goalStanddownSetField(ctx context.Context, name, key, value, vault string) string {
	args := []string{"goal", "set", name, key, value}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	return goalStanddownVaultResult(ctx, args)
}

// goalStanddownClearField runs one `vault-cli goal clear`; "" on success, a reason on failure.
func goalStanddownClearField(ctx context.Context, name, key, vault string) string {
	args := []string{"goal", "clear", name, key}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	return goalStanddownVaultResult(ctx, args)
}

// goalStanddownVaultResult runs one vault-cli write and collapses the failure to a reason.
func goalStanddownVaultResult(ctx context.Context, args []string) string {
	stdout, stderr, code, ok := goalStanddownRun(ctx, 60*time.Second, "vault-cli", args...)
	if !ok {
		return "timed out"
	}
	if code != 0 {
		detail := lastNonEmptyLine(stderr)
		if detail == "" {
			detail = lastNonEmptyLine(stdout)
		}
		if detail == "" {
			return fmt.Sprintf("exit %d", code)
		}
		return detail
	}
	return ""
}

// lastNonEmptyLine returns the last non-blank line of text.
func lastNonEmptyLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}

// goalStanddownClearMarker removes the stand-down marker through the Go subcommand that
// owns its path.
func goalStanddownClearMarker(ctx context.Context, name, branch string) string {
	binary := os.Getenv("CLAUDE_WRAPPER_BIN")
	if binary == "" {
		binary = expandHome("/opt/homebrew/bin/claude-wrapper")
	}
	stdout, stderr, code, ok := goalStanddownRun(ctx, 30*time.Second, binary,
		"manager-liveness", "--clear-standdown", "--subject", name, "--branch", branch)
	if !ok {
		return "could not run manager-liveness (missing, unexecutable or timed out)"
	}
	if code != 0 {
		detail := lastNonEmptyLine(stderr)
		if detail == "" {
			detail = lastNonEmptyLine(stdout)
		}
		if detail == "" {
			return fmt.Sprintf("exit %d", code)
		}
		return detail
	}
	return ""
}

// goalStanddownFieldPresent reports whether key still resolves on the goal.
func goalStanddownFieldPresent(ctx context.Context, name, key, vault string) bool {
	args := []string{"goal", "get", name, key}
	if vault != "" {
		args = append(args, "--vault", vault)
	}
	_, _, code, ok := goalStanddownRun(ctx, 30*time.Second, "vault-cli", args...)
	return ok && code == 0
}

// goalStanddownLookup resolves the subject to a goal name, printing the refusal verdict
// when it cannot. It returns "" after printing a verdict.
func goalStanddownLookup(
	ctx context.Context, cfg goalStanddownConfig, out, errOut io.Writer,
) string {
	names, ok := goalStanddownGoals(ctx, cfg.vault)
	if !ok {
		fmt.Fprintln(out, "cannot-tell\t")
		fmt.Fprintln(errOut, "vault-cli goal list is unreadable — 'no such goal' would be indistinguishable from a failed read")
		return ""
	}
	name, ambiguous, reason := goalStanddownResolveMatch(cfg.subject, names)
	if ambiguous {
		fmt.Fprintln(out, "ambiguous\t")
		return ""
	}
	if name == "" {
		shown, _, shownOK := goalStanddownShow(ctx, cfg.subject, cfg.vault)
		if !shownOK {
			fmt.Fprintln(out, "cannot-tell\t")
			fmt.Fprintln(errOut, "vault-cli goal show is unreadable — 'no such goal' would be indistinguishable from a failed read")
			return ""
		}
		name = shown
	}
	if name == "" {
		fmt.Fprintln(out, "no-goal\t")
		fmt.Fprintln(errOut, reason)
		return ""
	}
	return name
}

// goalStanddownStamp writes `running: false` on the goal page.
func goalStanddownStamp(
	ctx context.Context, cfg goalStanddownConfig, out, errOut io.Writer,
) int {
	name := goalStanddownLookup(ctx, cfg, out, errOut)
	if name == "" {
		return 1
	}
	if reason := goalStanddownSetField(ctx, name, "running", "false", cfg.vault); reason != "" {
		fmt.Fprintf(out, "cannot-tell\t%s\n", name)
		fmt.Fprintf(errOut, "could not write running: %s\n", reason)
		return 1
	}
	warnFlagKeepsRunning(ctx, "goal-standdown", "goal", name, cfg.vault, goalStanddownGetField, errOut)
	fmt.Fprintf(out, "stopped\t%s\n", name)
	return 0
}

// goalStanddownClear removes `stopped`, `stop_date` and `running` and the stand-down marker.
func goalStanddownClear(
	ctx context.Context, cfg goalStanddownConfig, out, errOut io.Writer,
) int {
	name := goalStanddownLookup(ctx, cfg, out, errOut)
	if name == "" {
		return 1
	}
	for _, key := range []string{"stopped", "stop_date", "running"} {
		reason := goalStanddownClearField(ctx, name, key, cfg.vault)
		if reason != "" && goalStanddownFieldPresent(ctx, name, key, cfg.vault) {
			fmt.Fprintf(out, "cannot-tell\t%s\n", name)
			fmt.Fprintf(errOut, "could not clear %s: %s\n", key, reason)
			return 1
		}
	}
	if reason := goalStanddownClearMarker(ctx, name, "goal"); reason != "" {
		fmt.Fprintf(out, "cannot-tell\t%s\n", name)
		fmt.Fprintf(errOut, "could not clear the stand-down marker: %s\n", reason)
		return 1
	}
	fmt.Fprintf(out, "cleared\t%s\n", name)
	return 0
}

// goalStanddownCheck reports what stamp/clear would do, writing nothing.
func goalStanddownCheck(
	ctx context.Context, cfg goalStanddownConfig, out, errOut io.Writer,
) int {
	name := goalStanddownLookup(ctx, cfg, out, errOut)
	if name == "" {
		return 1
	}
	_, fields, ok := goalStanddownShow(ctx, name, cfg.vault)
	if !ok {
		fmt.Fprintf(out, "cannot-tell\t%s\n", name)
		fmt.Fprintln(errOut, "vault-cli goal show is unreadable — a verdict would be a guess")
		return 1
	}
	verdict := "would-stamp"
	if goalStanddownPageStopped(fields) {
		verdict = "would-clear"
	}
	fmt.Fprintf(out, "%s\t%s\n", verdict, name)
	return 0
}

// goalStanddownPageStopped reports whether the page reads stopped — `running: false` is the
// stop signal; the legacy pair still counts; `running: true` wins over a stale `stopped: true`.
func goalStanddownPageStopped(fields map[string]string) bool {
	truthy := map[string]bool{"true": true, "yes": true, "1": true}
	falsy := map[string]bool{"false": true, "no": true, "0": true}
	running := strings.ToLower(strings.TrimSpace(fields["running"]))
	if truthy[running] {
		return false
	}
	return truthy[strings.ToLower(strings.TrimSpace(fields["stopped"]))] ||
		falsy[running] ||
		strings.TrimSpace(fields["stop_date"]) != ""
}
