// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package progresswindow is the Go port of `scripts/progress-window.py`: the measured
// progress window — did this session move its anchor's closure, from disk. Slice 1 holds
// the pure helpers (time, anchor text, scope, blocked state, stuck order, anchor resolve).
package progresswindow

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Exit codes.
const (
	OK          = 0
	UnknownExit = 2
)

// WriteTools are the tool names whose calls count as writes.
var WriteTools = map[string]bool{"Edit": true, "Write": true, "NotebookEdit": true, "MultiEdit": true}

var (
	productionTouching = regexp.MustCompile(`(?i)production-touching`)
	operatorMarker     = regexp.MustCompile(`(?i)(?:^|\s)(?:pick\s+[—–]\s|approve:|40 Decisions/TDR)`)
	checkboxPattern    = regexp.MustCompile(`^- \[([ xX/])\] (.*)$`)
	openTaskPattern    = regexp.MustCompile(`^- \[( |/)\]`)
	goalLinkPattern    = regexp.MustCompile(`\[\[([^\]|#]+)`)
	closesPattern      = regexp.MustCompile(`closes\s+((?:SC|G)\d+)`)
	pathTokenPattern   = regexp.MustCompile("`([^`\\s]*/[^`\\s]*)`")
)

// UnknownError is a source that could not be read. Never a verdict about the session.
type UnknownError struct {
	Message string
}

func (u *UnknownError) Error() string { return u.Message }

// Box is one closure checkbox (`SC<n>` / `DoD<n>`).
type Box struct {
	Checked bool
	Text    string
}

// BoxSet preserves the Python dict's insertion order (SC then DoD, by ordinal).
type BoxSet struct {
	Order []string
	Boxes map[string]Box
}

// Get returns the box by id.
func (b BoxSet) Get(id string) (Box, bool) {
	box, ok := b.Boxes[id]
	return box, ok
}

// ParseTS parses a Python-style timestamp value (None / epoch ms / ISO string) to UTC.
func ParseTS(value any) (*time.Time, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case float64:
		return parseTSFloat(v), nil
	case int:
		stamp := time.UnixMilli(int64(v)).UTC()
		return &stamp, nil
	case int64:
		stamp := time.UnixMilli(v).UTC()
		return &stamp, nil
	case json.Number:
		return parseTSNumber(v.String())
	case string:
		return parseTSString(v)
	default:
		return parseTSString(fmt.Sprint(v))
	}
}

func parseTSFloat(millis float64) *time.Time {
	micros := int64(math.Round(millis * 1000))
	stamp := time.Unix(0, micros*1000).UTC()
	return &stamp
}

// parseTSNumber handles DecodeJSON's json.Number shape: integers as epoch milliseconds,
// fractions/exponents as Python's float seconds (`value / 1000.0`).
func parseTSNumber(raw string) (*time.Time, error) {
	if !strings.ContainsAny(raw, ".eE") {
		if millis, err := strconv.ParseInt(raw, 10, 64); err == nil {
			stamp := time.UnixMilli(millis).UTC()
			return &stamp, nil
		}
	}
	millis, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, &UnknownError{Message: "invalid timestamp " + raw}
	}
	return parseTSFloat(millis), nil
}

func parseTSString(value string) (*time.Time, error) {
	text := strings.TrimSpace(value)
	if strings.HasSuffix(text, "Z") {
		text = text[:len(text)-1] + "+00:00"
	}
	layouts := []string{
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if stamp, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			utc := stamp.UTC()
			return &utc, nil
		}
	}
	return nil, fmt.Errorf("invalid timestamp %q", value)
}

// ISO formats a timestamp as the Python `iso()` helper does.
func ISO(stamp time.Time) string {
	return stamp.UTC().Format("2006-01-02T15:04:05Z")
}

// EnvDir returns the env var or a default under `~/.claude`.
func EnvDir(name string, def ...string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	home, _ := os.UserHomeDir()
	parts := append([]string{home, ".claude"}, def...)
	return filepath.Join(parts...)
}

