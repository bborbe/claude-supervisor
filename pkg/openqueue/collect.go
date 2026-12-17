// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openqueue

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// topicsDirname is the vault's topic folder beside the task folder.
const topicsDirname = "23 Topics"

// goalDirnames are the vault's goal folders beside the task folder, newest first.
var goalDirnames = []string{"24 Goals", "23 Goals"}

// CollectDeps are the inputs of one collect run.
type CollectDeps struct {
	Today time.Time
	// TopicsDir and GoalsDir are nil when the flag was absent, so the vault's
	// sibling folders are derived; a set-but-empty value stays empty.
	TopicsDir *string
	GoalsDir  *string
	Stderr    io.Writer
	Inputs    Inputs
}

// GuardEnv is the context one row's guards are evaluated against.
type GuardEnv struct {
	Today        time.Time
	AttentionDir string
	Name         string
	Index        *fleetboard.VaultIndex
	TasksDir     string
	TaskIndex    map[string]string
	Stderr       io.Writer
	Stopped      func(subject, branch string) bool
	DeclaredWait func(sid, stateDir string, now time.Time) (verdict, mechanism string, err error)
}

// Collect returns the ranked rows that passed the guards plus the skipped ones
// with their reasons. `Select` applies the flag gate afterwards.
func Collect(ctx context.Context, tasksDir string, deps CollectDeps) ([]Row, []Skipped, error) {
	payload, err := deps.Inputs.approved(ctx, tasksDir)
	if err != nil {
		return nil, nil, err
	}
	entries := payload.Rows
	blocks := make(map[string]*string, len(entries))
	for _, entry := range entries {
		blocks[entry.Name] = readFrontmatter(tasksDir, entry.Name)
	}
	topicsDir := defaultTopicsDir(tasksDir)
	if deps.TopicsDir != nil {
		topicsDir = *deps.TopicsDir
	}
	goalsDir := defaultGoalsDir(tasksDir)
	if deps.GoalsDir != nil {
		goalsDir = *deps.GoalsDir
	}
	index := SubjectIndex(tasksDir, topicsDir, blocks, goalsDir)
	taskIndex := taskIndex(tasksDir)
	attentionDir := deps.Inputs.attentionDir()
	absTasksDir, absErr := filepath.Abs(tasksDir)
	if absErr != nil {
		absTasksDir = tasksDir
	}
	vaultRoot := filepath.Dir(absTasksDir)

	rows := make([]Row, 0, len(entries))
	skipped := make([]Skipped, 0)
	for _, entry := range entries {
		block := blocks[entry.Name]
		reason, guardErr := Guards(ctx, block, GuardEnv{
			Today:        deps.Today,
			AttentionDir: attentionDir,
			Name:         entry.Name,
			Index:        index,
			TasksDir:     tasksDir,
			TaskIndex:    taskIndex,
			Stderr:       deps.Stderr,
			Stopped: func(subject, branch string) bool {
				return deps.Inputs.stopped(vaultRoot, subject, branch)
			},
			DeclaredWait: deps.Inputs.declaredWait,
		})
		if guardErr != nil {
			return nil, nil, guardErr
		}
		if reason != "" {
			skipped = append(skipped, Skipped{Name: entry.Name, Reason: reason})
			continue
		}
		rows = append(rows, Row{
			Name:       entry.Name,
			ApprovedAt: entry.ApprovedAt,
			AgeSeconds: entry.AgeSeconds,
			Manager:    entry.Manager,
			Flagged:    isFlagged(block),
			Priority:   priorityOf(block),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rankLess(rows[i], rows[j])
	})
	return rows, skipped, nil
}

// rankLess orders by priority ascending, then oldest approval first.
func rankLess(a, b Row) bool {
	pa, pb := NoPriority, NoPriority
	if a.Priority != nil {
		pa = *a.Priority
	}
	if b.Priority != nil {
		pb = *b.Priority
	}
	if pa != pb {
		return pa < pb
	}
	return a.AgeSeconds > b.AgeSeconds
}

// Guards returns the reason this row may not open, or "" when it may.
func Guards(ctx context.Context, block *string, env GuardEnv) (string, error) {
	if block == nil {
		return "unreadable task file", nil
	}
	flagged := pkg.FlagAdmits(*block, "task")
	if pkg.FlaggedField(*block, "phase") == "todo" && !flagged {
		return "waiting approval", nil
	}
	if pkg.IsStopped(block) {
		return "stopped", nil
	}
	if env.Name != "" && env.Index != nil && env.Stopped != nil &&
		stoppedSubjectOf(env.Name, env.Index, env.Stopped) && !flagged {
		return "subject stood down", nil
	}
	if HasBlockedBy(*block) {
		if env.TasksDir == "" {
			return "blocked", nil
		}
		if BlockedByVerdict(*block, env.TasksDir, env.TaskIndex).Blocked {
			return "blocked", nil
		}
	}
	state, detail := deferStateOf(ctx, *block, env.Today)
	if state == string(pkg.DeferInvalid) {
		if env.Stderr != nil {
			fmt.Fprintf(env.Stderr, "open-queue: %s — treating as deferred\n", detail)
		}
	}
	if state == string(pkg.DeferDeferred) || state == string(pkg.DeferInvalid) {
		return "deferred", nil
	}
	return PriorWait(block, env.AttentionDir, env.Today, env.DeclaredWait)
}

// deferStateOf returns the row's defer state and the reason when invalid.
func deferStateOf(ctx context.Context, block string, today time.Time) (string, string) {
	value := pkg.FlaggedField(block, "defer_date")
	state, _, err := pkg.DeferState(ctx, value, today)
	if state == pkg.DeferInvalid && err != nil {
		return string(state), err.Error()
	}
	return string(state), ""
}

// SubjectIndex builds the task→goal→topic links the subject-tier stand-down read
// needs, from the vault on disk and the payload rows' own frontmatter blocks.
func SubjectIndex(
	tasksDir, topicsDir string, blocks map[string]*string, goalsDir string,
) *fleetboard.VaultIndex {
	taskOrder, taskTitles := pageTitles(tasksDir)
	topicOrder, _ := pageTitles(topicsDir)
	goalOrder, goalPages := pageTitles(goalsDir)
	taskGoals, taskManagedBy := blockLinks(blocks)

	goals := make(map[string]string, len(goalPages))
	goalsOrder := make([]string, 0, len(goalOrder))
	for _, goal := range goalOrder {
		key := strings.ToLower(goal)
		if _, exists := goals[key]; !exists {
			goalsOrder = append(goalsOrder, goal)
		}
		goals[key] = goal
	}
	goalTopics := map[string][]string{}
	taskTopics := map[string][]string{}
	for _, topic := range topicOrder {
		text, err := os.ReadFile(filepath.Join(topicsDir, topic+".md"))
		if err != nil {
			continue
		}
		for _, link := range goalsSectionLinks(string(text)) {
			key := strings.ToLower(strings.TrimSpace(link))
			if key == "" {
				continue
			}
			if _, ok := goalPages[key]; ok {
				goalTopics[key] = append(goalTopics[key], topic)
			} else if _, ok := taskTitles[key]; ok {
				taskTopics[key] = append(taskTopics[key], topic)
			} else {
				if _, exists := goals[key]; !exists {
					goalsOrder = append(goalsOrder, strings.TrimSpace(link))
				}
				goals[key] = strings.TrimSpace(link)
				goalTopics[key] = append(goalTopics[key], topic)
			}
		}
	}
	return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
		Topics:        topicOrder,
		Goals:         goalsOrder,
		TaskTitles:    taskOrder,
		TaskGoals:     taskGoals,
		GoalTopics:    goalTopics,
		TaskManagedBy: taskManagedBy,
		TaskTopics:    taskTopics,
	})
}

