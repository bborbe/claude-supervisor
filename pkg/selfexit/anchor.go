// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

const (
	vaultConfigTimeout = 20 * time.Second
	// The fallbacks vault-cli applies when a vault configures no directory
	// (`pkg/config/config.go` GetTasksDir / GetGoalsDir / GetTopicsDir); `config list` omits an
	// unset key, so they are repeated here. Change both together.
	defaultTasksDir  = "Tasks"
	defaultGoalsDir  = "Goals"
	defaultTopicsDir = "23 Topics"
)

// VaultConfig is one row of `vault-cli config list --output json`.
type VaultConfig struct {
	Path      string `json:"path"`
	TasksDir  string `json:"tasks_dir"`
	GoalsDir  string `json:"goals_dir"`
	TopicsDir string `json:"topics_dir"`
}

func listVaultConfigs(ctx context.Context) []VaultConfig {
	runCtx, cancel := context.WithTimeout(ctx, vaultConfigTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "vault-cli", "config", "list", "--output", "json").Output()
	if err != nil {
		return nil
	}
	var configs []VaultConfig
	if json.Unmarshal(out, &configs) != nil {
		return nil
	}
	return configs
}

// page is one vault file that records this session.
type page struct {
	kind string // "task", "goal" or "topic"
	path string
	meta map[string]string
	body string
}

func (p page) owner() string { return orNone(p.meta["claude_session_id"]) }

// pageScan is every page of one kind that records the session. All of them are
// kept, not the first: pages stay stamped after they end, so one session can hold a
// completed page and a live one, and the live one must decide.
type pageScan struct {
	held   []page   // `claude_session_id` is this session
	handed []page   // listed only under `metrics_sessions`, and owned by a successor
	errors []string // unreadable, so any of them could be the live claim
}

// finishedReason names why the session's work is over, or why it is not proven.
func (d Deps) finishedReason(ctx context.Context, sid string, headless bool) (reason, refusal string) {
	tasksRoots, goalsRoots, topicsRoots := d.pageRoots(ctx)
	tasks := scanPages(ctx, "task", tasksRoots, sid)
	if len(tasks.errors) > 0 {
		return "", fmt.Sprintf("unreadable task file %s — it could be this session's live claim", tasks.errors[0])
	}
	if len(tasks.held) > 0 {
		// Held tasks decide alone, even over a live goal or topic: a session that
		// opened a goal and then worked its task stays stamped on both, and must be
		// able to close when the task is done.
		return d.heldTasksReason(sid, tasks.held, headless)
	}
	pages := scanPages(ctx, "goal", goalsRoots, sid)
	topics := scanPages(ctx, "topic", topicsRoots, sid)
	pages.held = append(pages.held, topics.held...)
	pages.handed = append(pages.handed, topics.handed...)
	pages.errors = append(pages.errors, topics.errors...)
	if len(pages.errors) > 0 {
		return "", fmt.Sprintf("unreadable goal/topic page %s — it could be this session's live claim", pages.errors[0])
	}
	if headless {
		if refusal := headlessPageRefusal(pages, len(tasks.handed) > 0); refusal != "" {
			return "", refusal
		}
	}
	switch {
	case len(pages.held) > 0:
		return d.heldPagesReason(sid, pages.held)
	case len(tasks.handed) > 0:
		return "handed off to " + tasks.handed[0].owner(), ""
	case len(pages.handed) > 0:
		p := pages.handed[0]
		return fmt.Sprintf("%s %s handed off to %s (session %s)", p.kind, p.path, p.owner(), sid), ""
	}
	return "", fmt.Sprintf(
		"no task, goal or topic carries claude_session_id %s — nothing proves the work is finished", sid)
}

// headlessPageRefusal refuses a headless SDK query on any goal or topic anchor. Its
// process ends with its turn, so it needs no exit, and the pane it would close is
// its spawner's.
func headlessPageRefusal(pages pageScan, taskHanded bool) string {
	candidates := pages.held
	if len(candidates) == 0 && !taskHanded {
		candidates = pages.handed
	}
	if len(candidates) == 0 {
		return ""
	}
	return fmt.Sprintf("%s %s: this session is a headless SDK query with no pane of its own "+
		"— it inherits its spawner's $WEZTERM_PANE, so exiting would close that tab",
		candidates[0].kind, candidates[0].path)
}

