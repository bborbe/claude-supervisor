// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resolvefolders resolves the three vault folders a subject command
// reads, from `vault-cli config list` — ported from `scripts/resolve-folders.py`
// with identical arguments, stdout and exit codes.
//
// `/supervisor:topic-verify` needs `topics_dir`, `goals_dir` and `tasks_dir`
// before it reads a single page. Each is DECLARED per vault, never fixed — the
// operator's vault renumbered `23 Goals` → `24 Goals` and `24 Tasks` → `25 Tasks`
// on 2026-09-13 — so a literal is wrong in every vault that numbers differently,
// and silently wrong is worse than loudly absent.
//
// ⚠️ **The match is on an ANCESTOR, not on the exact cwd.** A session started in
// `…/private-personal/25 Tasks` is inside a vault and must resolve it; an
// exact-equality test would miss it and report the vault as unconfigured. The
// longest matching prefix wins, so a vault nested inside another resolves to
// itself.
//
// ⚠️ **A missing key is reported, never defaulted**, and ⚠️ **a resolved folder
// that does not exist is also refused** — a key left stale by a renumber emits a
// plausible absolute path, the caller's `find` matches nothing, and the report
// reads as "no match" on a page that exists.
//
// Prints one line, `TOPICS_DIR|GOALS_DIR|TASKS_DIR|VAULT_NAME`, and exits 0. On
// any failure prints `UNKNOWN <one-line reason>` and exits 1.
//
// ⚠️ **The fourth field is the registered vault NAME, and it is not derivable
// from the three paths.** `docs/subject-resolution.md` keys two of its four
// subject sources on that name, while the directory basename routinely differs
// from the registered name (`Personal` on disk, `private-personal` in config).
package resolvefolders

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The three keys, in the order the output line prints them.
var keys = []string{"topics_dir", "goals_dir", "tasks_dir"}

// ActionName is the `action=` value the producer writes. There is no tick
// procedure of this name — the listers call the resolver in-process — so the
// producer exists purely to make the port observable outside the daemon.
const ActionName = "resolve-folders"

// Exit codes, identical to the Python's.
const (
	// ExitOK — a vault resolved.
	ExitOK = 0
	// ExitUnknown — nothing resolved; the reason is on stdout after `UNKNOWN `.
	ExitUnknown = 1
)

// usage is printed for a malformed invocation, prefixed by `UNKNOWN `.
const usage = "usage: resolve-folders.py [--vault <vault root path> [--require <key>[,<key>...]]]"

// Deps is everything this package reads from outside itself. Zero values resolve
// to the Python's own defaults.
type Deps struct {
	// VaultCLI is the command name the vault-list call is issued under. It is
	// answered in process by vaultAPIListRunner; nothing is executed.
	VaultCLI string
	// Timeout bounds that read, as the Python's `timeout=10` does.
	Timeout time.Duration
	// Getwd reports the session's working directory; nil means os.Getwd.
	Getwd func() (string, error)
	// Run answers the one vault-list call. nil means vaultAPIListRunner, which
	// reads vault-api in process and starts no child.
	Run func(ctx context.Context, name string, args ...string) (stdout, stderr string, code int, err error)
}

// DefaultDeps resolves the Python's import-time defaults.
func DefaultDeps() Deps {
	return Deps{
		VaultCLI: "vault-cli",
		Timeout:  10 * time.Second,
		Getwd:    os.Getwd,
	}
}

// resolved fills the zero-valued seams.
func (d Deps) resolved() Deps {
	defaults := DefaultDeps()
	if d.VaultCLI == "" {
		d.VaultCLI = defaults.VaultCLI
	}
	if d.Timeout == 0 {
		d.Timeout = defaults.Timeout
	}
	if d.Getwd == nil {
		d.Getwd = defaults.Getwd
	}
	if d.Run == nil {
		d.Run = vaultAPIListRunner
	}
	return d
}

// RunCLI dispatches one invocation and returns its exit code. `probe` is not one
// of the Python's verbs: it is the producer SC2 requires — a Go command that
// emits the row's own `action=resolve-folders result=…` line.
func RunCLI(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	if len(argv) > 0 && argv[0] == "probe" {
		err := Probe(ctx, deps)
		fmt.Fprintln(out, ActionLine(err))
		if err != nil {
			return ExitUnknown
		}
		return ExitOK
	}
	return Run(ctx, deps, argv, out, errOut)
}

