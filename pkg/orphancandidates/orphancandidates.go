// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package orphancandidates is the Go port of `scripts/orphan-candidates.py`:
// enumerate open work whose owning session is gone.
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

	"github.com/bborbe/claude-supervisor/pkg"
)

var (
	frontmatterRE = regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`)
	glyphRE       = regexp.MustCompile(`^[^\w\s]{1,2}\s+`)
	agoShortRE    = regexp.MustCompile(`(^|\s)\d+(s|m) ago`)
	agoHoursRE    = regexp.MustCompile(`(^|\s)[1-3]h ago`)
	hex8RE        = regexp.MustCompile(`\b[0-9a-f]{8}\b`)
)

// Pane is one WezTerm pane record (the fields the hold window reads).
type Pane struct {
	PaneID   any    `json:"pane_id"`
	WindowID any    `json:"window_id"`
	Title    string `json:"title"`
}

// Runner runs a child command and returns its exit code and captured streams.
type Runner interface {
	Run(ctx context.Context, argv []string) (rc int, stdout, stderr string, err error)
}

// ExecRunner is the production runner.
type ExecRunner struct{}

// Run executes argv and captures stdout/stderr.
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

// Deps are the host dependencies the check reads, injected for tests.
type Deps struct {
	HoldsPath     string
	RoleMapPath   string
	Now           func() time.Time
	Panes         func() ([]Pane, bool)
	RegistryNames func() map[string]string
	Runner        Runner
}

// DefaultDeps wires the production environment.
func DefaultDeps() Deps {
	holds := os.Getenv("SUPERVISOR_SESSION_HOLDS")
	if holds == "" {
		holds = expandHome("~/.claude/state/session-holds.json")
	}
	roleMap := os.Getenv("SUPERVISOR_ROLE_MAP")
	if roleMap == "" {
		roleMap = expandHome("~/.cache/wezterm-role-map.json")
	}
	deps := Deps{
		HoldsPath:   holds,
		RoleMapPath: roleMap,
		Now:         time.Now,
		Runner:      ExecRunner{},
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

// Frontmatter returns the page's frontmatter block, or "" when it has none.
func Frontmatter(text string) string {
	match := frontmatterRE.FindStringSubmatch(text)
	if len(match) == 2 {
		return match[1]
	}
	return ""
}

// Field returns the first value of a scalar frontmatter key, or "".
func Field(block, key string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
	match := re.FindStringSubmatch(block)
	if len(match) != 2 {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

// IsParked reports whether the task is scheduled rather than abandoned, and
// returns an optional warning for an unreadable defer_date.
func IsParked(ctx context.Context, block string, now time.Time) (string, string) {
	status, _, err := pkg.DeferState(ctx, Field(block, "defer_date"), now)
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
	if Field(block, "created_by") == "recurring-task-creator" {
		return "created_by", ""
	}
	return "", ""
}

// ParseLiveIDs extracts the 8-char session ids from fleet-sessions output.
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
	if _, ok := readHolds(deps.HoldsPath)[sessionID].(map[string]any); ok {
		return true
	}
	inHold, known := inHoldWindow(deps, sessionID)
	return known && inHold
}

// Candidate is one orphan candidate row.
type Candidate struct {
	Task      string  `json:"task"`
	SessionID string  `json:"session_id"`
	AgeHours  float64 `json:"age_hours"`
}

// Candidates returns the orphan candidates in sorted task-name order.
//
//nolint:gocognit // the candidate filter mirrors the Python loop.
func Candidates(
	ctx context.Context,
	deps Deps,
	tasksDir string,
	now time.Time,
	maxAgeDays int,
	live map[string]bool,
	stderr *strings.Builder,
) []Candidate {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	var out []Candidate
	for _, name := range names {
		path := filepath.Join(tasksDir, name)
		//nolint:gosec // path is a tasks-dir entry from filepath.Glob/ReadDir.
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(stderr, "warn: %s: %v\n", path, err)
			continue
		}
		block := Frontmatter(string(raw))
		if block == "" || Field(block, "status") != "in_progress" {
			continue
		}
		parked, warning := IsParked(ctx, block, now)
		if warning != "" {
			fmt.Fprintln(stderr, warning)
		}
		if parked != "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		ageHours := now.Sub(info.ModTime()).Hours()
		if ageHours > float64(maxAgeDays)*24 {
			continue
		}
		sessionID := Field(block, "claude_session_id")
		if sessionID == "" || live[sessionID[:min(8, len(sessionID))]] {
			continue
		}
		if isHeld(deps, sessionID) {
			continue
		}
		out = append(out, Candidate{
			Task:      strings.TrimSuffix(name, ".md"),
			SessionID: sessionID,
			AgeHours:  ageHours,
		})
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Round1 mirrors Python's round(value, 1) (banker's rounding).
func Round1(value float64) float64 {
	return roundHalfEven(value, 1)
}

// Format0 mirrors Python's format(value, ".0f") (banker's rounding).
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
