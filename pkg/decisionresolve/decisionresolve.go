// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package decisionresolve is the Go port of `scripts/task-decision-resolver.py`: whether a
// task has a wide-reach decision pending, and whether that decision is accepted.
//
// One resolver, two entry points — the **post path** (`ResolveForSession`, so a deciding
// card is refused while the task it belongs to waits on a decision) and the **close path**
// (`Resolve`, so a task cannot close while its required record is unaccepted).
//
// ⚠️ **Failure is refusal, never allow.** A missing, unreadable or failing resolver must
// not reopen the fail-open hole this package exists to close, so every error path returns
// `unresolvable` (or `scan-failed` on the post path) and both callers treat that as refuse.
package decisionresolve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/bborbe/errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Status values. The post path needs two facts the old single `unresolvable` collapsed:
//
//   - NoTask — the scan ran and found no task for this session. A producer that
//     genuinely has no task (a script, a cron job) lands here and may post; refusing it
//     would be a fleet-wide card outage.
//   - ScanFailed — the scan could not run (unreadable vault, no task directory). A
//     task-bearing producer whose lookup failed lands here and must be refused: we do
//     not know whether a decision is pending.
const (
	// StatusPending means a decision is outstanding; callers refuse.
	StatusPending = "pending"
	// StatusAccepted means the required record's acked revision matches; callers allow.
	StatusAccepted = "accepted"
	// StatusNone means no decision is marked and none is required; callers allow.
	StatusNone = "none"
	// StatusUnresolvable means the resolver could not establish the state; callers refuse.
	StatusUnresolvable = "unresolvable"
	// StatusNoTask means the scan ran and matched no task for this session; the post
	// path allows, because a script or cron producer has no task by construction.
	StatusNoTask = "no-task"
	// StatusScanFailed means the scan could not run; the post path refuses.
	StatusScanFailed = "scan-failed"
)

// defaultRoot is the vault root the Python read.
const defaultRoot = "~/Documents/Obsidian"

// taskDirNames are the per-vault task directory names. The layouts are per-vault
// configured, not fixed: private-personal and the seibert vaults use 24/25,
// private-starcitizen and private-family use 23/24, and the agent runtimes use a
// lowercase `tasks/`. Omitting a layout silently resolves that vault's sessions to
// `no-task`, which ALLOWS the very cards this gate exists to refuse.
var taskDirNames = []string{"25 Tasks", "24 Tasks", "23 Tasks", "tasks", "Tasks"}

// decisionDirName is where a vault keeps its decision records.
const decisionDirName = "40 Decisions"

// Result is one resolution. The field order is the Python's, because the CLI prints the
// record and a reordered object reads as a different shape to anything parsing it.
type Result struct {
	Status string  `json:"status"`
	Task   *string `json:"task"`
	Record *string `json:"record"`
	Reason string  `json:"reason"`
}

// SplitFrontmatter returns the frontmatter as a flat map and the body. A parse miss
// yields an empty map and the whole text, exactly as the Python did: a malformed header
// must not turn a task into an error.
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
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || !strings.Contains(line, ":") {
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		front[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "'\"")
	}
	return front, parts[2]
}

// BodyHash is sha256 of the body after the closing `---`, trailing whitespace stripped.
// Frontmatter edits do not change it; a body edit does — the ack binds to the decision
// text the operator actually read.
func BodyHash(text string) string {
	_, body := SplitFrontmatter(text)
	sum := sha256.Sum256([]byte(strings.TrimRight(body, " \t\r\n")))
	return hex.EncodeToString(sum[:])
}

// Root resolves the vault root, honouring the default when the caller names none.
func Root(root string) string {
	if root != "" {
		return root
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, strings.TrimPrefix(defaultRoot, "~/"))
}

// vaultDirs lists every vault directory under the root. An unreadable root is an error,
// not an empty list: "there is nothing" and "could not tell" are different answers.
func vaultDirs(ctx context.Context, root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "cannot list %s", root)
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

// taskFiles walks every registered vault's task directory. `tasks` and `Tasks` are the
// same directory on a case-insensitive filesystem, so they are deduped by realpath —
// scanning both would count every task twice and break the title-uniqueness check that
// gates the title join.
func taskFiles(ctx context.Context, root string) ([]string, error) {
	dirs, err := vaultDirs(ctx, root)
	if err != nil {
		return nil, err
	}
	var files []string
	seen := map[string]struct{}{}
	seenAny := false
	for _, vaultDir := range dirs {
		for _, name := range taskDirNames {
			dir := filepath.Join(vaultDir, name)
			info, statErr := os.Stat(dir)
			if statErr != nil || !info.IsDir() {
				continue
			}
			real, evalErr := filepath.EvalSymlinks(dir)
			if evalErr != nil {
				real = dir
			}
			if _, dup := seen[real]; dup {
				continue
			}
			seen[real] = struct{}{}
			seenAny = true
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				return nil, errors.Wrapf(ctx, readErr, "cannot list %s", dir)
			}
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".md") {
					names = append(names, entry.Name())
				}
			}
			sort.Strings(names)
			for _, entry := range names {
				files = append(files, filepath.Join(dir, entry))
			}
		}
	}
	if !seenAny {
		return nil, errors.Errorf(ctx, "incomplete scan: no task directory under %s", root)
	}
	return files, nil
}

