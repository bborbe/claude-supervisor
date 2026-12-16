// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Vault is one vault root the scan reads. GoalsDir and TopicsDir are "" when the
// vault has no such directory — the Python's `None`.
type Vault struct {
	Name      string
	TasksDir  string
	GoalsDir  string
	TopicsDir string
}

// VaultEntry is one row of `vault-cli config list --output json`.
type VaultEntry struct {
	Name     string
	Path     string
	TasksDir string
	GoalsDir string
}

// Row is one approved, non-terminal task row, per goal link it carries.
type Row struct {
	Goal         string
	Vault        Vault
	Title        string
	Phase        *string
	Startability string
}

// Frontmatter returns the frontmatter block, or "" when the file has none.
//
// Mirrors the Python `\A---\n(.*?)\n---\n` with DOTALL: the block must open on the
// first line and close at the next `\n---\n`.
func Frontmatter(text string) string {
	if !strings.HasPrefix(text, "---\n") {
		return ""
	}
	rest := text[len("---\n"):]
	index := strings.Index(rest, "\n---\n")
	if index == -1 {
		return ""
	}
	return rest[:index]
}

// fieldPattern builds the `^key:\s*(.+)$` multiline regex the Python compiles per key.
func fieldPattern(key string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
}

// Field returns the first value of a scalar frontmatter key, and whether it exists.
func Field(block, key string) (string, bool) {
	match := fieldPattern(key).FindStringSubmatch(block)
	if match == nil {
		return "", false
	}
	return trimField(match[1]), true
}

// trimField is Python's `.strip().strip('"').strip("'")`.
func trimField(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

// listItemPattern is the `^\s+-\s+(.*)$` item match.
var listItemPattern = regexp.MustCompile(`^\s+-\s+(.*)$`)

// ListField returns the items of a YAML block list under key, or empty.
func ListField(block, key string) []string {
	keyPattern := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	out := []string{}
	collecting := false
	for _, line := range splitLines(block) {
		if keyPattern.MatchString(line) {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if match := listItemPattern.FindStringSubmatch(line); match != nil {
			out = append(out, trimField(match[1]))
		} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
			break
		}
	}
	return out
}

// splitLines mirrors Python's `str.splitlines` closely enough for frontmatter and
// topic pages: split on `\n`, drop a trailing `\r`.
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// GoalName unwraps a wikilink value: `[[Some Goal]]` / `'[[Some Goal]]'` -> `Some Goal`.
func GoalName(link string) string {
	text := strings.TrimSpace(link)
	text = strings.Trim(text, `"`)
	text = strings.Trim(text, `'`)
	text = strings.Trim(text, "[]")
	return strings.TrimSpace(text)
}

// classifyTokens.
const (
	Startable   = "startable"
	Unstartable = "unstartable"
	Unknown     = "unknown"
)

// livePhases are the phases whose approved work counts toward the threshold.
var livePhases = map[string]bool{"planning": true, "execution": true}

// liveStatuses are the non-terminal scheduling states.
var liveStatuses = map[string]bool{"next": true, "todo": true, "in_progress": true, "": true}

// Classify is the startability bit for one row's phase value.
func Classify(phase *string) string {
	if phase == nil {
		return Unstartable
	}
	if strings.TrimSpace(*phase) == "" {
		return Unknown
	}
	if livePhases[strings.ToLower(strings.TrimSpace(*phase))] {
		return Startable
	}
	return Unstartable
}

// Scan returns every approved, non-terminal task row, per goal link.
func Scan(roots []Vault) []Row {
	rows := []Row{}
	for _, root := range roots {
		entries, err := os.ReadDir(root.TasksDir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, filename := range names {
			if !strings.HasSuffix(filename, ".md") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(root.TasksDir, filename))
			if err != nil {
				continue
			}
			block := Frontmatter(string(data))
			if block == "" {
				continue
			}
			approved, ok := Field(block, "approved_at")
			if !ok || approved == "" {
				continue
			}
			status, _ := Field(block, "status")
			if !liveStatuses[strings.ToLower(strings.TrimSpace(status))] {
				continue
			}
			title := filename[:len(filename)-len(".md")]
			phaseValue, hasPhase := Field(block, "phase")
			var phase *string
			if hasPhase {
				value := phaseValue
				phase = &value
			}
			for _, link := range ListField(block, "goals") {
				rows = append(rows, Row{
					Goal:         GoalName(link),
					Vault:        root,
					Title:        title,
					Phase:        phase,
					Startability: Classify(phase),
				})
			}
		}
	}
	return rows
}

// wikilinkPattern is `\[\[([^\]]+)\]\]`.
var wikilinkPattern = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// TopicsByGoal returns `{goal title: {topic title, …}}` for one vault's topic pages.
func TopicsByGoal(vault Vault) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	if vault.TopicsDir == "" {
		return out
	}
	entries, err := os.ReadDir(vault.TopicsDir)
	if err != nil {
		return out
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, filename := range names {
		if !strings.HasSuffix(filename, ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(vault.TopicsDir, filename))
		if err != nil {
			continue
		}
		collecting := false
		for _, line := range splitLines(string(data)) {
			if strings.HasPrefix(line, "#") {
				stripped := strings.ToLower(strings.TrimSpace(line))
				stripped = strings.TrimLeft(stripped, "#")
				collecting = strings.TrimSpace(stripped) == "goals"
				continue
			}
			if !collecting {
				continue
			}
			for _, match := range wikilinkPattern.FindAllStringSubmatch(line, -1) {
				goal := GoalName(match[1])
				if out[goal] == nil {
					out[goal] = map[string]bool{}
				}
				out[goal][filename[:len(filename)-len(".md")]] = true
			}
		}
	}
	return out
}

// GoalPriority is the goal page's `priority`, or nil when it has none.
func GoalPriority(goalsDir, name string) *int {
	if goalsDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(goalsDir, name+".md"))
	if err != nil {
		return nil
	}
	block := Frontmatter(string(data))
	raw, ok := Field(block, "priority")
	if !ok {
		return nil
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return &value
}

// GoalPhase is the goal page's `phase`, or nil when it has none.
func GoalPhase(goalsDir, name string) *string {
	if goalsDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(goalsDir, name+".md"))
	if err != nil {
		return nil
	}
	block := Frontmatter(string(data))
	value, ok := Field(block, "phase")
	if !ok {
		return nil
	}
	return &value
}