// ActionLine renders the row's own producer line.
func ActionLine(err error) string {
	if err == nil {
		return fmt.Sprintf("action=%s result=none", ActionName)
	}
	return fmt.Sprintf("action=%s result=error reason=%s", ActionName, err.Error())
}

// Probe reports whether `vault-cli config list` answers with a JSON list that
// names at least one vault with a path.
//
// ⚠️ **The "at least one vault with a path" clause is part of the predicate, not
// a stricter reading of it.** An empty list, or one whose every entry carries a
// blank path, is a config the resolver cannot answer from — every resolution
// returns `UNKNOWN vault-cli config list names no vault with a path` — so
// reporting `result=none` for it would advertise a working resolver that can only
// fail.
//
// ⚠️ **It is the predicate the row's verification breaks.** Every folder this
// package resolves comes from that one call, so a `vault-cli` that is missing,
// hangs, exits non-zero or prints non-JSON is exactly the state in which the
// resolver is dead while a quiet `result=none` would hide it.
func Probe(ctx context.Context, deps Deps) error {
	deps = deps.resolved()
	_, _, reason := configuredVaults(ctx, deps)
	if reason != "" {
		return errors.New(ctx, reason)
	}
	return nil
}

// Run parses argv and resolves, returning the exit code.
func Run(ctx context.Context, deps Deps, argv []string, out, errOut io.Writer) int {
	deps = deps.resolved()
	fail := func(reason string) int {
		fmt.Fprintf(out, "UNKNOWN %s\n", reason)
		return ExitUnknown
	}

	// `--vault <path>` resolves a NAMED vault instead of the cwd's. The fleet
	// round runs in whatever vault its session started in and acts on another, so
	// a cwd match answers for the wrong vault there.
	//
	// `--require <key,key>` narrows which keys must be configured. A caller that
	// reads only `tasks_dir` and `goals_dir` must not be refused because the vault
	// has no `topics_dir` — most vaults have none. An unrequired key that is absent
	// prints as an EMPTY field; a configured key that names a missing folder is
	// still refused, required or not.
	target := ""
	required := append([]string{}, keys...)
	if len(argv) > 0 {
		if len(argv) != 2 && len(argv) != 4 {
			return fail(usage)
		}
		if argv[0] != "--vault" || strings.TrimSpace(argv[1]) == "" {
			return fail(usage)
		}
		target = argv[1]
		if len(argv) == 4 {
			required = splitKeys(argv[3])
			if argv[2] != "--require" || len(required) == 0 || !allKnown(required) {
				return fail(usage)
			}
		}
	}

	vaults, _, reason := configuredVaults(ctx, deps)
	if reason != "" {
		return fail(reason)
	}

	vault, root, reason := owningVault(deps, vaults, target)
	if reason != "" {
		return fail(reason)
	}

	configured := func(key string) bool {
		// ⚠️ A non-string value is not a folder name. `topics_dir: ["a"]` coerces
		// to "['a']" and joins to a path that looks real, so the type is checked
		// rather than stringified.
		value, ok := vault[key].(string)
		return ok && strings.TrimSpace(value) != ""
	}

	bad := make([]string, 0, len(required))
	for _, key := range required {
		if !configured(key) {
			bad = append(bad, key)
		}
	}
	if len(bad) > 0 {
		return fail(fmt.Sprintf("vault %s does not configure %s",
			quoted(vaultName(vault)), strings.Join(bad, ", ")))
	}

	name := strings.TrimSpace(vaultName(vault))
	if name == "" {
		return fail(fmt.Sprintf("vault at %s carries no registered name", quoted(root)))
	}
	if strings.Contains(name, "|") {
		return fail(fmt.Sprintf("vault name %s contains '|', which is the field separator",
			quoted(name)))
	}

	// ⚠️ ABSOLUTE, joined against the owning vault's root — never the bare relative
	// name. The config stores `23 Topics`, which resolves only from the vault root;
	// a caller that ran `find "24 Goals"` from `…/private-personal/25 Tasks` would
	// match nothing and read as "this topic has no members".
	folders := make([]string, 0, len(keys))
	absent := make([]string, 0, len(keys))
	for _, key := range keys {
		if !configured(key) {
			folders = append(folders, "")
			continue
		}
		folder := filepath.Join(root, strings.TrimSpace(vault[key].(string)))
		folders = append(folders, folder)
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			absent = append(absent, folder)
		}
	}
	if len(absent) > 0 {
		listed := make([]string, 0, len(absent))
		for _, folder := range absent {
			listed = append(listed, quoted(folder))
		}
		verb := "they do"
		if len(absent) == 1 {
			verb = "it does"
		}
		return fail(fmt.Sprintf("vault %s configures %s but %s not exist — the key is stale",
			quoted(name), strings.Join(listed, ", "), verb))
	}

	fmt.Fprintln(out, strings.Join(append(folders, name), "|"))
	return ExitOK
}