// ResolveAnchor resolves --anchor to an absolute path, falling back to a unique basename
// match under the Obsidian root when a relative anchor does not exist from the cwd.
func ResolveAnchor(raw string) string {
	abs, err := filepath.Abs(raw)
	if err != nil {
		abs = raw
	}
	direct, err := filepath.EvalSymlinks(abs)
	if err != nil {
		direct = abs
	}
	if filepath.IsAbs(raw) {
		return direct
	}
	if _, err := os.Stat(direct); err == nil {
		return direct
	}
	base := filepath.Base(raw)
	if base == "" || base == "." {
		return direct
	}
	root := obsidianRoot()
	info, err := os.Stat(root) //nolint:gosec // G703: root is OBSIDIAN_ROOT / the user's own vault root
	if err != nil || !info.IsDir() {
		return direct
	}
	hits := findBasename(root, base)
	if len(hits) != 1 {
		return direct
	}
	resolved, err := filepath.EvalSymlinks(hits[0])
	if err != nil {
		return direct
	}
	return resolved
}

func obsidianRoot() string {
	if root := os.Getenv("OBSIDIAN_ROOT"); root != "" {
		return root
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents", "Obsidian")
}

func findBasename(root, base string) []string {
	var hits []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error { //nolint:gosec // G703: the user's own vault root
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".obsidian", ".trash", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == base {
			hits = append(hits, path)
			if len(hits) > 1 {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return hits
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// Sections maps a lower-cased top-level heading to its lines.
func Sections(text string) map[string][]string {
	out := map[string][]string{}
	current := ""
	haveCurrent := false
	for _, line := range splitLines(text) {
		if strings.HasPrefix(line, "# ") {
			current = strings.ToLower(strings.TrimSpace(line[2:]))
			if _, exists := out[current]; !exists {
				out[current] = []string{}
			}
			haveCurrent = true
		} else if haveCurrent {
			out[current] = append(out[current], line)
		}
	}
	return out
}

// Boxes returns the closure boxes, `SC<n>` / `DoD<n>` by ordinal in their section.
func Boxes(text string) BoxSet {
	found := BoxSet{Boxes: map[string]Box{}}
	parts := Sections(text)
	for _, group := range []struct{ heading, prefix string }{
		{"success criteria", "SC"},
		{"definition of done", "DoD"},
	} {
		n := 0
		for _, line := range parts[group.heading] {
			match := checkboxPattern.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			n++
			id := fmt.Sprintf("%s%d", group.prefix, n)
			found.Order = append(found.Order, id)
			found.Boxes[id] = Box{
				Checked: strings.ContainsAny(match[1], "xX"),
				Text:    strings.TrimSpace(match[2]),
			}
		}
	}
	return found
}

// ProgressLines returns the lines of the `# Progress` section.
func ProgressLines(text string) []string {
	return Sections(text)["progress"]
}

// AddedEntries returns the new `# Progress` lines, grouped into contiguous entries.
func AddedEntries(before, after []string) []string {
	pool := map[string]int{}
	for _, line := range before {
		pool[line]++
	}
	var entries []string
	var current []string
	flush := func() {
		if len(current) == 0 {
			return
		}
		joined := strings.TrimSpace(strings.Join(current, "\n"))
		if joined != "" {
			entries = append(entries, joined)
		}
		current = nil
	}
	for _, line := range after {
		if pool[line] > 0 {
			pool[line]--
			flush()
		} else if strings.TrimSpace(line) != "" {
			current = append(current, line)
		} else if len(current) > 0 {
			current = append(current, line)
		}
	}
	flush()
	return entries
}

// GoalNamesFromRow turns the vault-api task row's `goals` entries into goal names:
// each entry may be a `[[Name]]` wikilink (the page's own spelling) or a bare name.
func GoalNamesFromRow(goals []string) []string {
	names := make([]string, 0, len(goals))
	for _, entry := range goals {
		matches := goalLinkPattern.FindAllStringSubmatch(entry, -1)
		if len(matches) == 0 {
			if trimmed := strings.TrimSpace(entry); trimmed != "" {
				names = append(names, trimmed)
			}
			continue
		}
		for _, match := range matches {
			names = append(names, strings.TrimSpace(match[1]))
		}
	}
	return names
}

// GoalLinks returns `Goal <box>` for every goal whose `# Tasks` line names this task
// `— closes <box>`.
func GoalLinks(vault, taskName string, goals []string) []string {
	var found []string
	seen := map[string]bool{}
	for _, goal := range goals {
		matches, _ := filepath.Glob(filepath.Join(vault, "*", globEscape(goal)+".md"))
		for _, path := range matches {
			for _, box := range goalBoxes(path, taskName) {
				if !seen[box] {
					seen[box] = true
					found = append(found, box)
				}
			}
		}
	}
	sort.Strings(found)
	return found
}

func goalBoxes(path, taskName string) []string {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var found []string
	for _, line := range splitLines(string(body)) {
		if strings.Contains(line, "[["+taskName+"]]") {
			for _, match := range closesPattern.FindAllStringSubmatch(line, -1) {
				found = append(found, match[1])
			}
		}
	}
	return found
}

func globEscape(value string) string {
	var b strings.Builder
	for _, r := range value {
		if strings.ContainsRune(`*?[`, r) {
			b.WriteByte('[')
			b.WriteRune(r)
			b.WriteByte(']')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ScopePaths returns the path-like tokens named in the anchor's `# Out of Scope` section.
func ScopePaths(text string) []string {
	if text == "" {
		return nil
	}
	lines := splitLines(text)
	start := -1
	for i, line := range lines {
		if strings.ToLower(strings.TrimSpace(line)) == "# out of scope" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil
	}
	var result []string
	for _, line := range lines[start:] {
		if strings.HasPrefix(line, "#") {
			break
		}
		for _, match := range pathTokenPattern.FindAllStringSubmatch(line, -1) {
			result = append(result, match[1])
		}
	}
	return result
}

// RuledOut is true when every changed path sits under a path the scope rules out.
func RuledOut(paths, ruled []string) bool {
	if len(paths) == 0 || len(ruled) == 0 {
		return false
	}
	for _, path := range paths {
		under := false
		for _, rule := range ruled {
			if path == rule || strings.HasPrefix(path, strings.TrimRight(rule, "/")+"/") {
				under = true
				break
			}
		}
		if !under {
			return false
		}
	}
	return true
}

// Blocked is the anchor's own operator-gate marker.
type Blocked struct {
	Class  string `json:"class"`
	Reason string `json:"reason"`
}

// BlockedState reads the anchor's own operator-gate markers, or nil.
func BlockedState(text string) *Blocked {
	if text == "" {
		return nil
	}
	section := ""
	openTask := false
	for _, line := range splitLines(text) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "# ") {
			section = strings.ToLower(stripped)
			continue
		}
		if section == "# tasks" && productionTouching.MatchString(stripped) &&
			openTaskPattern.MatchString(stripped) {
			openTask = true
		}
	}
	var progress []string
	inProgress := false
	for _, line := range splitLines(text) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "# ") {
			inProgress = strings.ToLower(stripped) == "# progress"
			continue
		}
		if inProgress && stripped != "" {
			progress = append(progress, stripped)
		}
	}
	marker := ""
	if len(progress) > 0 {
		marker = operatorMarker.FindString(progress[len(progress)-1])
	}
	if openTask {
		return &Blocked{Class: "D", Reason: "an open production-touching task line"}
	}
	if marker != "" {
		return &Blocked{Class: "C", Reason: fmt.Sprintf("the last Progress line carries `%s`", strings.TrimSpace(marker))}
	}
	return nil
}

// DriveStuckOrder orders the fleet's stuck list by the spec's ordered key.
func DriveStuckOrder(rows []map[string]any) []map[string]any {
	sorted := make([]map[string]any, len(rows))
	copy(sorted, rows)
	rank := func(row map[string]any) (int, float64, float64, float64) {
		gate := 1
		if class := strings.ToUpper(fmt.Sprint(row["gate_class"])); class == "D" || class == "E" {
			gate = 0
		}
		openBoxes := 1e6
		if value, ok := row["open_boxes"].(int); ok {
			openBoxes = float64(value)
		} else if value, ok := toFloat(row["open_boxes"]); ok {
			openBoxes = value
		}
		blocks, _ := toFloat(row["blocks"])
		minutes, _ := toFloat(row["minutes_since_ab"])
		return gate, openBoxes, -blocks, -minutes
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		gi, oi, bi, mi := rank(sorted[i])
		gj, oj, bj, mj := rank(sorted[j])
		if gi != gj {
			return gi < gj
		}
		if oi != oj {
			return oi < oj
		}
		if bi != bj {
			return bi < bj
		}
		return mi < mj
	})
	return sorted
}

func toFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// LocalHM formats a timestamp as local `HH:MM`.
func LocalHM(stamp string) string {
	parsed, err := ParseTS(stamp)
	if err != nil || parsed == nil {
		return ""
	}
	return parsed.Local().Format("15:04")
}