// blockLinks reads the `goals:` and `managed_by:` links of the payload blocks.
func blockLinks(blocks map[string]*string) (map[string][]string, map[string]string) {
	taskGoals := map[string][]string{}
	taskManagedBy := map[string]string{}
	for name, block := range blocks {
		if block == nil {
			continue
		}
		goals := trimAll(fleetboard.FrontmatterLinks(*block, "goals"))
		if len(goals) > 0 {
			taskGoals[strings.ToLower(name)] = goals
		}
		if owner := fleetboard.FrontmatterLinks(*block, "managed_by"); len(owner) > 0 {
			taskManagedBy[strings.ToLower(name)] = strings.TrimSpace(owner[0])
		}
	}
	return taskGoals, taskManagedBy
}

// trimAll trims every link.
func trimAll(links []string) []string {
	out := make([]string, len(links))
	for index, link := range links {
		out[index] = strings.TrimSpace(link)
	}
	return out
}

// pageTitles returns the `.md` stems of a directory in directory order, plus the
// lowercased lookup the Python dict carried. An unreadable directory is empty.
func pageTitles(directory string) ([]string, map[string]string) {
	byLower := map[string]string{}
	handle, err := os.Open(directory)
	if err != nil {
		return nil, byLower
	}
	defer handle.Close()
	names, err := handle.Readdirnames(-1)
	if err != nil {
		return nil, byLower
	}
	ordered := make([]string, 0, len(names))
	for _, name := range names {
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		stem := strings.TrimSuffix(name, ".md")
		key := strings.ToLower(stem)
		if _, exists := byLower[key]; !exists {
			ordered = append(ordered, stem)
		}
		byLower[key] = stem
	}
	return ordered, byLower
}

