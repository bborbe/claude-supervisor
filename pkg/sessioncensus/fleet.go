// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// DefaultFleetRowsTimeout bounds the classifier. It is a whole-fleet probe
// (a vault scan plus a liveness probe per row) and the census runs every 60 s,
// so a slow run degrades to census_ok 0 instead of starving the session mix.
const DefaultFleetRowsTimeout = 45 * time.Second

// The fleet family's closed vocabularies. FleetStates' order IS the emission
// order of claude_fleet_rows, and FleetQuantiles' order is the emission order
// of the two absent-age lines — one home each, so a later prompt cannot
// reorder them by accident.
var (
	FleetKinds     = []string{"task", "goal", "topic"}
	FleetStates    = []string{"live", "absent", "unknown", "parked", "held"}
	FleetQuantiles = []float64{0.5, 0.9}
)

// fleetRow is one row as `flagged-rows.py --json` reports it. Only the fields
// the coverage family reads are decoded.
type fleetRow struct {
	Kind      string   `json:"kind"`
	Role      string   `json:"role"`
	SessionID string   `json:"session_id"`
	Branch    string   `json:"branch"`
	Refused   []string `json:"refused"`
}

// FleetReader produces the coverage family from the fleet's own classifier.
type FleetReader struct {
	// Script is the classifier path; empty resolves it.
	Script string
	// CacheDir is the plugin cache root, default
	// ~/.claude/plugins/cache/claude-supervisor/supervisor.
	CacheDir string
	// MarketplaceDir is the fallback clone, default
	// ~/.claude/plugins/marketplaces/claude-supervisor.
	MarketplaceDir string
	// Python is the interpreter, default "python3".
	Python string
	// ProjectsDir is the transcript root the absent-row ages are read from,
	// default ~/.claude/projects.
	ProjectsDir string
	Runner      CommandRunner
	Timeout     time.Duration
	Now         libtime.CurrentDateTimeGetter
	// Lister reads the transcript tree. nil means the filesystem.
	Lister pkg.TranscriptLister

	mu          sync.Mutex
	transcripts *transcriptIndex
}

// index is the lazily built directory-listing index, shared with the token
// counter's shape: the absent-row ages resolve from a cached listing rather
// than one whole-tree glob per row.
func (r *FleetReader) index() *transcriptIndex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transcripts == nil {
		r.transcripts = newTranscriptIndex(r.Lister)
	}
	return r.transcripts
}

// Read runs the classifier once and returns the family, the count of absent
// rows with no transcript, and an error when the family cannot be published.
//
// ⚠️ The receiver is a POINTER so the transcript index survives between ticks.
// On a value receiver `r.classify` would take the address of the copy and the
// cache would be rebuilt cold on every call — correct, and silently useless.
func (r *FleetReader) Read(ctx context.Context) (*Fleet, int, error) {
	script, err := r.resolveScript(ctx)
	if err != nil {
		return nil, 0, err
	}
	if err := checkClassifier(ctx, script); err != nil {
		return nil, 0, err
	}
	out, err := r.run(ctx, script)
	if err != nil {
		return nil, 0, err
	}
	rows, err := decodeFleetRows(ctx, out)
	if err != nil {
		return nil, 0, err
	}
	return r.classify(ctx, rows)
}

// classify folds the rows into the coverage family.
func (r *FleetReader) classify(ctx context.Context, rows []fleetRow) (*Fleet, int, error) {
	counts := map[string]map[string]map[string]int{}
	ages := map[string][]float64{}
	untimed := 0
	now := r.now()
	projectsDir := r.projectsDir()
	index := r.index()
	index.refresh(ctx, projectsDir)
	for _, row := range rows {
		if !InEnum(row.Kind, FleetKinds) {
			return nil, 0, errors.Errorf(ctx, "kind outside the fleet vocabulary: %q", row.Kind)
		}
		role := fleetRole(row)
		state, err := rowState(ctx, row)
		if err != nil {
			return nil, 0, err
		}
		ensureFleetCounts(counts, row.Kind, role)
		counts[row.Kind][role][state]++
		if state != "absent" {
			continue
		}
		hit, ok := index.newest(row.SessionID)
		if !ok {
			untimed++
			continue
		}
		ages[role] = append(ages[role], ageSeconds(now, hit.modTime))
	}
	return &Fleet{Counts: counts, Ages: ages}, untimed, nil
}

// fleetWorkerRole is the coverage family's non-manager role.
const fleetWorkerRole = "worker"

// fleetRole maps a row onto the coverage family's two roles. A goal or topic
// row is a manager's; a task row is a manager's only when it says so.
func fleetRole(row fleetRow) string {
	if row.Kind == "goal" || row.Kind == "topic" || row.Role == RoleManager {
		return RoleManager
	}
	return fleetWorkerRole
}

// ensureFleetCounts makes the kind/role pair present with all five states at
// zero, so the renderer emits a zero state rather than dropping it.
func ensureFleetCounts(counts map[string]map[string]map[string]int, kind, role string) {
	if counts[kind] == nil {
		counts[kind] = map[string]map[string]int{}
	}
	if counts[kind][role] == nil {
		counts[kind][role] = map[string]int{}
	}
}

// ageSeconds is now minus mtime in seconds, never negative.
func ageSeconds(now, mtime time.Time) float64 {
	seconds := now.Sub(mtime).Seconds()
	if seconds < 0 {
		return 0
	}
	return seconds
}