// topicDirs are the topic folders a vault may keep its topic pages in.
var topicDirs = []string{"23 Topics", "22 Topics"}

// goalDirs are the goal folders probed beside a --tasks-dir.
var goalDirs = []string{"24 Goals", "23 Goals"}

// RootsFromArgs resolves `--tasks-dir` roots, or nil when one is not a tasks dir.
func RootsFromArgs(tasksDirs []string, stderr io.Writer) []Vault {
	roots := make([]Vault, 0, len(tasksDirs))
	for _, raw := range tasksDirs {
		path, err := filepath.Abs(raw)
		if err != nil {
			fmt.Fprintf(stderr, "UNKNOWN — tasks dir not found: %s\n", raw)
			return nil
		}
		if !isDir(path) {
			fmt.Fprintf(stderr, "UNKNOWN — tasks dir not found: %s\n", path)
			return nil
		}
		parent := filepath.Dir(path)
		roots = append(roots, Vault{
			Name:      filepath.Base(parent),
			TasksDir:  path,
			GoalsDir:  firstExistingDir(parent, goalDirs),
			TopicsDir: firstExistingDir(parent, topicDirs),
		})
	}
	return roots
}

// VaultsFromEntries builds roots from vault-cli's config list, naming every vault
// skipped for a missing tasks dir on stderr.
func VaultsFromEntries(entries []VaultEntry, stderr io.Writer) []Vault {
	out := []Vault{}
	skipped := []string{}
	for _, entry := range entries {
		if entry.Path == "" || entry.TasksDir == "" {
			continue
		}
		root := filepath.Join(entry.Path, entry.TasksDir)
		if !isDir(root) {
			name := entry.Name
			if name == "" {
				name = entry.Path
			}
			skipped = append(skipped, fmt.Sprintf("%s (%s)", name, root))
			continue
		}
		goalsDir := ""
		if entry.GoalsDir != "" {
			goalsDir = filepath.Join(entry.Path, entry.GoalsDir)
		}
		name := entry.Name
		if name == "" {
			name = filepath.Base(entry.Path)
		}
		out = append(out, Vault{
			Name:      name,
			TasksDir:  root,
			GoalsDir:  goalsDir,
			TopicsDir: firstExistingDir(entry.Path, topicDirs),
		})
	}
	for _, name := range skipped {
		fmt.Fprintf(stderr, "⚠️ skipped vault with no tasks dir: %s\n", name)
	}
	return out
}

// firstExistingDir returns the first existing join(base, name), or "".
func firstExistingDir(base string, names []string) string {
	for _, name := range names {
		candidate := filepath.Join(base, name)
		if isDir(candidate) {
			return candidate
		}
	}
	return ""
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
