// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package orphancandidates

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

var (
	glyphRE    = regexp.MustCompile(`^[^\w\s]{1,2}\s+`)
	agoShortRE = regexp.MustCompile(`(^|\s)\d+(s|m) ago`)
	agoHoursRE = regexp.MustCompile(`(^|\s)[1-3]h ago`)
	hex8RE     = regexp.MustCompile(`\b[0-9a-f]{8}\b`)
)

type Pane struct {
	PaneID   any    `json:"pane_id"`
	WindowID any    `json:"window_id"`
	Title    string `json:"title"`
}
type Runner interface {
	Run(ctx context.Context, argv []string) (rc int, stdout, stderr string, err error)
}
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, argv []string) (int, string, string, error) {
	if len(argv) == 0 {
		return 1, "", "", fmt.Errorf("empty command")
	}
	//nolint:gosec // argv is built from fixed literals plus the script path.
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), stdout.String(), stderr.String(), nil
		}
		return 1, stdout.String(), stderr.String(), err
	}
	return 0, stdout.String(), stderr.String(), nil
}

// VaultAPI is the vault-api surface the candidate scan reads the task rows
// through. HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
}

// taskRowFields is the projection the candidate scan reads off the task list.
var taskRowFields = []string{
	"id", "title", "path", "vault", "status", "defer_date", "defer_date_raw",
	"created_by", "claude_session_id",
}

type Deps struct {
	HoldsPath string
	// LegacyHoldsPath is the pre-move hold store (`~/.claude/state/session-holds.json`),
	// read only when HoldsPath does not exist and no explicit override was set. Empty
	// disables the fallback; writes never target it.
	LegacyHoldsPath string
	RoleMapPath     string
	Now             func() time.Time
	Panes           func() ([]Pane, bool)
	RegistryNames   func() map[string]string
	Runner          Runner
	// VaultAPI reads the task rows; nil uses the local index.
	VaultAPI VaultAPI
	// Vaults resolves the --tasks-dir path to its configured vault name; nil
	// uses the local index's vault list.
	Vaults pkg.VaultLister
}