// goalsSectionListItem and goalsSectionWikilink mirror `fleet-board.py`'s list
// item and wikilink patterns for the `## Goals` section.
var (
	goalsSectionListItem = regexp.MustCompile(`^\s*-\s`)
	goalsSectionWikilink = regexp.MustCompile(`\[\[([^\]|#]+)`)
)

// goalsSectionLinks returns the wikilinks under a page's `## Goals` heading, one
// per list item — the port of `fleet-board._goals_section_links()`.
func goalsSectionLinks(text string) []string {
	out := []string{}
	for _, line := range ownership.GoalsSection(text) {
		if !goalsSectionListItem.MatchString(line) {
			continue
		}
		if match := goalsSectionWikilink.FindStringSubmatch(line); match != nil {
			out = append(out, match[1])
		}
	}
	return out
}

// defaultTopicsDir is the vault's `23 Topics/` beside tasksDir.
func defaultTopicsDir(tasksDir string) string {
	abs, err := filepath.Abs(tasksDir)
	if err != nil {
		abs = tasksDir
	}
	return filepath.Join(filepath.Dir(abs), topicsDirname)
}

// defaultGoalsDir is the vault's goal folder beside tasksDir: `24 Goals`, else
// `23 Goals`.
func defaultGoalsDir(tasksDir string) string {
	abs, err := filepath.Abs(tasksDir)
	if err != nil {
		abs = tasksDir
	}
	root := filepath.Dir(abs)
	for _, name := range goalDirnames {
		candidate := filepath.Join(root, name)
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate
		}
	}
	return filepath.Join(root, goalDirnames[0])
}

// stoppedSubjectOf reports whether any container the task belongs to is stood
// down: `managed_by` (both branches), its goals, the topics listing those goals,
// or a topic listing the task directly.
func stoppedSubjectOf(
	taskTitle string, index *fleetboard.VaultIndex, stopped func(subject, branch string) bool,
) bool {
	if managed, ok := index.ManagedByOf(taskTitle); ok && managed != "" {
		for _, branch := range []string{"goal", "topic"} {
			if stopped(managed, branch) {
				return true
			}
		}
	}
	for _, goal := range index.GoalsOf(taskTitle) {
		if stopped(goal, "goal") {
			return true
		}
		for _, topic := range index.TopicsOf(goal) {
			if stopped(topic, "topic") {
				return true
			}
		}
	}
	for _, topic := range index.TopicsOfTask(taskTitle) {
		if stopped(topic, "topic") {
			return true
		}
	}
	return false
}

// PriorWait reports whether the row's last session ended on a wait a new session
// cannot clear: `waiting-external` | `waiting-operator` | "".
func PriorWait(
	block *string, attentionDir string, now time.Time,
	declaredWait func(sid, stateDir string, now time.Time) (verdict, mechanism string, err error),
) (string, error) {
	if block == nil {
		return "", nil
	}
	newestSID := ""
	var newest map[string]any
	closed := map[string]bool{}
	for _, sid := range sessionIDSet(*block) {
		record, done := newestStop(sid, attentionDir)
		for key := range done {
			closed[key] = true
		}
		if record != nil && (newest == nil || numberAt(record) > numberAt(newest)) {
			newestSID, newest = sid, record
		}
	}
	if newest == nil {
		return "", nil
	}
	if declaredWait != nil {
		verdict, mechanism, err := declaredWait(newestSID, attentionDir, time.Unix(now.Unix(), 0))
		if err != nil {
			return "", err
		}
		if verdict == declaredwait.VerdictDeclared && mechanism == declaredwait.MechanismExternal {
			return "waiting-external", nil
		}
	}
	if kind, _ := newest["kind"].(string); kind == "question" {
		if !closed[valueKey(newest["item_id"])] {
			return "waiting-operator", nil
		}
	}
	return "", nil
}