// heldTasksReason requires every held task to be finished or parked. A session can
// carry a completed task and a live one; the live one must win.
func (d Deps) heldTasksReason(sid string, held []page, headless bool) (string, string) {
	reasons := make([]string, 0, len(held))
	for _, task := range held {
		label := filepath.Base(task.path)
		ok, verdict := taskVerdict(task, d.Now, headless)
		if !ok {
			return "", label + ": " + verdict
		}
		if refusal := d.parkGuard(sid, label, verdict); refusal != "" {
			return "", refusal
		}
		reasons = append(reasons, label+" is "+verdict)
	}
	return strings.Join(reasons, "; "), ""
}

func (d Deps) heldPagesReason(sid string, held []page) (string, string) {
	reasons := make([]string, 0, len(held))
	for _, p := range held {
		label := p.kind + " " + p.path
		ok, verdict := pageVerdict(p, d.Now)
		if !ok {
			return "", label + ": " + verdict
		}
		if refusal := d.parkGuard(sid, label, verdict); refusal != "" {
			return "", refusal
		}
		reasons = append(reasons, label+" is "+verdict)
	}
	return fmt.Sprintf("%s (session %s)", strings.Join(reasons, "; "), sid), ""
}

// openBox matches a `- [ ]` or `- [/]` checkbox at any indent.
var openBox = regexp.MustCompile(`(?m)^[ \t]*-[ \t]*\[[ /]\]`)

const parkedPrefix = "parked until "

func taskVerdict(task page, now time.Time, headless bool) (bool, string) {
	status, deferDate := task.meta["status"], task.meta["defer_date"]
	if status == "aborted" {
		return true, status
	}
	if status == "in_progress" && deferDate != "" {
		if headless {
			return false, "task is parked, but this session is a headless SDK query with no pane of its own " +
				"— it inherits its spawner's $WEZTERM_PANE, so exiting would close that tab"
		}
		return parkVerdict("task is in_progress", deferDate, now)
	}
	if status != "completed" {
		return false, fmt.Sprintf("task status is %s, not completed or aborted", orNone(status))
	}
	if phase := task.meta["phase"]; phase != "done" {
		return false, fmt.Sprintf("task is completed but phase is %s, not done", orNone(phase))
	}
	if open := len(openBox.FindAllString(task.body, -1)); open > 0 {
		return false, fmt.Sprintf("task is completed but carries %d open box(es)", open)
	}
	return true, status
}

// pageVerdict is the goal/topic rule. The task rule does not transfer: a goal or
// topic stays `in_progress` across many sessions and its boxes describe the page's
// whole life, so gating on them would make every manager refuse.
func pageVerdict(p page, now time.Time) (bool, string) {
	status, deferDate := p.meta["status"], p.meta["defer_date"]
	if ended(status) {
		return true, status
	}
	if deferDate != "" {
		return parkVerdict(fmt.Sprintf("%s is %s", p.kind, orNone(status)), deferDate, now)
	}
	return false, fmt.Sprintf("this session still holds the %[1]s (claude_session_id) and its status is "+
		"%[2]s with no future defer_date — a %[1]s outlives its sessions, "+
		"so only a handover, a completed/aborted page or a park frees it", p.kind, orNone(status))
}

func ended(status string) bool { return status == "completed" || status == "aborted" }

func parkVerdict(state, deferDate string, now time.Time) (bool, string) {
	instant, ok := deferInstant(deferDate)
	if !ok {
		return false, fmt.Sprintf("%s and defer_date '%s' is not a future instant "+
			"— a date-only, offset-less or unparseable value is not a park", state, deferDate)
	}
	if !instant.After(now) {
		return false, fmt.Sprintf("%s and defer_date '%s' has already elapsed", state, deferDate)
	}
	return true, parkedPrefix + deferDate
}

// deferLayouts all carry an offset. A date-only or offset-less value names no
// instant, and guessing one would let a stale row free its session.
var deferLayouts = []string{
	time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04Z07:00",
	"2006-01-02 15:04:05Z07:00", "2006-01-02 15:04Z07:00",
}