func DefaultDeps() Deps {
	holds := os.Getenv("SUPERVISOR_SESSION_HOLDS")
	legacyHolds := ""
	if holds == "" {
		holds = statehome.ServiceStateDir("session-holds.json")
		if home, err := statehome.HomeDir(); err == nil && home != "" {
			legacyHolds = filepath.Join(home, ".claude", "state", "session-holds.json")
		}
	}
	roleMap := os.Getenv("SUPERVISOR_ROLE_MAP")
	if roleMap == "" {
		roleMap = expandHome("~/.cache/wezterm-role-map.json")
	}
	client := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	deps := Deps{
		HoldsPath:       holds,
		LegacyHoldsPath: legacyHolds,
		RoleMapPath:     roleMap,
		Now:             time.Now,
		Runner:          ExecRunner{},
		VaultAPI:        client,
		Vaults:          pkg.NewVaultAPILister(client),
	}
	deps.Panes = func() ([]Pane, bool) { return defaultPanes(deps.Runner) }
	deps.RegistryNames = func() map[string]string {
		dir := os.Getenv("SUPERVISOR_SESSIONS_DIR")
		if dir == "" {
			dir = expandHome("~/.claude/sessions")
		}
		return defaultRegistryNames(dir)
	}
	return deps
}
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
func defaultPanes(runner Runner) ([]Pane, bool) {
	if _, err := exec.LookPath("wezterm"); err != nil {
		return []Pane{}, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, stdout, _, err := runner.Run(ctx, []string{"wezterm", "cli", "list", "--format", "json"})
	if err != nil || rc != 0 {
		return nil, false
	}
	var listing []Pane
	if err := json.Unmarshal([]byte(stdout), &listing); err != nil {
		return nil, false
	}
	return listing, true
}
func defaultRegistryNames(dir string) map[string]string {
	names := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(paths)
	for _, path := range paths {
		//nolint:gosec // path is a tasks-dir entry from filepath.Glob/ReadDir.
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		sid, _ := data["sessionId"].(string)
		if sid == "" {
			sid, _ = data["session_id"].(string)
		}
		name, _ := data["name"].(string)
		if sid != "" && name != "" {
			names[name] = sid
		}
	}
	return names
}

// rowDeferDate is the row's defer_date as the defer-date parser expects it.
func rowDeferDate(row pkg.VaultAPIRow) string {
	if strings.TrimSpace(row.DeferDateRaw) != "" {
		return row.DeferDateRaw
	}
	return row.DeferDate
}

// IsParked reports whether a task row is parked — a future defer_date or the
// recurring-task-creator class — plus a warning for an invalid defer_date.
func IsParked(ctx context.Context, deferDate, createdBy string, now time.Time) (string, string) {
	status, _, err := pkg.DeferState(ctx, deferDate, now)
	if status == pkg.DeferInvalid {
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		warning := fmt.Sprintf("orphan-candidates: %s — treating as parked", reason)
		return "defer_date", warning
	}
	if status == pkg.DeferDeferred || status == pkg.DeferInvalid {
		return "defer_date", ""
	}
	if createdBy == "recurring-task-creator" {
		return "created_by", ""
	}
	return "", ""
}
func ParseLiveIDs(stdout string) map[string]bool {
	ids := map[string]bool{}
	for _, line := range strings.Split(stdout, "\n") {
		if !agoShortRE.MatchString(line) && !agoHoursRE.MatchString(line) {
			continue
		}
		for _, id := range hex8RE.FindAllString(line, -1) {
			ids[id] = true
		}
	}
	return ids
}

// holdsReadPath returns the holds store to read: the moved path when it exists,
// else the pre-move legacy store when one is configured and exists.
func holdsReadPath(deps Deps) string {
	if deps.LegacyHoldsPath != "" {
		if _, err := os.Stat(deps.HoldsPath); os.IsNotExist(err) {
			if _, lerr := os.Stat(deps.LegacyHoldsPath); lerr == nil {
				return deps.LegacyHoldsPath
			}
		}
	}
	return deps.HoldsPath
}

func readHolds(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return map[string]any{}
	}
	holds, _ := data["holds"].(map[string]any)
	if holds == nil {
		return map[string]any{}
	}
	return holds
}
func holdWindowID(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, false
	}
	entry, _ := data["Hold"].(map[string]any)
	if entry == nil {
		return 0, false
	}
	window, ok := entry["window_id"].(float64)
	if !ok {
		return 0, false
	}
	return int(window), true
}
func sessionPane(sessionID string, listing []Pane, names map[string]string) (any, bool) {
	for _, pane := range listing {
		name := pane.Title
		if _, known := names[name]; !known {
			name = glyphRE.ReplaceAllString(name, "")
		}
		if names[name] == sessionID {
			return pane.PaneID, true
		}
	}
	return nil, false
}
func paneWindow(paneID any, listing []Pane) (int, bool) {
	for _, pane := range listing {
		if fmt.Sprint(pane.PaneID) == fmt.Sprint(paneID) {
			window, ok := pane.WindowID.(float64)
			if !ok {
				return 0, false
			}
			return int(window), true
		}
	}
	return 0, false
}
func inHoldWindow(deps Deps, target string) (bool, bool) {
	window, ok := holdWindowID(deps.RoleMapPath)
	if !ok {
		return false, true
	}
	listing, readOK := deps.Panes()
	if !readOK {
		return false, false
	}
	var paneID any
	if _, err := strconv.Atoi(target); err == nil {
		paneID = target
	} else {
		var found bool
		paneID, found = sessionPane(target, listing, deps.RegistryNames())
		if !found {
			return false, true
		}
	}
	got, ok := paneWindow(paneID, listing)
	if !ok {
		return false, true
	}
	return got == window, true
}
func isHeld(deps Deps, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	if _, ok := readHolds(holdsReadPath(deps))[sessionID].(map[string]any); ok {
		return true
	}
	inHold, known := inHoldWindow(deps, sessionID)
	return known && inHold
}

type Candidate struct {
	Task      string  `json:"task"`
	SessionID string  `json:"session_id"`
	AgeHours  float64 `json:"age_hours"`
}

