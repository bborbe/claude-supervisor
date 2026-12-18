// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// Session-stamp rule, fleet-verify check 3 — ported from `scripts/stamp-check.py`.
//
// The rule (`docs/fleet-surface.md` § Session stamps): a session may carry many
// `claude_session_id` stamps, but at most one on an open task, and task creation
// never stamps. A session answers "what am I working on" by resolving its stamp, so
// two open tasks behind one stamp is an ambiguous answer. Many finished tasks behind
// one stamp is history, and it records who did the work, so it is permitted.
//
//	violation  one stamp on 2+ open tasks (exit 1)
//	suspect    one stamp on exactly one open task plus finished ones, where that
//	           open task's metrics_sessions names its workers and the stamp is not
//	           among them (reported, does not fail the run)
//	permitted  every other stamp spanning 2+ files
//
// The field is read from the frontmatter block only, so a stamp quoted in a task's
// body is never mistaken for a declaration.
const (
	// StampCheckTerminal are the statuses that count as finished.
	stampCheckTerminalCompleted = "completed"
	stampCheckTerminalAborted   = "aborted"
)

// StampCheckEntry is one stamp spanning two or more files, exactly as the Python
// `--json` document serializes it. WorkedBy is present only on a suspect.
type StampCheckEntry struct {
	Stamp    string   `json:"stamp"`
	Files    []string `json:"files"`
	Open     []string `json:"open"`
	WorkedBy []string `json:"worked_by,omitempty"`
}

// StampCheckDocument is the `--json` document, in the Python's key order.
type StampCheckDocument struct {
	Files      int               `json:"files"`
	Stamps     int               `json:"stamps"`
	Unstamped  int               `json:"unstamped"`
	Violations []StampCheckEntry `json:"violations"`
	Suspects   []StampCheckEntry `json:"suspects"`
	Permitted  []StampCheckEntry `json:"permitted"`
}

// stampCheckRow is the per-task data the rule reads, projected from one typed row.
type stampCheckRow struct {
	stamp   string
	status  string
	workers map[string]bool
}

// isTerminal reports whether a status counts as finished. No `status:` is not
// closed: it counts as open so a malformed file raises a violation rather than
// hiding one.
func isTerminal(status string) bool {
	return status == stampCheckTerminalCompleted || status == stampCheckTerminalAborted
}

// StampCheckClassifyRows builds the document from the typed task rows vault-api
// serves. Names are the page file stems, in sorted order, so the output matches
// the previous directory scan.
func StampCheckClassifyRows(rows []VaultAPIRow) StampCheckDocument {
	document := StampCheckDocument{
		Violations: []StampCheckEntry{},
		Suspects:   []StampCheckEntry{},
		Permitted:  []StampCheckEntry{},
	}
	projected := make(map[string]stampCheckRow, len(rows))
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSuffix(filepath.Base(row.Path), ".md")
		if name == "" || name == "." {
			name = row.Title
		}
		if name == "" {
			continue
		}
		// One row per page: a duplicate stem must not be counted twice, which
		// would fabricate a two-file stamp out of a single page.
		if _, seen := projected[name]; seen {
			continue
		}
		workers := make(map[string]bool, len(row.MetricsSessions))
		for _, worker := range row.MetricsSessions {
			if trimmed := strings.TrimSpace(worker); trimmed != "" {
				workers[trimmed] = true
			}
		}
		projected[name] = stampCheckRow{
			stamp:   strings.TrimSpace(row.SessionID),
			status:  row.Status,
			workers: workers,
		}
		order = append(order, name)
	}
	sort.Strings(order)
	document.Files = len(projected)

	byStamp := map[string][]string{}
	for _, name := range order {
		stamp := projected[name].stamp
		if stamp == "" {
			document.Unstamped++
			continue
		}
		byStamp[stamp] = append(byStamp[stamp], name)
	}
	document.Stamps = len(byStamp)

	stamps := make([]string, 0, len(byStamp))
	for stamp := range byStamp {
		stamps = append(stamps, stamp)
	}
	sort.Strings(stamps)

	for _, stamp := range stamps {
		names := byStamp[stamp]
		if len(names) < 2 {
			continue
		}
		var opened []string
		for _, name := range names {
			if !isTerminal(projected[name].status) {
				opened = append(opened, name)
			}
		}
		entry := StampCheckEntry{
			Stamp: stamp,
			Files: sortedCopy(names),
			Open:  sortedCopy(opened),
		}
		if len(opened) >= 2 {
			document.Violations = append(document.Violations, entry)
			continue
		}
		if len(opened) == 1 {
			workers := projected[opened[0]].workers
			if len(workers) > 0 && !workers[stamp] {
				entry.WorkedBy = sortedKeys(workers)
				document.Suspects = append(document.Suspects, entry)
				continue
			}
		}
		document.Permitted = append(document.Permitted, entry)
	}
	return document
}

// StampCheckClassify reads the vault's task rows through vault-api and returns
// the document.
func StampCheckClassify(
	ctx context.Context,
	client VaultScopedTaskLister,
	vault string,
) (StampCheckDocument, error) {
	rows, err := client.ListVault(ctx, "task", vault)
	if err != nil {
		return StampCheckDocument{}, err
	}
	return StampCheckClassifyRows(rows), nil
}