// configuredVaults reads every configured vault, the raw entry count, and a
// one-line reason (empty on success).
func configuredVaults(ctx context.Context, deps Deps) ([]map[string]any, int, string) {
	callCtx, cancel := context.WithTimeout(ctx, deps.Timeout)
	defer cancel()
	stdout, stderr, code, err := deps.Run(callCtx, deps.VaultCLI, "--output", "json", "config", "list")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, 0, "vault-cli is not on PATH"
		}
		if callCtx.Err() != nil {
			return nil, 0, fmt.Sprintf("vault-cli config list timed out after %s", deps.Timeout)
		}
		return nil, 0, fmt.Sprintf("vault-cli could not be run: %v", err)
	}
	if code != 0 {
		detail := firstLine(stderr)
		if detail == "" {
			detail = firstLine(stdout)
		}
		suffix := ""
		if detail != "" {
			suffix = ": " + detail
		}
		return nil, 0, fmt.Sprintf("vault-cli config list exited %d%s", code, suffix)
	}

	var payload any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return nil, 0, "vault-cli config list did not print JSON"
	}
	items, ok := payload.([]any)
	if !ok {
		return nil, 0, fmt.Sprintf("vault-cli config list returned %s, not a list", jsonType(payload))
	}

	// ⚠️ A blank path is rejected, not accepted. `realpath(expanduser(""))` is the
	// cwd, so an entry carrying `path: ""` would match the cwd exactly and — being
	// the longest match — outrank every real vault, emitting `cwd/23 Topics` with
	// exit 0.
	vaults := make([]map[string]any, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		path, ok := object["path"].(string)
		if !ok || strings.TrimSpace(path) == "" {
			continue
		}
		vaults = append(vaults, object)
	}
	if len(vaults) == 0 {
		return nil, len(items), "vault-cli config list names no vault with a path"
	}
	return vaults, len(items), ""
}

// owningVault is the vault whose root is target (default: the cwd) or its
// nearest ancestor, or a reason.
func owningVault(deps Deps, vaults []map[string]any, target string) (map[string]any, string, string) {
	cwd, reason := resolvePath(deps, target)
	if reason != "" {
		return nil, "", reason
	}

	type match struct {
		root  string
		vault map[string]any
	}
	matches := make([]match, 0, len(vaults))
	for _, vault := range vaults {
		path, _ := vault["path"].(string)
		root, rootReason := resolvePath(deps, path)
		if rootReason != "" {
			continue
		}
		if cwd == root || strings.HasPrefix(cwd, root+string(os.PathSeparator)) {
			matches = append(matches, match{root: root, vault: vault})
		}
	}

	if len(matches) == 0 {
		return nil, "", fmt.Sprintf(
			"the session's cwd is inside no configured vault (%d configured) — "+
				"run this from a vault, not from a bare directory", len(vaults))
	}

	best := matches[0]
	for _, candidate := range matches[1:] {
		if len(candidate.root) > len(best.root) {
			best = candidate
		}
	}
	// ⚠️ A tie is reported, not broken silently. Two configs can resolve to one
	// path through a symlink alias, and the caller keys two subject sources on the
	// name — which one won would then depend on config order.
	if len(matches) > 1 {
		tied := 0
		for _, candidate := range matches {
			if len(candidate.root) == len(best.root) {
				tied++
			}
		}
		if tied > 1 {
			names := make([]string, 0, 2)
			for _, candidate := range matches {
				if len(candidate.root) != len(best.root) {
					continue
				}
				name := vaultName(candidate.vault)
				if name == "" {
					name = candidate.root
				}
				names = append(names, name)
			}
			return nil, "", fmt.Sprintf("two vaults resolve to %s: %s — ambiguous",
				best.root, strings.Join(sortedUnique(names), ", "))
		}
	}
	return best.vault, best.root, ""
}

