// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"bytes"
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

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// livenessBranches are the branches `manager-liveness` accepts.
var livenessBranches = map[string]bool{"goal": true, "topic": true, "fleet": true, "task": true}

// suppressStates are the liveness states that suppress a card: a sleeping manager is
// a live owner waiting on its own defer_date, WORKING is mid-turn and IDLE is armed.
var suppressStates = map[string]bool{"OK": true, "WORKING": true, "IDLE": true, "SLEEPING": true}

// resolveScript is the node one-liner that calls `resolveMaxManagers` in
// `server/spawn-mode.mjs` — the same pure call the server makes per manager spawn.
const resolveScript = "import { readFileSync } from 'node:fs';" +
	"import { resolveMaxManagers } from './spawn-mode.mjs';" +
	"const path = process.env.MANAGER_CAP_CONFIG;" +
	"let file = {}, readError = null;" +
	"try { file = JSON.parse(readFileSync(path, 'utf8')); }" +
	"catch (e) {" +
	"  if (e.code === 'ENOENT') { file = {}; }" +
	"  else { readError = e.message; }" +
	"}" +
	"if (readError) { console.log(JSON.stringify({ readError })); }" +
	"else {" +
	"  const r = resolveMaxManagers({ file, path });" +
	"  console.log(JSON.stringify(r.error ? { resolveError: r.error }" +
	"    : { limit: r.limit, source: r.source, hardLimit: r.hardLimit, hardSource: r.hardSource }));" +
	"}"

// environment is the resolved runtime configuration for one invocation.
type environment struct {
	home             string
	stateDir         string
	legacyStateDir   string
	workerManagerDir string
	claudeWrapper    string
	config           string
	scriptsDir       string
	repoDir          string
}

// expandHome expands a leading `~` the way `os.path.expanduser` does.
func expandHome(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return home
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, path[2:])
	}
	return path
}

// resolveEnvironment reads the runtime configuration from the process environment.
func resolveEnvironment() environment {
	home, _ := os.UserHomeDir()
	stateDir := statehome.ServiceStateDir("manager-propose")
	if stateDir == "" {
		stateDir = filepath.Join(home, ".claude", "state", "manager-propose")
	}
	legacyStateDir := filepath.Join(home, ".claude", "state", "manager-propose")
	workerManager := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR")
	if workerManager == "" {
		workerManager = os.Getenv("WORKER_MANAGER_STATE_DIR")
	}
	if workerManager == "" {
		workerManager = "~/.claude/state/worker-manager"
	}
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "/opt/homebrew/bin/claude-wrapper"
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	config := os.Getenv("SUPERVISOR_CONFIG")
	if config == "" {
		config = filepath.Join(configHome, "claude-supervisor", "config.json")
	}
	scriptsDir := os.Getenv("PROPOSE_MANAGERS_SCRIPTS_DIR")
	if scriptsDir == "" {
		scriptsDir = "~/.claude/plugins/marketplaces/claude-supervisor/scripts"
	}
	scriptsDir = expandHome(scriptsDir)
	return environment{
		home:             home,
		stateDir:         stateDir,
		legacyStateDir:   legacyStateDir,
		workerManagerDir: expandHome(workerManager),
		claudeWrapper:    expandHome(wrapper),
		config:           config,
		scriptsDir:       scriptsDir,
		repoDir:          filepath.Dir(scriptsDir),
	}
}

// runner carries the invocation's context, environment and output streams.
type runner struct {
	ctx    context.Context
	env    environment
	out    io.Writer
	errOut io.Writer
	now    string
	// rows reads the vault-api row projection the scan consumes.
	rows VaultRowReader
	// lister resolves a root's tasks dir to its configured vault-api vault name.
	lister pkg.VaultLister
}

// slug builds the branch-prefixed state slug, refusing an unknown branch.
func slug(subject, branch string) (string, bool) {
	if !livenessBranches[branch] {
		return "", false
	}
	return branch + "--" + baseSlug(subject), true
}

// baseSlugPattern is the base slug's non-alphanumeric run.
var baseSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// baseSlug is the state slug's base transform.
func baseSlug(subject string) string {
	lowered := strings.ToLower(subject)
	return strings.Trim(baseSlugPattern.ReplaceAllString(lowered, "-"), "-")
}

// livenessJSON runs `claude-wrapper manager-liveness --json <args>` and parses the
// JSON object, or returns nil on any failure.
func (r *runner) livenessJSON(args ...string) map[string]any {
	full := append([]string{"manager-liveness", "--json"}, args...)
	result := runCommand(r.ctx, r.env.claudeWrapper, full, commandOptions{timeout: 20 * time.Second})
	if result.err != nil || result.exit != 0 || strings.TrimSpace(result.stdout) == "" {
		return nil
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(result.stdout), &view); err != nil {
		return nil
	}
	return view
}