// StampCheckVaultForTasksDir resolves the registered vault name whose configured
// tasks directory is tasksDir, from vault-api's vault list.
//
// The vault name is NOT derivable from the directory path: the repo's
// resolve-folders contract documents that a vault's on-disk directory name
// routinely differs from its registered name (`Personal` on disk,
// `private-personal` in config), and a relative path's parent is `.`. So the
// configured path+tasks_dir pair is compared instead, with both sides made
// absolute and symlink-resolved.
func StampCheckVaultForTasksDir(
	ctx context.Context,
	lister VaultLister,
	tasksDir string,
) (string, error) {
	want, err := canonicalStampCheckPath(tasksDir)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve tasks dir %q", tasksDir)
	}
	vaults, err := lister.List(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "read vault list")
	}
	var matches []string
	for _, vault := range vaults {
		if strings.TrimSpace(vault.TasksDir) == "" || strings.TrimSpace(vault.Path) == "" {
			continue
		}
		candidate, err := canonicalStampCheckPath(filepath.Join(vault.Path, vault.TasksDir))
		if err != nil {
			continue
		}
		if candidate == want {
			matches = append(matches, vault.Name)
		}
	}
	switch len(matches) {
	case 0:
		return "", errors.Errorf(ctx, "no configured vault has tasks_dir %q", tasksDir)
	case 1:
		return matches[0], nil
	default:
		sort.Strings(matches)
		return "", errors.Errorf(
			ctx, "tasks_dir %q is ambiguous: %s", tasksDir, strings.Join(matches, ", "),
		)
	}
}

// canonicalStampCheckPath makes path absolute and resolves symlinks.
func canonicalStampCheckPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// sortedCopy returns a sorted copy, never nil, so the JSON reads `[]` as Python's
// empty list does.
func sortedCopy(values []string) []string {
	out := make([]string, len(values))
	copy(out, values)
	sort.Strings(out)
	return out
}

// sortedKeys returns the map's keys, sorted.
func sortedKeys(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// RunStampCheck applies the rule and prints the text report or the `--json`
// document. Exit 0 clean, 1 on any violation, 2 when the vault read fails or
// holds no task row — an unreadable vault must never render as one with no
// violations.
func RunStampCheck(
	ctx context.Context,
	client VaultScopedTaskLister,
	vaultForTasksDir func(context.Context, string) (string, error),
	tasksDir string,
	asJSON bool,
	out, errOut io.Writer,
) int {
	info, statErr := os.Stat(tasksDir)
	if statErr != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "stamp-check: %s is not a directory — refusing to report it clean\n", tasksDir)
		return 2
	}
	if vaultForTasksDir == nil {
		fmt.Fprintf(errOut, "stamp-check: %s unreadable (no vault resolver) — refusing to report it clean\n", tasksDir)
		return 2
	}
	vault, err := vaultForTasksDir(ctx, tasksDir)
	if err != nil {
		fmt.Fprintf(errOut, "stamp-check: %s unreadable (%v) — refusing to report it clean\n", tasksDir, err)
		return 2
	}
	document, err := StampCheckClassify(ctx, client, vault)
	if err != nil {
		fmt.Fprintf(errOut, "stamp-check: %s unreadable (%v) — refusing to report it clean\n", tasksDir, err)
		return 2
	}
	if document.Files == 0 {
		fmt.Fprintf(errOut, "stamp-check: no task files under %s — refusing to report it clean\n", tasksDir)
		return 2
	}

	if asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(document); err != nil {
			return 2
		}
		return stampCheckExitCode(document)
	}

	fmt.Fprintf(out, "stamp-check — %d files · %d stamps · %d unstamped · %d violating · %d suspect · %d permitted multi-file\n",
		document.Files, document.Stamps, document.Unstamped,
		len(document.Violations), len(document.Suspects), len(document.Permitted))
	for _, violation := range document.Violations {
		fmt.Fprintf(out, "  ❌ %s — %d open tasks: %s\n",
			violation.Stamp, len(violation.Open), strings.Join(violation.Open, "; "))
	}
	for _, suspect := range document.Suspects {
		workers := make([]string, 0, len(suspect.WorkedBy))
		for _, worker := range suspect.WorkedBy {
			workers = append(workers, stampCheckShortID(worker, 8))
		}
		fmt.Fprintf(out, "  ⚠️  %s — on open task %s, which was worked by %s\n",
			suspect.Stamp, PyRepr(suspect.Open[0]), strings.Join(workers, ", "))
	}
	return stampCheckExitCode(document)
}

// stampCheckExitCode is 1 when any stamp violates the rule, else 0.
func stampCheckExitCode(document StampCheckDocument) int {
	if len(document.Violations) > 0 {
		return 1
	}
	return 0
}

// stampCheckShortID returns at most n runes of text — Python's `w[:8]`. It is
// deliberately not `truncateRunes`, which marks a cut with an ellipsis.
func stampCheckShortID(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n])
}
