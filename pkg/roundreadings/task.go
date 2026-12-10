// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// TasksDirname is the vault folder a member's tasks live in.
const TasksDirname = "25 Tasks"

var (
	frontmatterBlock = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	// The section boundaries are scanned line by line, not by regex: Go's RE2 has
	// no lookahead, and a hand-rolled scan is also the only way to keep the
	// delimiter newline OUT of the body the way the Python's lookahead did.
	checkboxLine     = regexp.MustCompile(`(?m)^\s*-\s*\[([ xX/])\]`)
	struckRow        = regexp.MustCompile(`^\s*-\s*\[ \]\s*~~\[\[[^\]]+\]\]~~`)
	metricsSessionID = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
)

// Task is one task file's reading.
type Task struct {
	Name         string
	Status       string
	Phase        string
	DeferDate    string
	Session      string
	Sessions     []string
	Goals        []string
	ProgressHash string
	BlockedBy    string
	Met          string
	MTime        float64
}

// ReadTask reads one task file, or reports false when it cannot be read or carries
// no frontmatter.
//
// `goalNames` is injected rather than re-derived: the shared `goals:` reader lives in
// `goals-declaration.py`, which has its own port owner, and a second copy here would
// be a second place for the admission rule to drift.
func ReadTask(path string, goalNames func(string) []string) (Task, bool) {
	file, err := os.Open(path)
	if err != nil {
		return Task{}, false
	}
	defer func() { _ = file.Close() }()

	// fstat on the descriptor we just read, never a second stat(path): the path could
	// be replaced between the two calls, and the idle clock has to describe the file
	// whose contents we actually hashed.
	info, err := file.Stat()
	if err != nil {
		return Task{}, false
	}
	body := make([]byte, info.Size())
	if _, err := file.Read(body); err != nil {
		return Task{}, false
	}
	text := string(body)

	frontmatter, ok := splitFrontmatter(text)
	if !ok {
		return Task{}, false
	}

	task := Task{
		Name:         strings.TrimSuffix(filepath.Base(path), ".md"),
		Status:       fmScalar(frontmatter, "status"),
		Phase:        fmScalar(frontmatter, "phase"),
		DeferDate:    fmScalar(frontmatter, "defer_date"),
		Session:      strings.Trim(fmScalar(frontmatter, "claude_session_id"), `'"`),
		Sessions:     sessionIDSet(frontmatter),
		ProgressHash: progressHash(text),
		BlockedBy:    fmListBody(frontmatter, "blocked_by"),
		Met:          checkboxCount(text, ""),
		MTime:        float64(info.ModTime().UnixNano()) / 1e9,
	}
	if goalNames != nil {
		task.Goals = goalNames(frontmatter)
	}
	return task, true
}

// ResolveTrackedByMember returns the tracked tasks and the members that admitted at
// least one of them.
//
// `resolve_tracked`'s flat list erases *which* member produced a task, and a caller
// that renders one row per member cannot recover it: a member is a goal name or a task
// name, and only a task name ever equals a row's name. Measured 2026-11-08: a caller
// deriving its unresolved set from the row names alone read a goal that admitted 30
// tasks as unresolved, carrying a spurious unread row beside them.
//
// Vault-only and pure: it never touches the registry.
func ResolveTrackedByMember(
	vault string,
	members []string,
	goalNames func(string) []string,
) ([]Task, []string) {
	tasksDir := filepath.Join(vault, TasksDirname)
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, nil
	}

	memberSet := make(map[string]bool, len(members))
	for _, member := range members {
		memberSet[member] = true
	}

	tracked := make([]Task, 0, len(entries))
	matched := make(map[string]bool, len(members))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		task, ok := ReadTask(filepath.Join(tasksDir, entry.Name()), goalNames)
		if !ok {
			continue
		}
		// Every member that admitted this task, not just the first: one task may name
		// two tracked goals, and both are resolved.
		admitted := false
		for _, goal := range task.Goals {
			if memberSet[goal] {
				matched[goal] = true
				admitted = true
			}
		}
		if memberSet[task.Name] { // declared directly as a task entry
			matched[task.Name] = true
			admitted = true
		}
		if !admitted {
			continue
		}
		tracked = append(tracked, task)
	}

	sort.Slice(tracked, func(left, right int) bool {
		return tracked[left].Name < tracked[right].Name
	})
	names := make([]string, 0, len(matched))
	for name := range matched {
		names = append(names, name)
	}
	sort.Strings(names)
	return tracked, names
}