//nolint:gocognit // the candidate filter mirrors the Python loop.
func Candidates(
	ctx context.Context,
	deps Deps,
	tasksDir string,
	now time.Time,
	maxAgeDays int,
	live map[string]bool,
	stderr *strings.Builder,
) ([]Candidate, error) {
	info, statErr := os.Stat(tasksDir)
	if statErr != nil {
		return nil, statErr
	}
	if !info.IsDir() {
		return nil, errors.Errorf(ctx, "%s is not a directory", tasksDir)
	}
	client := deps.VaultAPI
	if client == nil {
		client = pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	}
	lister := deps.Vaults
	if lister == nil {
		lister = pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()))
	}
	vaultConfig, err := pkg.VaultForPath(ctx, lister, tasksDir)
	if err != nil {
		return nil, err
	}
	tasksDirRel := filepath.ToSlash(filepath.Clean(tasksDirRelative(vaultConfig.Path, tasksDir)))
	rows, err := client.ListFields(ctx, "task", taskRowFields)
	if err != nil {
		return nil, err
	}
	matches := make([]pkg.VaultAPIRow, 0)
	for _, row := range rows {
		if vaultConfig.Name != "" && row.Vault != "" && row.Vault != vaultConfig.Name {
			continue
		}
		rowDir := filepath.ToSlash(filepath.Clean(filepath.Dir(filepath.FromSlash(row.Path))))
		if rowDir != tasksDirRel {
			continue
		}
		matches = append(matches, row)
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].Path < matches[j].Path })
	var out []Candidate
	for _, row := range matches {
		if strings.TrimSpace(row.Status) != "in_progress" {
			continue
		}
		parked, warning := IsParked(ctx, rowDeferDate(row), row.CreatedBy, now)
		if warning != "" {
			fmt.Fprintln(stderr, warning)
		}
		if parked != "" {
			continue
		}
		pagePath := filepath.Join(vaultConfig.Path, filepath.FromSlash(row.Path))
		pageInfo, err := os.Stat(pagePath)
		if err != nil {
			continue
		}
		ageHours := now.Sub(pageInfo.ModTime()).Hours()
		if maxAgeDays > 0 && ageHours > float64(maxAgeDays)*24 {
			continue
		}
		sessionID := row.SessionID
		if sessionID == "" || live[sessionID[:min(8, len(sessionID))]] {
			continue
		}
		if isHeld(deps, sessionID) {
			continue
		}
		out = append(out, Candidate{
			Task:      stemFromPath(row.Path),
			SessionID: sessionID,
			AgeHours:  ageHours,
		})
	}
	return out, nil
}

// tasksDirRelative is the tasks directory's path relative to its vault root.
//
// Both sides are made absolute and symlink-resolved first: the fleet sweep runs
// `orphan-candidates --tasks-dir .` from inside the tasks directory, and a
// relative or symlinked argument would otherwise reduce to `.` and drop every
// row.
func tasksDirRelative(vaultRoot, tasksDir string) string {
	abs, err := filepath.Abs(tasksDir)
	if err != nil {
		abs = tasksDir
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		abs = resolved
	}
	root := vaultRoot
	if resolved, evalErr := filepath.EvalSymlinks(vaultRoot); evalErr == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return filepath.Base(abs)
	}
	return rel
}

// stemFromPath is the page title a vault-api row's path names.
func stemFromPath(path string) string {
	base := filepath.Base(filepath.FromSlash(path))
	return strings.TrimSuffix(base, ".md")
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func Round1(value float64) float64 {
	return roundHalfEven(value, 1)
}
func Format0(value float64) string {
	return strconv.FormatFloat(roundHalfEven(value, 0), 'f', 0, 64)
}
func roundHalfEven(value float64, digits int) float64 {
	scale := 1.0
	for i := 0; i < digits; i++ {
		scale *= 10
	}
	scaled := value * scale
	floor := float64(int64(scaled))
	if scaled < 0 && float64(int64(scaled)) != scaled {
		floor = float64(int64(scaled) - 1)
	}
	diff := scaled - floor
	var result float64
	switch {
	case diff > 0.5:
		result = floor + 1
	case diff < 0.5:
		result = floor
	default:
		if int64(floor)%2 == 0 {
			result = floor
		} else {
			result = floor + 1
		}
	}
	return result / scale
}