// resolvePath is the Python's `realpath(expanduser(target))`, falling back to the
// absolute path when the target does not exist — `os.path.realpath` does not fail
// on a missing path, and a resolver that errored there would refuse a vault whose
// folder is merely absent.
func resolvePath(deps Deps, target string) (string, string) {
	raw := target
	if raw == "" {
		cwd, err := deps.Getwd()
		if err != nil {
			return "", fmt.Sprintf("the session's cwd could not be read: %v", err)
		}
		raw = cwd
	}
	expanded := expandHome(raw)
	if resolved, err := filepath.EvalSymlinks(expanded); err == nil {
		return resolved, ""
	}
	absolute, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Sprintf("the session's cwd could not be read: %v", err)
	}
	return absolute, ""
}

// expandHome is the Python's `os.path.expanduser`.
func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// vaultName reads an entry's registered name.
func vaultName(vault map[string]any) string {
	name, _ := vault["name"].(string)
	return name
}

// splitKeys parses `--require <key>[,<key>...]`.
func splitKeys(value string) []string {
	parsed := make([]string, 0, len(keys))
	for _, key := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			parsed = append(parsed, trimmed)
		}
	}
	return parsed
}

// allKnown reports whether every key is one of the three.
func allKnown(candidates []string) bool {
	for _, candidate := range candidates {
		known := false
		for _, key := range keys {
			if candidate == key {
				known = true
				break
			}
		}
		if !known {
			return false
		}
	}
	return true
}

// quoted renders a string the way the Python's `{x!r}` does for the common case.
func quoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "\\'") + "'"
}

// firstLine is the first non-empty line of a stream.
func firstLine(stream string) string {
	for _, line := range strings.Split(stream, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// sortedUnique sorts and de-duplicates.
func sortedUnique(values []string) []string {
	seen := make(map[string]bool, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	for i := 1; i < len(unique); i++ {
		for j := i; j > 0 && unique[j] < unique[j-1]; j-- {
			unique[j], unique[j-1] = unique[j-1], unique[j]
		}
	}
	return unique
}

// jsonType names a decoded JSON value's type the way the Python's error text does.
func jsonType(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		return "float"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// vaultAPIListRunner answers the one child call this package makes —
// `vault-cli --output json config list` — from vault-api, in process.
//
// The package's contract and its Python-parity fixtures are built on that call's
// JSON, but the data source is vault-api: the daemon starts no vault-cli process
// (operator ruling, 2026-12-13). Any other command is refused rather than
// executed, so no child is ever started from here.
func vaultAPIListRunner(
	ctx context.Context, name string, args ...string,
) (string, string, int, error) {
	if name != "vault-cli" || !isConfigListArgs(args) {
		return "", "", -1, errors.Wrapf(ctx, errNoChildProcess,
			"resolvefolders runs no child process (%s %s)", name, strings.Join(args, " "))
	}
	vaults, err := pkg.NewVaultAPILister(
		pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL),
	).List(ctx)
	if err != nil {
		return "", "", -1, err
	}
	entries := make([]map[string]any, 0, len(vaults))
	for _, vault := range vaults {
		entries = append(entries, map[string]any{
			"name":                vault.Name,
			"path":                vault.Path,
			"tasks_dir":           vault.TasksDir,
			"goals_dir":           vault.GoalsDir,
			"claude_script":       vault.ClaudeScript,
			"worker_launcher":     vault.WorkerLauncher,
			"manager_launcher":    vault.ManagerLauncher,
			"session_project_dir": vault.SessionProjectDir,
		})
	}
	payload, err := json.Marshal(entries)
	if err != nil {
		return "", "", -1, errors.Wrap(ctx, err, "encode vault list")
	}
	return string(payload), "", 0, nil
}

// isConfigListArgs matches the one invocation this package makes.
func isConfigListArgs(args []string) bool {
	return len(args) == 4 && args[0] == "--output" && args[1] == "json" &&
		args[2] == "config" && args[3] == "list"
}

// errNoChildProcess is returned for any command this package will not answer.
var errNoChildProcess = errors.New(context.Background(), "no child process")

// NewRunner builds the in-process `KeepaliveScriptRunner` the listers use, so the
// daemon resolves folders without starting a Python interpreter per vault.
func NewRunner(deps Deps) func(ctx context.Context, args ...string) (string, int, error) {
	return func(ctx context.Context, args ...string) (string, int, error) {
		var out strings.Builder
		var errOut strings.Builder
		code := Run(ctx, deps, args, &out, &errOut)
		return out.String(), code, nil
	}
}