func deferInstant(value string) (time.Time, bool) {
	for _, layout := range deferLayouts {
		if instant, err := time.Parse(layout, value); err == nil {
			return instant, true
		}
	}
	return time.Time{}, false
}

func (d Deps) pageRoots(ctx context.Context) (tasks, goals, topics []string) {
	override := func(name string) []string {
		return slices.DeleteFunc(
			filepath.SplitList(strings.TrimSpace(d.Getenv(name))),
			func(root string) bool { return root == "" },
		)
	}
	tasks, goals, topics = override("TASKS_ROOTS"), override("GOALS_ROOTS"), override("TOPICS_ROOTS")
	if len(tasks) > 0 && len(goals) > 0 && len(topics) > 0 {
		return tasks, goals, topics
	}
	var fromTasks, fromGoals, fromTopics []string
	for _, vault := range d.VaultConfigs(ctx) {
		if vault.Path == "" {
			continue
		}
		fromTasks = append(fromTasks, filepath.Join(vault.Path, firstNonEmpty(vault.TasksDir, defaultTasksDir)))
		fromGoals = append(fromGoals, filepath.Join(vault.Path, firstNonEmpty(vault.GoalsDir, defaultGoalsDir)))
		fromTopics = append(fromTopics, filepath.Join(vault.Path, firstNonEmpty(vault.TopicsDir, defaultTopicsDir)))
	}
	return orElse(tasks, fromTasks), orElse(goals, fromGoals), orElse(topics, fromTopics)
}

func orElse(values, fallback []string) []string {
	if len(values) > 0 {
		return values
	}
	return fallback
}

// scanPages reads every page under roots. A root that does not exist holds no
// page; a file that cannot be read is reported, never skipped.
func scanPages(ctx context.Context, kind string, roots []string, sid string) pageScan {
	var scan pageScan
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			scan.errors = append(scan.errors, root)
			continue
		}
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) != ".md" || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			path := filepath.Join(root, entry.Name())
			meta, sessions, body, err := readPage(ctx, path, sid)
			if err != nil {
				scan.errors = append(scan.errors, path)
				continue
			}
			switch p := (page{kind: kind, path: path, meta: meta, body: body}); {
			case meta["claude_session_id"] == sid:
				scan.held = append(scan.held, p)
			case slices.Contains(sessions, sid) && (meta["claude_session_id"] != "" || ended(meta["status"])):
				// With no successor and an open page nobody owns the work.
				scan.handed = append(scan.handed, p)
			}
		}
	}
	return scan
}

const quotes = `'"`

// readPage returns a page's top-level frontmatter scalars, the session ids under
// `metrics_sessions`, and its body. A frontmatter block that never closes is an
// error when it names sid, because its claim cannot be read.
func readPage(ctx context.Context, path, sid string) (meta map[string]string, sessions []string, body string, err error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- a listed vault page
	if err != nil {
		return nil, nil, "", errors.Wrapf(ctx, err, "read %s failed", path)
	}
	if !utf8.Valid(raw) {
		return nil, nil, "", errors.Errorf(ctx, "%s is not valid UTF-8", path)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	meta = map[string]string{}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return meta, nil, text, nil
	}
	block, body, ok := strings.Cut(rest+"\n", "\n---\n")
	if !ok {
		if strings.Contains(rest, sid) {
			return nil, nil, "", errors.Errorf(ctx, "%s has an unterminated frontmatter block", path)
		}
		return meta, nil, text, nil
	}
	section := ""
	for line := range strings.SplitSeq(block, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		nested := line[0] == ' ' || line[0] == '\t' || line[0] == '-'
		key, value, found := strings.Cut(strings.TrimLeft(line, " \t-"), ":")
		key, value = strings.TrimSpace(key), strings.Trim(strings.TrimSpace(value), quotes)
		switch {
		case !nested:
			section = key
			if found {
				meta[key] = value
			}
		case found && section == "metrics_sessions" && key == "session_id":
			sessions = append(sessions, value)
		}
	}
	return meta, sessions, body, nil
}

func orNone(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}