// livenessOK reports whether a subject's manager loop on branch is held.
func (r *runner) livenessOK(subject, branch string) bool {
	stateSlug, ok := slug(subject, branch)
	if !ok {
		return false
	}
	view := r.livenessJSON("--slug", stateSlug)
	if view == nil {
		return false
	}
	state, _ := view["state"].(string)
	return suppressStates[state]
}

// registrationFor reads `(subject, branch, vault)` from a session's registration.
func (r *runner) registrationFor(sessionID string) *registration {
	if sessionID == "" || sessionID == "." || sessionID == ".." ||
		strings.ContainsAny(sessionID, "/\\\x00") {
		return nil
	}
	path := filepath.Join(r.env.workerManagerDir, sessionID+".json")
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	data, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	subject, subjectOK := data["subject"].(string)
	branch, branchOK := data["branch"].(string)
	if !subjectOK || !branchOK || subject == "" || branch == "" {
		return nil
	}
	vault, _ := data["vault"].(string)
	return &registration{Subject: subject, Branch: branch, Vault: vault}
}

// boardSessions decodes the board's sessions list, or returns nil when unreadable.
func boardSessions(boardJSON string) []any {
	var raw any
	if err := json.Unmarshal([]byte(boardJSON), &raw); err != nil {
		return nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	sessions, ok := object["sessions"].([]any)
	if !ok {
		return nil
	}
	return sessions
}

// liveRegistrations returns the registrations of live manager sessions.
func (r *runner) liveRegistrations(boardJSON string) []registration {
	sessions := boardSessions(boardJSON)
	if sessions == nil {
		return []registration{}
	}
	found := []registration{}
	for _, entry := range sessions {
		session, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := session["role"].(string); role != "manager" {
			continue
		}
		label, _ := session["label"].(string)
		if strings.TrimSpace(label) == RootName {
			continue
		}
		sessionID, _ := session["session_id"].(string)
		if record := r.registrationFor(sessionID); record != nil {
			found = append(found, *record)
		}
	}
	return found
}

// liveManagerLabels returns the live managers' labels, Fleet Manager excluded.
// ok=false is "unreadable", never "none".
func liveManagerLabels(boardJSON string) ([]string, bool) {
	sessions := boardSessions(boardJSON)
	if sessions == nil {
		return nil, false
	}
	labels := []string{}
	for _, entry := range sessions {
		session, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := session["role"].(string); role != "manager" {
			continue
		}
		label, _ := session["label"].(string)
		trimmed := strings.TrimSpace(label)
		if trimmed == RootName {
			continue
		}
		labels = append(labels, trimmed)
	}
	return labels, true
}

// FleetBoardJSON renders the fleet board's `--json` document and returns it with the
// exit code. Production runs pkg/fleetboard in-process; a package variable so the
// parity test can substitute the fixture's fake board script.
var FleetBoardJSON = func(ctx context.Context) (string, int) {
	opts, err := fleetboard.ParseArgs(ctx, []string{"--json"})
	if err != nil {
		return "", 2
	}
	var stdout, stderr bytes.Buffer
	if err := fleetboard.Run(
		ctx, opts, fleetboard.DefaultSources(ctx, opts.StuckMin), &stdout, &stderr,
	); err != nil {
		return stdout.String(), 1
	}
	return stdout.String(), 0
}

// liveManagers reads the board once and returns labels and registrations, or nil
// when the board could not be read.
func (r *runner) liveManagers() ([]string, []registration, bool) {
	stdout, exit := FleetBoardJSON(r.ctx)
	if exit != 0 {
		return nil, nil, false
	}
	labels, ok := liveManagerLabels(stdout)
	if !ok {
		return nil, nil, false
	}
	return labels, r.liveRegistrations(stdout), true
}

// capFacts is the resolver's answer.
type capFacts struct {
	soft       any
	hard       any
	source     any
	hardSource any
	hardInt    *int
	softInt    *int
}

// resolveCap calls the node resolver for the manager cap.
func (r *runner) resolveCap() *capFacts {
	env := append([]string{}, pkg.StripWorkerCredentialEnv(os.Environ(), nil)...)
	env = append(env, "MANAGER_CAP_CONFIG="+r.env.config)
	result := runCommand(
		r.ctx,
		"node",
		[]string{"--input-type=module", "-e", resolveScript},
		commandOptions{env: env, dir: filepath.Join(r.env.repoDir, "server")},
	)
	if result.err != nil {
		fmt.Fprintf(r.errOut, "UNKNOWN — cannot run node to resolve the manager cap: %s\n", result.err.Error())
		return nil
	}
	trimmed := strings.TrimSpace(result.stdout)
	var facts map[string]any
	if err := json.Unmarshal([]byte(trimmed), &facts); err != nil {
		detail := lastLine(result.stderr)
		fmt.Fprintf(r.errOut, "UNKNOWN — resolving the manager cap produced no answer: %s\n", detail)
		return nil
	}
	if readError, ok := facts["readError"]; ok && readError != nil && readError != "" {
		fmt.Fprintf(r.errOut, "UNKNOWN — cannot read %s: %v\n", r.env.config, readError)
		return nil
	}
	if resolveError, ok := facts["resolveError"]; ok && resolveError != nil && resolveError != "" {
		fmt.Fprintf(r.errOut, "UNKNOWN — %v\n", resolveError)
		return nil
	}
	return &capFacts{
		soft:       facts["limit"],
		hard:       facts["hardLimit"],
		source:     facts["source"],
		hardSource: facts["hardSource"],
		hardInt:    toIntPtr(facts["hardLimit"]),
		softInt:    toIntPtr(facts["limit"]),
	}
}

// toIntPtr converts a JSON number to *int, nil for null or non-integer.
func toIntPtr(value any) *int {
	switch typed := value.(type) {
	case float64:
		if typed == float64(int(typed)) {
			converted := int(typed)
			return &converted
		}
	case int:
		converted := typed
		return &converted
	}
	return nil
}

// lastLine returns the last non-empty stderr line, or "(no output)".
func lastLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "(no output)"
	}
	lines := splitLines(trimmed)
	return lines[len(lines)-1]
}