// numberAt returns the Stop record's ts as a float, 0 when unreadable.
func numberAt(record map[string]any) float64 {
	if value, ok := record["ts"].(float64); ok {
		return value
	}
	return 0
}

// valueKey normalises a JSON value into a set key.
func valueKey(value any) string {
	switch typed := value.(type) {
	case nil:
		return "\x00nil"
	case string:
		return "s:" + typed
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// newestStop returns the newest Stop record and the closed item ids of one
// session's event log. A missing or unreadable log is (nil, empty).
func newestStop(sessionID, attentionDir string) (map[string]any, map[string]bool) {
	closed := map[string]bool{}
	path := filepath.Join(attentionDir, sessionID+".events.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, closed
	}
	var newest map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record == nil {
			continue
		}
		event := record["event"]
		if event == nil && record["closed_by"] != nil {
			closed[valueKey(record["item_id"])] = true
			continue
		}
		eventName, ok := event.(string)
		if !ok || eventName != "Stop" {
			continue
		}
		ts, ok := record["ts"].(float64)
		if !ok {
			continue
		}
		if newest == nil || ts > numberAt(newest) {
			newest = record
		}
	}
	return newest, closed
}

// sessionIDPattern matches every `metrics_sessions` session id.
var sessionIDPattern = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)

// sessionIDSet returns `claude_session_id` plus every `metrics_sessions` id.
func sessionIDSet(block string) []string {
	ids := []string{}
	primary := strings.Trim(fmScalar(block, "claude_session_id"), `'"`)
	if primary != "" {
		ids = append(ids, primary)
	}
	for _, match := range sessionIDPattern.FindAllStringSubmatch(block, -1) {
		sid := strings.Trim(match[1], `'"`)
		if sid == "" || contains(ids, sid) {
			continue
		}
		ids = append(ids, sid)
	}
	return ids
}

// contains reports whether list carries want.
func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// blockedByKey is `^blocked_by:[ \t]*(.*)$` (MULTILINE).
var blockedByKey = regexp.MustCompile(`(?m)^blocked_by:[ \t]*(.*)$`)

// HasBlockedBy reports whether the row declares any blocker, in either
// frontmatter shape.
func HasBlockedBy(block string) bool {
	loc := blockedByKey.FindStringSubmatchIndex(block)
	if loc == nil {
		return false
	}
	inline := strings.Trim(strings.Trim(strings.TrimSpace(block[loc[2]:loc[3]]), `"`), `'`)
	if inline != "" {
		return inline != "[]" && inline != "[ ]"
	}
	for _, line := range strings.Split(block[loc[1]:], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if strings.HasPrefix(strings.TrimSpace(line), "-") {
				return true
			}
			continue
		}
		break
	}
	return false
}

// priorityOf returns the row's `priority` as an int, or nil when absent or
// unparseable.
func priorityOf(block *string) *int {
	if block == nil {
		return nil
	}
	raw := strings.TrimSpace(pkg.FlaggedField(*block, "priority"))
	if raw == "" {
		return nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return nil
	}
	return &value
}

// isFlagged reports whether the row's flag admits it, provenance included.
func isFlagged(block *string) bool {
	if block == nil {
		return false
	}
	return pkg.FlagAdmits(*block, "task")
}

// readFrontmatter returns the frontmatter block of one task file, or nil when
// it cannot be read — nil is distinct from "".
func readFrontmatter(tasksDir, name string) *string {
	data, err := os.ReadFile(filepath.Join(tasksDir, name+".md"))
	if err != nil {
		return nil
	}
	block := pkg.FlaggedFrontmatter(string(data))
	return &block
}