// decisionFiles lists every decision record across the registered vaults.
func decisionFiles(ctx context.Context, root string) ([]string, error) {
	dirs, err := vaultDirs(ctx, root)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, vaultDir := range dirs {
		dir := filepath.Join(vaultDir, decisionDirName)
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			continue
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return nil, errors.Wrapf(ctx, readErr, "cannot list %s", dir)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, entry := range names {
			files = append(files, filepath.Join(dir, entry))
		}
	}
	return files, nil
}

// recordMatches decides whether a record belongs to this task. The join is the task's
// `task_identifier` UUID, never its title: a title scan misses when the record spells it
// differently and matches the wrong task when two vaults hold the same name.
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
func Resolve(ctx context.Context, taskPath, root string) Result {
	root = Root(root)
	task := taskPath
	text, err := os.ReadFile(taskPath) // #nosec G304 -- the caller names the task it is closing.
	if err != nil {
		return Result{Status: StatusUnresolvable, Task: &task,
			Reason: fmt.Sprintf("cannot read task: %v", err)}
	}
	front, body := SplitFrontmatter(string(text))
	taskName := strings.TrimSuffix(filepath.Base(taskPath), ".md")
	taskID := strings.TrimSpace(front["task_identifier"])
	required := strings.TrimSpace(front["required_decision"])

	// The other two marks the criterion names. A task carrying either waits on a decision
	// even when no record exists yet — the incident this gate targets had no record at
	// all, so reading records alone would miss exactly that case.
	flagged := strings.ToLower(strings.TrimSpace(front["wide_reach_decision"])) == "pending"
	block := hasDecisionHeading(body)

	titles, err := titleOccurrences(ctx, taskName, root)
	if err != nil {
		return Result{Status: StatusUnresolvable, Task: &task, Reason: err.Error()}
	}
	titleUnique := titles == 1

	records, err := decisionFiles(ctx, root)
	if err != nil {
		return Result{Status: StatusUnresolvable, Task: &task, Reason: err.Error()}
	}
	type candidate struct {
		path  string
		front map[string]string
		text  string
	}
	var candidates []candidate
	unreadable := 0
	for _, recordPath := range records {
		recordText, readErr := os.ReadFile(recordPath) // #nosec G304 -- the path comes from the vault walk.
		if readErr != nil {
			// A record we cannot read might be the accepted one. Skipping it would report
			// `none`/`pending` on incomplete evidence — the fail-open this package closes.
			unreadable++
			continue
		}
		recordFront, _ := SplitFrontmatter(string(recordText))
		if !recordMatches(recordFront, taskName, taskID, titleUnique) {
			continue
		}
		candidates = append(candidates, candidate{path: recordPath, front: recordFront, text: string(recordText)})
	}
	if unreadable > 0 {
		return Result{Status: StatusUnresolvable, Task: &task,
			Reason: fmt.Sprintf("%d decision record(s) unreadable", unreadable)}
	}

	if required != "" {
		var named []candidate
		for _, c := range candidates {
			if strings.TrimSuffix(filepath.Base(c.path), ".md") == required {
				named = append(named, c)
			}
		}
		if len(named) == 0 {
			rec := required
			return Result{Status: StatusUnresolvable, Task: &task, Record: &rec,
				Reason: fmt.Sprintf("required_decision %s names no existing record", pyRepr(required))}
		}
		// The named record is the ONLY one that can mark this task accepted; an unrelated
		// acked record must not satisfy the gate.
		candidates = named
	}

	if len(candidates) == 0 {
		if flagged || block {
			return Result{Status: StatusPending, Task: &task,
				Reason: "task carries a decision mark with no record"}
		}
		return Result{Status: StatusNone, Task: &task}
	}

	// A record counts as accepted only when acked_revision matches the current body hash.
	// `reviewed: true` alone is not evidence: a hand edit writes it too.
	for _, c := range candidates {
		acked := strings.TrimSpace(c.front["acked_revision"])
		if acked != "" && acked == BodyHash(c.text) {
			rec := c.path
			return Result{Status: StatusAccepted, Task: &task, Record: &rec}
		}
	}

	rec := candidates[0].path
	return Result{Status: StatusPending, Task: &task, Record: &rec,
		Reason: "record present but no matching acked_revision"}
}

