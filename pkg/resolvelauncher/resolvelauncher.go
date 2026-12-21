// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resolvelauncher prints the launcher, source, role and chip a RESUME
// must use. It is the Go home of `scripts/resolve-launcher.py`, carrying the
// delegated `restart-worker.py` resume_role/resolve_launcher rule and
// `manager-launcher.py`'s resolve so the CLI stays Python-free.
//
// Usage: resolve-launcher <session-id> --cwd <cwd>
// Prints `<launcher path>\t<source>\t<role>\t<chip>`; exits 1 with the reason on
// stderr when the launcher cannot be resolved.
package resolvelauncher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

const usageLine = "Usage: resolve-launcher.py <session-id> --cwd <cwd>"

var (
	topicSubdirs = []string{"23 Topics"}
	goalSubdirs  = []string{"24 Goals", "23 Goals"}
	taskSubdirs  = []string{"25 Tasks", "24 Tasks", "tasks"}
	safeLauncher = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	validChips   = map[string]bool{
		"red": true, "blue": true, "green": true, "yellow": true,
		"purple": true, "orange": true, "pink": true, "cyan": true, "default": true,
	}
	roleChip       = map[string]string{"agent": "pink", "manager": "orange", "human": "cyan"}
	roleMapKey     = map[string]string{"manager": "Managers", "human": "Direct"}
	defaultRoleMap = "~/.cache/wezterm-role-map.json"
)

// Deps are the entry point's seams.
type Deps struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Context context.Context
	Getenv  func(string) string
	// VaultConfigs returns the configured vaults, or ok=false when unreadable.
	VaultConfigs func(ctx context.Context) ([]pkg.Vault, bool)
	// VaultAPI answers which page claims a session and each page's role,
	// launcher and manager_launcher from the vault-api row projection. nil means
	// the default client; a failed read refuses the resolution rather than
	// answering as though no page claimed the session.
	VaultAPI pkg.VaultAPIClient
}

// DefaultDeps wires the entry point to the real machine.
func DefaultDeps() Deps {
	return Deps{
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		Getenv:       os.Getenv,
		VaultConfigs: pkg.ReadVaultConfigs,
		VaultAPI:     pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL),
	}
}