// splitFrontmatter returns the first `---` block, or false when there is none.
func splitFrontmatter(text string) (string, bool) {
	match := frontmatterBlock.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// fmScalar reads one frontmatter scalar, trimmed.
func fmScalar(frontmatter, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// sessionIDSet returns the row's WHOLE id set: `claude_session_id` plus every
// `metrics_sessions` id.
//
// ⚠️ Extracted unanchored, deliberately. `metrics_sessions` entries are indented, so a
// line-anchored `^session_id:` match collects only the frontmatter id and silently
// reproduces the bug this exists to fix. Measured 2026-10-01: 64 of the 124 tasks
// carrying a `metrics_sessions` block carried no `claude_session_id` at all, so the
// single-field read left every one reading `none` while a live id sat in the next key.
func sessionIDSet(frontmatter string) []string {
	ids := make([]string, 0, 4)
	if primary := strings.Trim(fmScalar(frontmatter, "claude_session_id"), `'"`); primary != "" {
		ids = append(ids, primary)
	}
	for _, match := range metricsSessionID.FindAllStringSubmatch(frontmatter, -1) {
		sessionID := strings.Trim(match[1], `'"`)
		if sessionID == "" || containsString(ids, sessionID) {
			continue
		}
		ids = append(ids, sessionID)
	}
	return ids
}

// progressHash hashes the task's `# Progress` section — the sweep's change signal.
//
// The boundaries are the half a reader gets wrong, and the error is silent in the
// expensive direction: measured 2026-10-01, a reader that hashed the section INCLUDING
// its heading reported a mismatch against the stored value for 37 of 38 tracked rows.
func progressHash(text string) string {
	body, _ := sectionBody(text, "Progress")
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

// sectionBody returns a top-level `# <heading>` section's body, excluding the newline
// that precedes the next `# ` heading.
//
// The boundaries are the half a reader gets wrong: measured 2026-10-01, a reader that
// hashed the section INCLUDING its heading reported a mismatch for 37 of 38 tracked
// rows — a near-total false-positive rate that reads as movement on every row.
func sectionBody(text, heading string) (string, bool) {
	lines := strings.Split(text, "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimRight(line, " \t") == "# "+heading {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return "", false
	}
	// `\s*` in the Python's pattern is greedy, so the blank line(s) immediately after
	// the heading are part of the DELIMITER, not the body. Keeping them would put a
	// leading newline into the hash and move it on every task.
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	body := make([]string, 0, 16)
	for _, line := range lines[start:] {
		if strings.HasPrefix(line, "# ") {
			break
		}
		body = append(body, line)
	}
	return strings.Join(body, "\n"), true
}

// fmListBody returns the text `key:` declares its items in — inline or block — or "".
func fmListBody(frontmatter, key string) string {
	// ⚠️ `[ \t]*`, never `\s*`: `\s` matches a newline, so `^key:\s*(.*)$` consumed the
	// line break and captured the BLOCK's first item as though it were an inline value —
	// which then read as "an inline list" and lost the block's own indentation.
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	match := pattern.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	inline := strings.TrimSpace(match[1])
	if inline != "" {
		return inline
	}
	// A block form: the indented `- ` items that follow.
	lines := strings.Split(frontmatter, "\n")
	start := -1
	for index, line := range lines {
		if strings.HasPrefix(line, key+":") {
			start = index
			break
		}
	}
	if start < 0 {
		return ""
	}
	block := make([]string, 0, 4)
	for _, line := range lines[start+1:] {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			block = append(block, line)
			continue
		}
		break
	}
	return strings.Join(block, "\n")
}

// checkboxCount renders the section's met/total box count, or "—" when it has none.
//
// A struck row (`- [ ] ~~[[Task]]~~`) is excluded only when its box is UNTICKED: a
// struck row that was already ticked is a met box, and dropping it would hide completed
// work. Lines are split on a newline only — never a Unicode-aware split — because a
// struck row carrying one of those separators would split in two and escape the
// exclusion.
func checkboxCount(text, section string) string {
	body := text
	if section != "" {
		extracted, ok := sectionBody(text, section)
		if !ok {
			return "—"
		}
		body = extracted
	}

	boxes := make([]string, 0, 16)
	for _, line := range strings.Split(body, "\n") {
		match := checkboxLine.FindStringSubmatch(line)
		if match == nil || struckRow.MatchString(line) {
			continue
		}
		boxes = append(boxes, match[1])
	}
	if len(boxes) == 0 {
		return "—"
	}
	met := 0
	for _, box := range boxes {
		if box == "x" || box == "X" {
			met++
		}
	}
	return strconv.Itoa(met) + "/" + strconv.Itoa(len(boxes))
}

// containsString reports whether the slice holds the value.
func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