// ResolveForSession resolves the decision state for the task owned by sessionID — the
// post path's entry point, with the no-task / scan-failed split the close path does not
// need.
func ResolveForSession(ctx context.Context, sessionID, root string) Result {
	root = Root(root)
	path, err := findTaskBySession(ctx, sessionID, root)
	if err != nil {
		// A machine with no vault root at all has no tasks — that is `no-task`, not a
		// failed scan. Only a root that exists but cannot be read is `scan-failed`.
		// Without this split the gate refuses every card on any host without
		// ~/Documents/Obsidian (CI, a fresh box), the fleet-wide outage in another costume.
		if info, statErr := os.Stat(root); statErr != nil || !info.IsDir() {
			reason := fmt.Sprintf("no vault root at %s", root)
			return Result{Status: StatusNoTask, Reason: reason}
		}
		return Result{Status: StatusScanFailed, Reason: err.Error()}
	}
	if path == "" {
		return Result{Status: StatusNoTask, Reason: fmt.Sprintf("no task matches session %s", sessionID)}
	}
	return Resolve(ctx, path, root)
}

// findTaskBySession returns the in-progress task file carrying sessionID, or "".
func findTaskBySession(ctx context.Context, sessionID, root string) (string, error) {
	files, err := taskFiles(ctx, root)
	if err != nil {
		return "", err
	}
	unreadable := 0
	for _, path := range files {
		text, readErr := os.ReadFile(path) // #nosec G304 -- the path comes from the vault walk.
		if readErr != nil {
			// An unreadable task file might be the one this session owns. Skipping it
			// would report `no-task` on incomplete evidence.
			unreadable++
			continue
		}
		front, _ := SplitFrontmatter(string(text))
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
		return "", errors.Errorf(ctx, "%d task file(s) unreadable", unreadable)
	}
	return "", nil
}

// titleOccurrences counts how many tasks across every registered vault carry this title.
func titleOccurrences(ctx context.Context, taskName, root string) (int, error) {
	files, err := taskFiles(ctx, root)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, path := range files {
		if strings.TrimSuffix(filepath.Base(path), ".md") == taskName {
			count++
		}
	}
	return count, nil
}

// decisionHeadingRe is the Python's own `^#\s+Decision\s*$` under MULTILINE. It is a
// regex rather than an exact literal on purpose: `#  Decision` and `#\tDecision` are the
// same mark, and narrowing it to one spelling would resolve them to `none` — the
// fail-open this package exists to close.
var decisionHeadingRe = regexp.MustCompile(`(?m)^#\s+Decision\s*$`)

// hasDecisionHeading reports whether the body carries a `# Decision` heading.
func hasDecisionHeading(body string) bool {
	return decisionHeadingRe.MatchString(body)
}

// pyRepr renders a string the way the Python's `%r` did, so a refusal reads the same.
func pyRepr(value string) string {
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + value + "'"
}

// MarshalJSONLine renders one result the way the Python's `json.dumps` did: keys in the
// record's own order, `", "` and `": "` separators, a null for an absent task or record.
func MarshalJSONLine(result Result) (string, error) {
	quote := func(s string) string {
		data, err := json.Marshal(s)
		if err != nil {
			return `""`
		}
		return string(data)
	}
	nullable := func(s *string) string {
		if s == nil {
			return "null"
		}
		return quote(*s)
	}
	return fmt.Sprintf(`{"status": %s, "task": %s, "record": %s, "reason": %s}`,
		quote(result.Status), nullable(result.Task), nullable(result.Record), quote(result.Reason)), nil
}

// Exit codes, the Python's own: 64 on a usage error, 2 on a refusal, 0 when the state
// allows the caller to proceed.
const (
	// ExitAllowed is `accepted` or `none`.
	ExitAllowed = 0
	// ExitRefused is every status that must block the caller.
	ExitRefused = 2
	// ExitUsage is the wrong verb.
	ExitUsage = 64
)

// Run dispatches the CLI. argv is the argument list after the subcommand name.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	if len(argv) == 0 || argv[0] != "resolve" {
		_, _ = fmt.Fprintln(errOut, "usage: task-decision-resolver.py resolve --task <path>")
		return ExitUsage
	}
	taskPath, root := "", ""
	for i := 1; i < len(argv); i++ {
		switch argv[i] {
		case "--task":
			if i+1 < len(argv) {
				taskPath = argv[i+1]
				i++
			}
		case "--root":
			if i+1 < len(argv) {
				root = argv[i+1]
				i++
			}
		}
	}
	if taskPath == "" {
		_, _ = fmt.Fprintln(errOut, "REFUSED: --task is required")
		return ExitRefused
	}
	result := Resolve(ctx, taskPath, root)
	line, err := MarshalJSONLine(result)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "REFUSED: %v\n", err)
		return ExitRefused
	}
	_, _ = fmt.Fprintln(out, line)
	if result.Status == StatusAccepted || result.Status == StatusNone {
		return ExitAllowed
	}
	return ExitRefused
}