// Main is the Python's `main(argv)`.
func Main(argv []string, deps Deps) int {
	stdout := deps.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := deps.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	ctx := deps.Context
	if ctx == nil {
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	sessionID, cwd, code, ok := parseArgs(argv, stderr)
	if !ok {
		return code
	}
	if sessionID == "" || cwd == "" {
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	launcher, source, role, chip, errText := resolve(ctx, sessionID, cwd, deps)
	if launcher == "" {
		fmt.Fprintln(stderr, errText)
		return 1
	}
	for _, field := range []string{launcher, source, role, chip} {
		if strings.ContainsAny(field, "\t\n") {
			fmt.Fprintln(stderr, "a resolved field carries a tab or newline; refusing to emit")
			return 1
		}
	}
	fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", launcher, source, role, chip)
	return 0
}

// parseArgs parses the positional session id and --cwd flag.
func parseArgs(argv []string, stderr io.Writer) (string, string, int, bool) {
	sessionID := ""
	cwd := ""
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "--cwd":
			if index+1 >= len(argv) {
				fmt.Fprintln(stderr, usageLine)
				return "", "", 2, false
			}
			cwd = argv[index+1]
			index++
		case strings.HasPrefix(arg, "--cwd="):
			cwd = strings.TrimPrefix(arg, "--cwd=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintln(stderr, usageLine)
			return "", "", 2, false
		default:
			if sessionID != "" {
				fmt.Fprintln(stderr, usageLine)
				return "", "", 2, false
			}
			sessionID = arg
		}
	}
	return sessionID, cwd, 0, true
}

// Resolve answers the launcher a restart of sessionID must run and the rule that
// chose it. manager is the session's recorded role.
//
// It differs from the CLI in one input: only a goal or topic page whose
// `claude_session_id` IS this session decides. A `metrics_sessions` entry is
// history — it would turn a worker into a manager, or refuse a manager that has
// driven two pages. A manager no page claims (the fleet manager) takes the vault's
// manager launcher, never the worker one.
func Resolve(ctx context.Context, sessionID, cwd string, manager bool, deps Deps) (string, string, error) {
	pages := newPageRows(ctx, deps)
	subject, reason := currentSubject(ctx, sessionID, cwd, deps, pages)
	if reason != "" {
		return "", "", errors.Errorf(ctx, "%s", reason)
	}
	if subject == nil && manager {
		subject = &subjectRef{kind: "goal"}
	}
	launcher, source := resolveLauncher(ctx, sessionID, cwd, subject, deps, pages)
	if launcher == "" {
		return "", "", errors.Errorf(ctx, "%s", source)
	}
	if !safeLauncher.MatchString(launcher) || hasDotDot(launcher) {
		return "", "", errors.Errorf(ctx, "launcher %s is not a plain script name or path", pythonRepr(launcher))
	}
	return launcher, source, nil
}

// currentSubject returns the goal or topic page whose claude_session_id is sid,
// nil when none is, or the reason the pages could not decide.
func currentSubject(ctx context.Context, sid, cwd string, deps Deps, pages *pageRows) (*subjectRef, string) {
	configs, ok := deps.VaultConfigs(ctx)
	if !ok {
		return nil, "vault-cli config could not be read"
	}
	root, vault, found := vaultForCwd(cwd, configs)
	if !found {
		return nil, fmt.Sprintf("cwd %s is under no configured vault", cwd)
	}
	return subjectWhere(sid, vaultNameOf(vault, root), pages, func(row pkg.VaultAPIRow) bool {
		return row.SessionID == sid
	})
}

// resolve returns the four output fields, or errText on refusal.
func resolve(ctx context.Context, sessionID, cwd string, deps Deps) (string, string, string, string, string) {
	source := newPageRows(ctx, deps)
	role, subject, roleErr := resumeRole(ctx, sessionID, cwd, deps, source)
	if roleErr != "" {
		return "", roleErr, "", "", roleErr
	}
	launcher, launcherSource := resolveLauncher(ctx, sessionID, cwd, subject, deps, source)
	if launcher == "" {
		return "", launcherSource, "", "", launcherSource
	}
	if !safeLauncher.MatchString(launcher) || hasDotDot(launcher) {
		reason := fmt.Sprintf("launcher %s is not a plain script name or path", pythonRepr(launcher))
		return "", reason, "", "", reason
	}
	role = safeRole(role)
	chip, _ := chipFor(role, subject, roleMap(deps))
	return launcher, launcherSource, role, chip, ""
}

// pythonRepr formats a string like Python's repr: single-quoted with escapes.
func pythonRepr(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	escaped = strings.ReplaceAll(escaped, "\t", `\t`)
	return "'" + escaped + "'"
}

// hasDotDot reports whether any path segment is "..".
func hasDotDot(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

// safeRole narrows role to the three the chip table knows.
func safeRole(role string) string {
	if _, ok := roleChip[role]; ok {
		return role
	}
	return "agent"
}

// chipFor returns the chip and its source for a resolved role.
//
// A manager's chip follows its subject kind — a topic manager is pink, a goal
// manager stays orange (pkg.ManagerChip). A manager with no subject page (the
// page-less root, which resumeRole reads as `agent`) never reaches this arm.
func chipFor(role string, subject *subjectRef, mapping map[string]map[string]any) (string, string) {
	if role == "manager" {
		kind := ""
		if subject != nil {
			kind = subject.kind
		}
		return pkg.ManagerChip(kind), "manager-kind"
	}
	if entry, ok := mapping[roleMapKey[role]]; ok {
		if chip, ok := entry["chip"].(string); ok {
			chip = strings.ToLower(strings.TrimSpace(chip))
			if validChips[chip] {
				return chip, "role-map"
			}
		}
	}
	return roleChip[role], "role-default"
}

// roleMap reads the published role map, or nil when unreadable.
func roleMap(deps Deps) map[string]map[string]any {
	path := deps.Getenv("SUPERVISOR_ROLE_MAP")
	if path == "" {
		path = defaultRoleMap
	}
	raw, err := os.ReadFile(expandHome(path))
	if err != nil {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	out := map[string]map[string]any{}
	for key, value := range data {
		if entry, ok := value.(map[string]any); ok {
			out[key] = entry
		}
	}
	return out
}

// expandHome expands a leading ~ against the home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// resumeRole returns (role, subject, error) a resume must launch and colour by.
func resumeRole(ctx context.Context, sid, cwd string, deps Deps, source *pageRows) (string, *subjectRef, string) {
	configs, ok := deps.VaultConfigs(ctx)
	if !ok {
		return "agent", nil, ""
	}
	root, vault, found := vaultForCwd(cwd, configs)
	if !found {
		return "agent", nil, ""
	}
	vaultName := vaultNameOf(vault, root)
	subject, errText := sessionSubject(sid, vaultName, source)
	if errText != "" {
		return "agent", nil, errText
	}
	if subject != nil {
		return "manager", subject, ""
	}
	claimant, claimantErr := sessionClaimant(sid, vaultName, source)
	if claimantErr != "" {
		return "agent", nil, claimantErr
	}
	role := ""
	if claimant != nil {
		role = claimant.Role
	}
	if role == "" {
		role = "agent"
	}
	return role, nil, ""
}

// subjectRef is a manager subject kind and title.
type subjectRef struct {
	kind  string
	title string
}

// sessionSubject returns the goal or topic page claiming sid, or an error text.
func sessionSubject(sid, vaultName string, source *pageRows) (*subjectRef, string) {
	return subjectWhere(sid, vaultName, source, func(row pkg.VaultAPIRow) bool {
		return claimsRow(row, sid)
	})
}

// subjectWhere returns the one goal or topic page accepts matches, or an error text.
func subjectWhere(
	sid, vaultName string,
	source *pageRows,
	accepts func(pkg.VaultAPIRow) bool,
) (*subjectRef, string) {
	claims := []subjectRef{}
	for _, group := range []struct {
		kind    string
		subdirs []string
	}{{"topic", topicSubdirs}, {"goal", goalSubdirs}} {
		rows, err := source.rows(group.kind, vaultName, group.subdirs)
		if err != nil {
			return nil, vaultAPIErrorText(err)
		}
		for _, row := range rows {
			if !accepts(row) {
				continue
			}
			claims = append(claims, subjectRef{kind: group.kind, title: pageName(row)})
		}
	}
	if len(claims) > 1 {
		names := make([]string, 0, len(claims))
		for _, claim := range claims {
			names = append(names, claim.kind+" "+claim.title)
		}
		return nil, fmt.Sprintf("%d pages claim session %s (%s)", len(claims), sid, strings.Join(names, ", "))
	}
	if len(claims) == 0 {
		return nil, ""
	}
	return &claims[0], ""
}

// sessionClaimant returns the task page claiming sid, or an error text.
func sessionClaimant(sid, vaultName string, source *pageRows) (*pkg.VaultAPIRow, string) {
	rows, err := source.rows("task", vaultName, taskSubdirs)
	if err != nil {
		return nil, vaultAPIErrorText(err)
	}
	claimants := []pkg.VaultAPIRow{}
	for _, row := range rows {
		if claimsRow(row, sid) {
			claimants = append(claimants, row)
		}
	}
	if len(claimants) > 1 {
		names := make([]string, 0, len(claimants))
		for _, row := range claimants {
			names = append(names, pageName(row))
		}
		return nil, fmt.Sprintf("%d task pages claim session %s (%s)", len(claimants), sid, strings.Join(names, ", "))
	}
	if len(claimants) == 0 {
		return nil, ""
	}
	return &claimants[0], ""
}

// resolveLauncher returns (launcher, source), or ("", reason).
func resolveLauncher(ctx context.Context, sid, cwd string, subject *subjectRef, deps Deps, pages *pageRows) (string, string) {
	if override := deps.Getenv("SUPERVISOR_LAUNCHER"); override != "" {
		return override, "override"
	}
	if deps.Getenv("SUPERVISOR_VAULT_CONFIG") == "" && !vaultCLIFound() {
		return "", fmt.Sprintf(
			"environment-fault: vault-cli not found on PATH (%s) nor at %s",
			deps.Getenv("PATH"),
			"~/Documents/workspaces/go/bin/vault-cli, ~/go/bin/vault-cli, /opt/homebrew/bin/vault-cli, /usr/local/bin/vault-cli",
		)
	}
	configs, ok := deps.VaultConfigs(ctx)
	if !ok {
		return "", "vault-cli config could not be read"
	}
	root, vault, found := vaultForCwd(cwd, configs)
	if !found {
		display := cwd
		if display == "" {
			display = "(none)"
		}
		return "", fmt.Sprintf("cwd %s is under no configured vault", display)
	}
	vaultLauncher := strings.TrimSpace(vault.ClaudeScript)
	if vaultLauncher == "" {
		return "", fmt.Sprintf("vault %s has no claude_script", pythonRepr(vault.Name))
	}
	vaultName := vaultNameOf(vault, root)
	if subject != nil {
		return resolveManagerLauncher(vault, vaultName, vaultLauncher, subject, pages)
	}
	claimant, claimantErr := sessionClaimant(sid, vaultName, pages)
	if claimantErr != "" {
		return "", claimantErr
	}
	own := ""
	if claimant != nil {
		own = claimant.Launcher
	}
	workerDefault := strings.TrimSpace(vault.WorkerLauncher)
	for _, value := range []string{own, workerDefault} {
		if value != "" && (!safeLauncher.MatchString(value) || hasDotDot(value)) {
			return "", fmt.Sprintf("launcher %s is not a plain script name or path", pythonRepr(value))
		}
	}
	name, source := vaultLauncher, "vault"
	switch {
	case own != "":
		name, source = own, "task"
	case workerDefault != "":
		name, source = workerDefault, "worker-default"
	}
	if !strings.Contains(name, "/") {
		name = filepath.Join(filepath.Dir(vaultLauncher), name)
	}
	name = expandHome(name)
	if !isFile(name) {
		return "", fmt.Sprintf("launcher %s (%s) does not exist", name, source)
	}
	return name, source
}

// resolveManagerLauncher applies the manager launcher rule.
func resolveManagerLauncher(
	vault pkg.Vault,
	vaultName, vaultLauncher string,
	subject *subjectRef,
	source *pageRows,
) (string, string) {
	subdirs := goalSubdirs
	kind := "goal"
	if subject.kind == "topic" {
		subdirs = topicSubdirs
		kind = "topic"
	}
	rows, err := source.rows(kind, vaultName, subdirs)
	if err != nil {
		return "", vaultAPIErrorText(err)
	}
	own := ""
	for _, row := range rows {
		if strings.EqualFold(pageName(row), strings.TrimSpace(subject.title)) {
			own = row.ManagerLauncher
			break
		}
	}
	managerDefault := strings.TrimSpace(vault.ManagerLauncher)
	if managerDefault == "" {
		return managerLauncherResolve(vaultLauncher, own, "vault")
	}
	if !strings.Contains(managerDefault, "/") {
		managerDefault = filepath.Join(filepath.Dir(vaultLauncher), managerDefault)
	}
	return managerLauncherResolve(managerDefault, own, "manager-default")
}

// managerLauncherResolve delegates to the single Go home of
// manager-launcher.py's resolve in package pkg.
func managerLauncherResolve(launcher, own, defaultSource string) (string, string) {
	return pkg.ManagerLauncherResolveOwn(launcher, own, defaultSource)
}

// vaultForCwd returns the configured vault whose path holds cwd (longest wins).
func vaultForCwd(cwd string, configs []pkg.Vault) (string, pkg.Vault, bool) {
	realCwd := ""
	if cwd != "" {
		realCwd = realPath(cwd)
	}
	bestRoot := ""
	bestVault := pkg.Vault{}
	found := false
	for _, vault := range configs {
		raw := strings.TrimSpace(vault.Path)
		if raw == "" {
			continue
		}
		root := realPath(expandHome(raw))
		if root != "" && (realCwd == root || strings.HasPrefix(realCwd, root+string(os.PathSeparator))) {
			if !found || len(root) > len(bestRoot) {
				bestRoot, bestVault, found = root, vault, true
			}
		}
	}
	return bestRoot, bestVault, found
}

// realPath resolves symlinks and makes a path absolute.
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		if abs, err := filepath.Abs(resolved); err == nil {
			return abs
		}
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// pageRows loads one vault's page rows from vault-api, once per kind, and
// answers the lookups the disk scan used to: which goal or topic page claims a
// session, which task page claims it, and which subject page names a
// manager_launcher.
//
// Each kind's list call emits one audit log line (success or failure).
type pageRows struct {
	ctx    context.Context
	deps   Deps
	byKind map[string][]pkg.VaultAPIRow
}

// newPageRows builds a row source for one resolve call.
func newPageRows(ctx context.Context, deps Deps) *pageRows {
	return &pageRows{ctx: ctx, deps: deps, byKind: map[string][]pkg.VaultAPIRow{}}
}

// fieldsFor returns the projection fields one kind's rows are read with. A task
// row carries no manager_launcher and a goal or topic row carries no launcher, so
// each kind asks only for the fields its projection serves.
func fieldsFor(kind string) []string {
	if kind == "task" {
		return []string{"vault", "path", "title", "claude_session_id", "metrics_sessions", "role", "launcher"}
	}
	return []string{"vault", "path", "title", "claude_session_id", "metrics_sessions", "role", "manager_launcher"}
}

// rows returns the rows of one kind for vaultName in the order the disk scan
// served them: subdir order, then path order within each subdir.
func (p *pageRows) rows(kind, vaultName string, subdirs []string) ([]pkg.VaultAPIRow, error) {
	all, cached := p.byKind[kind]
	if !cached {
		client := p.deps.VaultAPI
		if client == nil {
			return nil, fmt.Errorf("vault-api unavailable: no client")
		}
		start := time.Now()
		fields := fieldsFor(kind)
		rows, err := client.ListFields(p.ctx, kind, fields)
		if err != nil {
			glog.Warningf(
				"vault-api list %s rows fields=%s rows=0 elapsed_ms=%d err=%v",
				kind, strings.Join(fields, ","), time.Since(start).Milliseconds(), err,
			)
			return nil, err
		}
		glog.Infof(
			"vault-api list %s rows fields=%s rows=%d elapsed_ms=%d",
			kind, strings.Join(fields, ","), len(rows), time.Since(start).Milliseconds(),
		)
		p.byKind[kind] = rows
		all = rows
	}
	out := []pkg.VaultAPIRow{}
	for _, sub := range subdirs {
		dir := filepath.ToSlash(filepath.Clean(sub))
		matched := []pkg.VaultAPIRow{}
		for _, row := range all {
			if vaultName != "" && row.Vault != "" && row.Vault != vaultName {
				continue
			}
			if filepath.ToSlash(filepath.Dir(filepath.FromSlash(row.Path))) != dir {
				continue
			}
			matched = append(matched, row)
		}
		sort.SliceStable(matched, func(i, j int) bool {
			return matched[i].Path < matched[j].Path
		})
		out = append(out, matched...)
	}
	return out, nil
}

// claimsRow reports whether the row records sid as its session — the page's
// claude_session_id or one of its metrics_sessions.
func claimsRow(row pkg.VaultAPIRow, sid string) bool {
	if row.SessionID == sid {
		return true
	}
	for _, id := range row.MetricsSessions {
		if id == sid {
			return true
		}
	}
	return false
}

// pageName is the page title the error lines name: the file's base name without
// its `.md` suffix.
func pageName(row pkg.VaultAPIRow) string {
	base := filepath.Base(filepath.FromSlash(row.Path))
	return strings.TrimSuffix(base, ".md")
}

// vaultNameOf is the vault name a row carries in its `vault` field: the
// configured name, or the vault directory's basename when the config named only
// a path.
func vaultNameOf(vault pkg.Vault, root string) string {
	if name := strings.TrimSpace(vault.Name); name != "" {
		return name
	}
	if root == "" {
		return ""
	}
	if base := filepath.Base(root); base != "." && base != string(filepath.Separator) {
		return base
	}
	return ""
}

// vaultAPIErrorText is the refusal printed when vault-api cannot answer: a
// failed read must never read as "no page claims the session".
func vaultAPIErrorText(err error) string {
	return fmt.Sprintf("vault-api unavailable: %v", err)
}

// isFile reports whether path is an existing regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// vaultCLIFound reports whether vault-cli resolves via SUPERVISOR_VAULT_CLI,
// PATH, GOPATH or the known install locations.
func vaultCLIFound() bool {
	return pkg.FindVaultCLI() != ""
}
