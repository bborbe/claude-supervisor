// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Resolver statuses — the Python's module constants.
const (
	StatusPending      = "pending"
	StatusAccepted     = "accepted"
	StatusNone         = "none"
	StatusUnresolvable = "unresolvable"
	StatusNoTask       = "no-task"
	StatusScanFailed   = "scan-failed"
)

// decisionHeadingRE is the Python's `_DECISION_HEADING`.
var decisionHeadingRE = regexp.MustCompile(`(?m)^#\s+Decision\s*$`)

// taskDirNames are the per-vault task directory names, all scanned — the Python's
// `TASK_DIR_PAIRS`. Omitting a layout silently resolves that vault's sessions to
// `no-task`, which allows the very cards this gate exists to refuse.
var taskDirNames = []string{"25 Tasks", "24 Tasks", "23 Tasks", "tasks", "Tasks"}

// ResolverResult is the Python's resolve dict: {status, task, record, reason}.
type ResolverResult struct {
	Status string
	Task   string
	Record string
	Reason string
}

// SplitFrontmatter returns the frontmatter map and the body. A parse miss yields an
// empty map and the whole text.
func SplitFrontmatter(text string) (map[string]string, string) {
	if !strings.HasPrefix(text, "---") {
		return map[string]string{}, text
	}
	parts := strings.SplitN(text, "---", 3)
	if len(parts) < 3 {
		return map[string]string{}, text
	}
	front := map[string]string{}
	for _, line := range strings.Split(parts[1], "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		front[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "'\"")
	}
	return front, parts[2]
}

// BodyHash is the sha256 of the body after the closing `---`, trailing whitespace
// stripped. Frontmatter edits do not change it; a body edit does — the ack binds to
// the decision text the operator actually read.
func BodyHash(text string) string {
	_, body := SplitFrontmatter(text)
	sum := sha256.Sum256([]byte(strings.TrimRight(body, " \t\n\r\f\v")))
	return hex.EncodeToString(sum[:])
}

// iterVaultDirs lists the vault directories under root, sorted.
func iterVaultDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	dirs := make([]string, 0, len(names))
	for _, name := range names {
		dirs = append(dirs, filepath.Join(root, name))
	}
	return dirs, nil
}

// IterTaskFiles yields every task markdown file under root.
func IterTaskFiles(root string) ([]string, error) {
	vaultDirs, err := iterVaultDirs(root)
	if err != nil {
		return nil, err
	}
	seenDirs := map[string]bool{}
	seenAny := false
	var files []string
	for _, vaultDir := range vaultDirs {
		for _, name := range taskDirNames {
			dir := filepath.Join(vaultDir, name)
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
			// `tasks` and `Tasks` are the same directory on a case-insensitive
			// filesystem, so scanning both would count every task twice.
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				real = dir
			}
			if seenDirs[real] {
				continue
			}
			seenDirs[real] = true
			seenAny = true
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
					names = append(names, entry.Name())
				}
			}
			sort.Strings(names)
			for _, n := range names {
				files = append(files, filepath.Join(dir, n))
			}
		}
	}
	if !seenAny {
		return nil, errNoTaskDir{root: root}
	}
	return files, nil
}

// errNoTaskDir is the Python's "incomplete scan" RuntimeError.
type errNoTaskDir struct{ root string }

func (e errNoTaskDir) Error() string {
	return "incomplete scan: no task directory under " + e.root
}

// IterDecisionFiles yields every decision record under root's vaults.
func IterDecisionFiles(root string) ([]string, error) {
	vaultDirs, err := iterVaultDirs(root)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, vaultDir := range vaultDirs {
		dir := filepath.Join(vaultDir, "40 Decisions")
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, n := range names {
			files = append(files, filepath.Join(dir, n))
		}
	}
	return files, nil
}

// FindTaskBySession returns the path of the in-progress task of this session, or ""
// when none matches. Unreadable task files are an error, not a skip.
func FindTaskBySession(sessionID, root string) (string, error) {
	if root == "" {
		root = defaultVaultRoot()
	}
	files, err := IterTaskFiles(root)
	if err != nil {
		return "", err
	}
	unreadable := 0
	for _, path := range files {
		body, err := os.ReadFile(path)
		if err != nil {
			unreadable++
			continue
		}
		front, _ := SplitFrontmatter(string(body))
		if front["claude_session_id"] != sessionID {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(front["status"]))
		if status != "in_progress" && status != "todo" {
			continue
		}
		return path, nil
	}
	if unreadable > 0 {
		return "", errUnreadableTasks{count: unreadable}
	}
	return "", nil
}

type errUnreadableTasks struct{ count int }

func (e errUnreadableTasks) Error() string {
	return itoa(e.count) + " task file(s) unreadable"
}

type errUnreadableRecords struct{ count int }

