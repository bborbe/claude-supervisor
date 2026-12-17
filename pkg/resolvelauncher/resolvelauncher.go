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
}

// DefaultDeps wires the entry point to the real machine.
func DefaultDeps() Deps {
	return Deps{
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		Getenv:       os.Getenv,
		VaultConfigs: pkg.ReadVaultConfigs,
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

// resolve returns the four output fields, or errText on refusal.
func resolve(ctx context.Context, sessionID, cwd string, deps Deps) (string, string, string, string, string) {
	role, subject, roleErr := resumeRole(ctx, sessionID, cwd, deps)
	if roleErr != "" {
		return "", roleErr, "", "", roleErr
	}
	launcher, launcherSource := resolveLauncher(ctx, sessionID, cwd, subject, deps)
	if launcher == "" {
		return "", launcherSource, "", "", launcherSource
	}
	if !safeLauncher.MatchString(launcher) || hasDotDot(launcher) {
		reason := fmt.Sprintf("launcher %s is not a plain script name or path", pythonRepr(launcher))
		return "", reason, "", "", reason
	}
	role = safeRole(role)
	chip, _ := chipFor(role, roleMap(deps))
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
func chipFor(role string, mapping map[string]map[string]any) (string, string) {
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
func resumeRole(ctx context.Context, sid, cwd string, deps Deps) (string, *subjectRef, string) {
	configs, ok := deps.VaultConfigs(ctx)
	if !ok {
		return "agent", nil, ""
	}
	root, _, found := vaultForCwd(cwd, configs)
	if !found {
		return "agent", nil, ""
	}
	subject, errText := sessionSubject(sid, root)
	if errText != "" {
		return "agent", nil, errText
	}
	if subject != nil {
		return "manager", subject, ""
	}
	claimant, claimantErr := sessionClaimant(sid, root)
	if claimantErr != "" {
		return "agent", nil, claimantErr
	}
	role := ""
	if claimant != "" {
		role = pageField(claimant, "role")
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
func sessionSubject(sid, root string) (*subjectRef, string) {
	claims := []subjectRef{}
	for _, group := range []struct {
		kind    string
		subdirs []string
	}{{"topic", topicSubdirs}, {"goal", goalSubdirs}} {
		for _, path := range pages(root, group.subdirs) {
			text := readText(path)
			if !strings.Contains(text, sid) {
				continue
			}
			if containsString(sessionIDSet(frontmatter(text)), sid) {
				title := strings.TrimSuffix(filepath.Base(path), ".md")
				claims = append(claims, subjectRef{kind: group.kind, title: title})
			}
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
func sessionClaimant(sid, root string) (string, string) {
	claimants := []string{}
	for _, path := range pages(root, taskSubdirs) {
		text := readText(path)
		if !strings.Contains(text, sid) {
			continue
		}
		if containsString(sessionIDSet(frontmatter(text)), sid) {
			claimants = append(claimants, path)
		}
	}
	if len(claimants) > 1 {
		names := make([]string, 0, len(claimants))
		for _, path := range claimants {
			names = append(names, strings.TrimSuffix(filepath.Base(path), ".md"))
		}
		return "", fmt.Sprintf("%d task pages claim session %s (%s)", len(claimants), sid, strings.Join(names, ", "))
	}
	if len(claimants) == 0 {
		return "", ""
	}
	return claimants[0], ""
}

// resolveLauncher returns (launcher, source), or ("", reason).
func resolveLauncher(ctx context.Context, sid, cwd string, subject *subjectRef, deps Deps) (string, string) {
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
	if subject != nil {
		return resolveManagerLauncher(root, vault, vaultLauncher, subject)
	}
	claimant, claimantErr := sessionClaimant(sid, root)
	if claimantErr != "" {
		return "", claimantErr
	}
	own := ""
	if claimant != "" {
		own = pageField(claimant, "launcher")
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
func resolveManagerLauncher(root string, vault pkg.Vault, vaultLauncher string, subject *subjectRef) (string, string) {
	subdirs := goalSubdirs
	if subject.kind == "topic" {
		subdirs = topicSubdirs
	}
	page := ""
	for _, path := range pages(root, subdirs) {
		if strings.EqualFold(strings.TrimSuffix(filepath.Base(path), ".md"), strings.TrimSpace(subject.title)) {
			page = path
			break
		}
	}
	managerDefault := strings.TrimSpace(vault.ManagerLauncher)
	if managerDefault == "" {
		return managerLauncherResolve(vaultLauncher, page, "vault")
	}
	if !strings.Contains(managerDefault, "/") {
		managerDefault = filepath.Join(filepath.Dir(vaultLauncher), managerDefault)
	}
	return managerLauncherResolve(managerDefault, page, "manager-default")
}

// managerLauncherResolve ports manager-launcher.py's resolve.
func managerLauncherResolve(launcher, page, defaultSource string) (string, string) {
	own := ""
	if page != "" {
		own = pageField(page, "manager_launcher")
	}
	name, source := "", ""
	if own != "" {
		if !safeLauncher.MatchString(own) || hasDotDot(own) {
			return "", fmt.Sprintf("manager_launcher %s is not a plain script name or path", pythonRepr(own))
		}
		if strings.Contains(own, "/") {
			name = own
		} else {
			name = filepath.Join(filepath.Dir(launcher), own)
		}
		source = "subject"
	} else {
		if !safeLauncher.MatchString(launcher) || hasDotDot(launcher) {
			return "", fmt.Sprintf("manager launcher %s is not a plain script name or path", pythonRepr(launcher))
		}
		if defaultSource == "manager-default" {
			name, source = launcher, "manager-default"
		} else {
			sibling := launcherSibling(launcher)
			if isFile(sibling) {
				name, source = sibling, "claude-sibling"
			} else {
				name, source = launcher, "vault"
			}
		}
	}
	name = expandHome(name)
	if !isFile(name) {
		return "", fmt.Sprintf("launcher %s (%s) does not exist", name, source)
	}
	return name, source
}

// launcherSibling is manager-launcher.py's sibling() compatibility rung.
func launcherSibling(vaultLauncher string) string {
	head, base := filepath.Split(vaultLauncher)
	base = regexp.MustCompile(`-deepseek$`).ReplaceAllString(base, "")
	if strings.HasSuffix(base, "-claude") {
		return vaultLauncher
	}
	return filepath.Join(head, base+"-claude")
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

// pages returns sorted *.md files under the first existing subdirs of root.
func pages(root string, subdirs []string) []string {
	out := []string{}
	for _, sub := range subdirs {
		dir := filepath.Join(root, sub)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(dir, "*.md"))
		if err != nil {
			continue
		}
		sort.Strings(matches)
		out = append(out, matches...)
	}
	return out
}

// readText returns a page's text or "".
func readText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// frontmatter returns the block between the leading --- lines, or "".
func frontmatter(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	rest := text[3:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return ""
	}
	return rest[:idx]
}

// sessionIDSet mirrors manager-predispatch.py's session_id_set.
func sessionIDSet(fm string) []string {
	ids := []string{}
	primary := strings.Trim(scalarField(fm, "claude_session_id"), `"'`)
	if primary != "" {
		ids = append(ids, primary)
	}
	pattern := regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
	for _, match := range pattern.FindAllStringSubmatch(fm, -1) {
		sid := strings.Trim(match[1], `"'`)
		if sid != "" && !containsString(ids, sid) {
			ids = append(ids, sid)
		}
	}
	return ids
}

// scalarField reads one frontmatter scalar.
func scalarField(fm, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.+)$`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

// pageField reads one frontmatter scalar from a page, or "" when absent.
func pageField(path, key string) string {
	text := readText(path)
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	fm := ""
	if end != -1 {
		fm = text[3 : 3+end]
	}
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*['"]?([^'"\n]*?)['"]?[ \t]*$`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// containsString reports whether values contains want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// isFile reports whether path is an existing regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// vaultCLIFound reports whether vault-cli resolves on PATH or known locations.
func vaultCLIFound() bool {
	if _, err := os.Stat(expandHome("/opt/homebrew/bin/vault-cli")); err == nil {
		return true
	}
	if _, err := os.Stat(expandHome("/usr/local/bin/vault-cli")); err == nil {
		return true
	}
	if _, err := os.Stat(expandHome("~/Documents/workspaces/go/bin/vault-cli")); err == nil {
		return true
	}
	if _, err := os.Stat(expandHome("~/go/bin/vault-cli")); err == nil {
		return true
	}
	return false
}
