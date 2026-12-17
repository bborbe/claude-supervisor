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
// ⚠️ **Every page read goes through vault-api.** Task rows, the task body and the decision
// record pages arrive through the VaultAPIClient seam, so no frontmatter is parsed here.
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
	"io"
	"os"
	"path/filepath"
	"regexp"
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

// Result is one resolution. The field order is the Python's, because the CLI prints the
// record and a reordered object reads as a different shape to anything parsing it.
type Result struct {
	Status string  `json:"status"`
	Task   *string `json:"task"`
	Record *string `json:"record"`
	Reason string  `json:"reason"`
}

// VaultAPIClient is the vault-api surface the resolver reads through.
//
// Declared here rather than imported from pkg so the resolver depends on exactly the
// three reads it makes, and a fake can serve them without a server. root is the vault
// root the resolver was given; an adapter scopes its reads to the vaults rooted under
// it — the same population the old directory walk saw.
//
// The fake in decisionresolve_test.go is hand-written, matching the repo's convention
// (no counterfeiter tooling in go.mod or the Makefile); there is deliberately no
// //counterfeiter:generate directive.
type VaultAPIClient interface {
	// TaskRows returns every task row across the vaults under root.
	TaskRows(ctx context.Context, root string) ([]TaskRow, error)
	// TaskBody returns the body of the task page carrying id in vault.
	TaskBody(ctx context.Context, id, vault string) (string, error)
	// Decisions returns every decision record across the vaults under root.
	Decisions(ctx context.Context, root string) ([]DecisionRecord, error)
}

// TaskRow is the subset of a vault-api task row the resolver reads.
type TaskRow struct {
	ID    string
	Title string
	// Path is the vault-relative page path, e.g. `25 Tasks/Foo.md`.
	Path              string
	Vault             string
	Status            string
	SessionID         string
	TaskIdentifier    string
	RequiredDecision  string
	WideReachDecision string
}

// DecisionRecord is one `40 Decisions` record as vault-api serves it: the two record
// fields the resolver joins on plus the byte-exact body the ack binds to.
type DecisionRecord struct {
	Name          string
	RelatedTask   string
	AckedRevision string
	Body          string
}

// BodyHash is sha256 of the body vault-api serves for a record page — the text after
// the closing frontmatter fence, trailing whitespace stripped. Frontmatter edits do not
// change it; a body edit does — the ack binds to the decision text the operator actually
// read.
func BodyHash(body string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(body, " \t\r\n")))
	return hex.EncodeToString(sum[:])
}

// Root resolves the vault root, honouring the default when the caller names none.
func Root(root string) string {
	if root != "" {
		return filepath.Clean(root)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, strings.TrimPrefix(defaultRoot, "~/"))
}

// recordMatches decides whether a record belongs to this task. The join is the task's
// `task_identifier` UUID, never its title: a title scan misses when the record spells it
// differently and matches the wrong task when two vaults hold the same name.
func recordMatches(relatedTask, taskName, taskID string, titleUnique bool) bool {
	related := strings.TrimSpace(relatedTask)
	if related == "" {
		return false
	}
	if taskID != "" && strings.Contains(related, taskID) {
		return true
	}
	return titleUnique && related == "[["+taskName+"]]"
}

// taskRowForPath finds the row for a filesystem task path: `<root>/<vault>/<row.Path>`.
// The vault directory name is the vault name in every configured layout.
func taskRowForPath(rows []TaskRow, taskPath, root string) (TaskRow, bool) {
	rel, err := filepath.Rel(root, taskPath)
	if err != nil {
		return TaskRow{}, false
	}
	vault, path, found := strings.Cut(filepath.ToSlash(rel), "/")
	if !found {
		return TaskRow{}, false
	}
	for _, row := range rows {
		if row.Vault == vault && row.Path == path {
			return row, true
		}
	}
	return TaskRow{}, false
}

// unresolvable is the refusal result every failed read returns: the caller treats
// it as refuse, so an error never reads as an allow.
func unresolvable(task, reason string) Result {
	return Result{Status: StatusUnresolvable, Task: &task, Reason: reason}
}

// candidate is one record that joined this task, with the name the required_decision
// filter matches and the record itself.
type candidate struct {
	name   string
	record DecisionRecord
}

// candidatesFor returns the records whose related_task joins this task.
func candidatesFor(
	records []DecisionRecord,
	taskName, taskID string,
	titleUnique bool,
) []candidate {
	var out []candidate
	for _, record := range records {
		if !recordMatches(record.RelatedTask, taskName, taskID, titleUnique) {
			continue
		}
		out = append(out, candidate{name: record.Name, record: record})
	}
	return out
}

// namedCandidates keeps the records carrying the required name.
func namedCandidates(candidates []candidate, required string) []candidate {
	var named []candidate
	for _, c := range candidates {
		if c.name == required {
			named = append(named, c)
		}
	}
	return named
}