func (e errUnreadableRecords) Error() string {
	return itoa(e.count) + " decision record(s) unreadable"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

// TitleOccurrences counts how many tasks across every registered vault carry this
// exact title.
func TitleOccurrences(taskName, root string) (int, error) {
	files, err := IterTaskFiles(root)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, path := range files {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if stem == taskName {
			count++
		}
	}
	return count, nil
}

// recordMatches is the Python's `_record_matches`.
func recordMatches(front map[string]string, taskName, taskID string, titleUnique bool) bool {
	related := strings.TrimSpace(front["related_task"])
	if related == "" {
		return false
	}
	if taskID != "" && strings.Contains(related, taskID) {
		return true
	}
	return titleUnique && related == "[["+taskName+"]]"
}

// Resolve resolves the decision state for one task file.
func Resolve(taskPath, root string) ResolverResult {
	if root == "" {
		root = defaultVaultRoot()
	}
	raw, err := os.ReadFile(taskPath)
	if err != nil {
		return ResolverResult{Status: StatusUnresolvable, Task: taskPath,
			Reason: "cannot read task: " + err.Error()}
	}
	text := string(raw)
	front, body := SplitFrontmatter(text)
	taskName := strings.TrimSuffix(filepath.Base(taskPath), filepath.Ext(taskPath))
	taskID := strings.TrimSpace(front["task_identifier"])
	required := strings.TrimSpace(front["required_decision"])

	flagged := strings.ToLower(strings.TrimSpace(front["wide_reach_decision"])) == "pending"
	block := decisionHeadingRE.MatchString(body)

	titleUnique := false
	if count, err := TitleOccurrences(taskName, root); err == nil {
		titleUnique = count == 1
	} else {
		return ResolverResult{Status: StatusUnresolvable, Task: taskPath, Reason: err.Error()}
	}

	type candidate struct {
		path  string
		text  string
		front map[string]string
	}
	var candidates []candidate
	unreadable := 0
	recordFiles, err := IterDecisionFiles(root)
	if err != nil {
		return ResolverResult{Status: StatusUnresolvable, Task: taskPath, Reason: err.Error()}
	}
	for _, recordPath := range recordFiles {
		recordRaw, err := os.ReadFile(recordPath)
		if err != nil {
			unreadable++
			continue
		}
		recordText := string(recordRaw)
		recordFront, _ := SplitFrontmatter(recordText)
		if !recordMatches(recordFront, taskName, taskID, titleUnique) {
			continue
		}
		candidates = append(candidates, candidate{path: recordPath, text: recordText, front: recordFront})
	}
	if unreadable > 0 {
		return ResolverResult{Status: StatusUnresolvable, Task: taskPath,
			Reason: errUnreadableRecords{count: unreadable}.Error()}
	}

	if required != "" {
		var named []candidate
		for _, c := range candidates {
			if strings.TrimSuffix(filepath.Base(c.path), filepath.Ext(c.path)) == required {
				named = append(named, c)
			}
		}
		if len(named) == 0 {
			return ResolverResult{Status: StatusUnresolvable, Task: taskPath, Record: required,
				Reason: "required_decision '" + required + "' names no existing record"}
		}
		candidates = named
	}

	if len(candidates) == 0 {
		if flagged || block {
			return ResolverResult{Status: StatusPending, Task: taskPath,
				Reason: "task carries a decision mark with no record"}
		}
		return ResolverResult{Status: StatusNone, Task: taskPath}
	}

	for _, c := range candidates {
		acked := strings.TrimSpace(c.front["acked_revision"])
		if acked != "" && acked == BodyHash(c.text) {
			return ResolverResult{Status: StatusAccepted, Task: taskPath, Record: c.path}
		}
	}
	return ResolverResult{Status: StatusPending, Task: taskPath, Record: candidates[0].path,
		Reason: "record present but no matching acked_revision"}
}

// ResolveForSession resolves the decision state for the task owned by sessionID —
// the post path's entry point.
//
// ⚠️ `no-task` (the scan ran and matched nothing) and `scan-failed` (the scan could
// not run) are distinct on purpose: collapsing them either silences the gate for
// every card or refuses every card in the fleet.
func ResolveForSession(sessionID, root string) ResolverResult {
	if root == "" {
		root = defaultVaultRoot()
	}
	path, err := FindTaskBySession(sessionID, root)
	if err != nil {
		// A machine with no vault root at all has no tasks — that is `no-task`, not
		// a failed scan. Without this split the gate refuses every card on any host
		// without the Obsidian root.
		if info, statErr := os.Stat(root); statErr != nil || !info.IsDir() {
			return ResolverResult{Status: StatusNoTask, Reason: "no vault root at " + root}
		}
		return ResolverResult{Status: StatusScanFailed, Reason: err.Error()}
	}
	if path == "" {
		return ResolverResult{Status: StatusNoTask,
			Reason: "no task matches session " + sessionID}
	}
	return Resolve(path, root)
}

// defaultVaultRoot is the Python's `_DEFAULT_ROOT`.
func defaultVaultRoot() string {
	return expandHome("~/Documents/Obsidian")
}