// resolveScript resolves the classifier path: the newest cached version that
// ships it, else the marketplace clone.
func (r *FleetReader) resolveScript(ctx context.Context) (string, error) {
	if r.Script != "" {
		return r.Script, nil
	}
	cacheDir := r.CacheDir
	if cacheDir == "" {
		cacheDir = defaultPluginDir("cache", "supervisor")
	}
	marketplaceDir := r.MarketplaceDir
	if marketplaceDir == "" {
		marketplaceDir = defaultPluginDir("marketplaces", "")
	}
	if path, ok := newestCachedScript(cacheDir); ok {
		return path, nil
	}
	fallback := filepath.Join(marketplaceDir, "scripts", "flagged-rows.py")
	if _, err := os.Stat(fallback); err == nil {
		return fallback, nil
	}
	return "", errors.Errorf(ctx, "classifier not found under %s or %s", cacheDir, marketplaceDir)
}

// defaultPluginDir builds a claude-supervisor plugin path under the home dir.
func defaultPluginDir(kind, leaf string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	base := filepath.Join(home, ".claude", "plugins", kind, "claude-supervisor")
	if leaf == "" {
		return base
	}
	return filepath.Join(base, leaf)
}

// newestCachedScript returns the newest cached version's classifier, sorted by
// version number, never by mtime (which is install order).
func newestCachedScript(cacheDir string) (string, bool) {
	if cacheDir == "" {
		return "", false
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return "", false
	}
	type candidate struct {
		key  []int
		name string
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		key, ok := versionKey(entry.Name())
		if !ok {
			continue
		}
		candidates = append(candidates, candidate{key: key, name: entry.Name()})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return versionLess(candidates[i].key, candidates[j].key)
	})
	for i := len(candidates) - 1; i >= 0; i-- {
		path := filepath.Join(cacheDir, candidates[i].name, "scripts", "flagged-rows.py")
		if _, err := os.Stat(path); err == nil {
			return path, true
		}
	}
	return "", false
}

// versionKey parses a dotted-integer directory name into its numeric key.
func versionKey(name string) ([]int, bool) {
	parts := strings.Split(name, ".")
	key := make([]int, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return nil, false
		}
		key = append(key, value)
	}
	return key, true
}

// versionLess orders two numeric version keys component-wise.
func versionLess(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// checkClassifier refuses a script that predates the parked branch: it would
// map a parked row to absent and put a row that must not be resumed into the
// coverage denominator.
func checkClassifier(ctx context.Context, script string) error {
	text, err := os.ReadFile(script)
	if err != nil {
		return errors.Wrapf(ctx, err, "read classifier %s", script)
	}
	if !strings.Contains(string(text), `"parked"`) {
		return errors.Errorf(ctx,
			"classifier %s does not declare the parked branch; the claude-supervisor plugin must be updated",
			script)
	}
	return nil
}

// run invokes the classifier with the fixed argv and the classifier env.
func (r *FleetReader) run(ctx context.Context, script string) ([]byte, error) {
	python := r.Python
	if python == "" {
		python = "python3"
	}
	runner := r.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultFleetRowsTimeout
	}
	// `--json` and `--no-pane` are both load-bearing: without `--no-pane` the
	// classifier's pane probe blocks until the bound fires, so every healthy
	// fleet would degrade to census_ok 0.
	out, err := runner.Run(ctx, Command{
		Name:    python,
		Args:    []string{script, "--json", "--no-pane"},
		Env:     classifierEnv(),
		Timeout: timeout,
	})
	if err != nil {
		return nil, errors.Wrap(ctx, err, "run classifier")
	}
	return out, nil
}

// decodeFleetRows decodes the classifier payload, naming the first 200 bytes
// of stdout when it is not JSON.
func decodeFleetRows(ctx context.Context, out []byte) ([]fleetRow, error) {
	var payload struct {
		Rows []fleetRow `json:"rows"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		snippet := string(out)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, errors.Wrapf(ctx, err, "decode classifier output: %q", snippet)
	}
	return payload.Rows, nil
}

// classifierEnv is the child's environment. Under launchd the daemon's PATH is
// /usr/bin:/bin:/usr/sbin:/sbin, and the classifier resolves vault-cli from
// PATH — so when vault-cli is on this process's PATH, its directory is
// prepended to the child's. HOME is filled from os.UserHomeDir when absent,
// because the classifier reads the vault config from it.
func classifierEnv() []string {
	env := os.Environ()
	if path, err := exec.LookPath("vault-cli"); err == nil {
		env = prependPathDir(env, filepath.Dir(path))
	}
	if !hasEnvKey(env, "HOME") {
		if home, err := os.UserHomeDir(); err == nil {
			env = append(env, "HOME="+home)
		}
	}
	return env
}

// prependPathDir prepends dir to PATH unless it is already there.
func prependPathDir(env []string, dir string) []string {
	for i, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key != "PATH" {
			continue
		}
		for _, existing := range strings.Split(value, string(os.PathListSeparator)) {
			if existing == dir {
				return env
			}
		}
		updated := append([]string{}, env...)
		updated[i] = "PATH=" + dir + string(os.PathListSeparator) + value
		return updated
	}
	return append(env, "PATH="+dir)
}

// hasEnvKey reports whether env carries key.
func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

// projectsDir is the transcript root, defaulting to ~/.claude/projects.
func (r *FleetReader) projectsDir() string {
	if r.ProjectsDir != "" {
		return r.ProjectsDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// now reads the injected clock, defaulting to the real one.
func (r *FleetReader) now() time.Time {
	getter := r.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}