// acceptedRecord returns the first candidate whose acked_revision matches its body's
// hash. A record counts as accepted only when the two match: `reviewed: true` alone is
// not evidence, a hand edit writes it too.
func acceptedRecord(candidates []candidate) (string, bool) {
	for _, c := range candidates {
		acked := strings.TrimSpace(c.record.AckedRevision)
		if acked != "" && acked == BodyHash(c.record.Body) {
			return c.name, true
		}
	}
	return "", false
}

// flagged reports whether the task carries the wide_reach_decision pending mark.
func flagged(row TaskRow) bool {
	return strings.ToLower(strings.TrimSpace(row.WideReachDecision)) == "pending"
}

// Resolve resolves the decision state for one task file.
func Resolve(ctx context.Context, client VaultAPIClient, taskPath, root string) Result {
	root = Root(root)
	task := taskPath

	rows, err := client.TaskRows(ctx, root)
	if err != nil {
		return unresolvable(task, fmt.Sprintf("cannot read task: %v", err))
	}
	row, ok := taskRowForPath(rows, taskPath, root)
	if !ok {
		return unresolvable(task, fmt.Sprintf("cannot read task: no task row for %s", taskPath))
	}
	body, err := client.TaskBody(ctx, row.ID, row.Vault)
	if err != nil {
		return unresolvable(task, fmt.Sprintf("cannot read task: %v", err))
	}
	taskName := strings.TrimSuffix(filepath.Base(taskPath), ".md")
	titleUnique := titleOccurrences(rows, taskName) == 1

	records, err := client.Decisions(ctx, root)
	if err != nil {
		return unresolvable(task, err.Error())
	}
	candidates := candidatesFor(records, taskName, strings.TrimSpace(row.TaskIdentifier), titleUnique)

	if required := strings.TrimSpace(row.RequiredDecision); required != "" {
		named := namedCandidates(candidates, required)
		if len(named) == 0 {
			return Result{Status: StatusUnresolvable, Task: &task, Record: &required,
				Reason: fmt.Sprintf("required_decision %s names no existing record", pyRepr(required))}
		}
		// The named record is the ONLY one that can mark this task accepted; an unrelated
		// acked record must not satisfy the gate.
		candidates = named
	}

	if len(candidates) == 0 {
		// The other two marks the criterion names. A task carrying either waits on a
		// decision even when no record exists yet — the incident this gate targets had no
		// record at all, so reading records alone would miss exactly that case.
		if flagged(row) || hasDecisionHeading(body) {
			return Result{Status: StatusPending, Task: &task,
				Reason: "task carries a decision mark with no record"}
		}
		return Result{Status: StatusNone, Task: &task}
	}

	if rec, ok := acceptedRecord(candidates); ok {
		return Result{Status: StatusAccepted, Task: &task, Record: &rec}
	}

	rec := candidates[0].name
	return Result{Status: StatusPending, Task: &task, Record: &rec,
		Reason: "record present but no matching acked_revision"}
}

// ResolveForSession resolves the decision state for the task owned by sessionID — the
// post path's entry point, with the no-task / scan-failed split the close path does not
// need.
func ResolveForSession(ctx context.Context, client VaultAPIClient, sessionID, root string) Result {
	root = Root(root)
	path, err := findTaskBySession(ctx, client, sessionID, root)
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
	return Resolve(ctx, client, path, root)
}

// findTaskBySession returns the in-progress task file carrying sessionID, or "".
//
// ⚠️ vault-api normalises the legacy `todo` status to `next`, so the row check accepts
// both `in_progress` and `next` — the canonical spelling of the Python's `in_progress` /
// `todo` pair.
func findTaskBySession(
	ctx context.Context,
	client VaultAPIClient,
	sessionID, root string,
) (string, error) {
	rows, err := client.TaskRows(ctx, root)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if row.SessionID != sessionID {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(row.Status))
		if status != "in_progress" && status != "next" {
			continue
		}
		return filepath.Join(root, row.Vault, filepath.FromSlash(row.Path)), nil
	}
	return "", nil
}

// titleOccurrences counts how many task rows carry this title.
//
// The count is over the vault-api rows — the configured vaults rooted under the
// resolver's root — where the old directory walk counted every directory under the
// root, including unregistered copies (a parked-handoff tree, for example). A title
// duplicated only in such a directory is now unique, so a record linked by
// `[[title]]` matches it.
func titleOccurrences(rows []TaskRow, taskName string) int {
	count := 0
	for _, row := range rows {
		if row.Title == taskName {
			count++
		}
	}
	return count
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
func Run(ctx context.Context, client VaultAPIClient, argv []string, out, errOut io.Writer) int {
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
	result := Resolve(ctx, client, taskPath, root)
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