// vaults lists every configured vault that declares a tasks_dir.
func (r *runner) vaults() []root {
	result := runCommand(r.ctx, "vault-cli", []string{"config", "list", "--output", "json"}, commandOptions{})
	if result.err != nil {
		fmt.Fprintf(r.errOut, "UNKNOWN — cannot run vault-cli to list vaults: %s\n", result.err.Error())
		return nil
	}
	if result.exit != 0 {
		fmt.Fprintln(r.errOut, "UNKNOWN — `vault-cli config list` failed; the vault set is unknown")
		return nil
	}
	var raw any
	if err := json.Unmarshal([]byte(result.stdout), &raw); err != nil {
		fmt.Fprintln(r.errOut, "UNKNOWN — `vault-cli config list` did not return JSON")
		return nil
	}
	entries, ok := raw.([]any)
	if !ok {
		fmt.Fprintln(r.errOut, "UNKNOWN — `vault-cli config list` did not return a list")
		return nil
	}
	out := []root{}
	skipped := []string{}
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		path, _ := item["path"].(string)
		tasksDir, _ := item["tasks_dir"].(string)
		if path == "" || tasksDir == "" {
			continue
		}
		rootPath := filepath.Join(path, tasksDir)
		configuredName, _ := item["name"].(string)
		if !isDir(rootPath) {
			display := configuredName
			if display == "" {
				display = path
			}
			skipped = append(skipped, fmt.Sprintf("%s (%s)", display, rootPath))
			continue
		}
		topicsDir := firstDir(path, topicDirs)
		goalsDir := ""
		if configured, _ := item["goals_dir"].(string); configured != "" {
			goalsDir = filepath.Join(path, configured)
		}
		name := configuredName
		if name == "" {
			name = filepath.Base(path)
		}
		out = append(out, root{
			Name:      name,
			TasksDir:  rootPath,
			GoalsDir:  goalsDir,
			TopicsDir: topicsDir,
		})
	}
	for _, name := range skipped {
		fmt.Fprintf(r.errOut, "⚠️ skipped vault with no tasks dir: %s\n", name)
	}
	return out
}

// rootsFromArgs resolves `--tasks-dir` roots, or nil when one is not a tasks dir.
func (r *runner) rootsFromArgs(tasksDirs []string) []root {
	roots := []root{}
	for _, raw := range tasksDirs {
		path, err := filepath.Abs(raw)
		if err != nil {
			path = raw
		}
		if !isDir(path) {
			fmt.Fprintf(r.errOut, "UNKNOWN — tasks dir not found: %s\n", path)
			return nil
		}
		parent := filepath.Dir(path)
		roots = append(roots, root{
			Name:      filepath.Base(parent),
			TasksDir:  path,
			GoalsDir:  firstDir(parent, goalDirs),
			TopicsDir: firstDir(parent, topicDirs),
		})
	}
	return roots
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// firstDir returns the first existing subdirectory of parent among names, or "".
func firstDir(parent string, names []string) string {
	for _, name := range names {
		candidate := filepath.Join(parent, name)
		if isDir(candidate) {
			return candidate
		}
	}
	return ""
}

// sortedKeys returns a map's keys sorted.
func sortedKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
