// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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

// The three readers, each anchored to a line start. `[ \t]*`, never `\s*`: `\s`
// crosses the newline after an empty `claude_session_id:` and returns the next line
// as the value.
var (
	stampCheckStamp  = regexp.MustCompile(`(?m)^claude_session_id:[ \t]*['"]?([^'"\n]*?)['"]?[ \t]*$`)
	stampCheckStatus = regexp.MustCompile(`(?m)^status:[ \t]*['"]?([A-Za-z_]+)`)
	stampCheckWorker = regexp.MustCompile(`(?m)^[ \t]*-?[ \t]*session_id:[ \t]*['"]?([0-9a-f-]{8,})`)
	stampCheckWorked = regexp.MustCompile(`(?m)^metrics_sessions:[ \t]*\n((?:[ \t].*\n?)*)`)
)

// StampCheckFrontmatter returns the block between the first two `---` lines, empty
// when there is none.
func StampCheckFrontmatter(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for index, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			return strings.Join(lines[1:index+1], "\n")
		}
	}
	return ""
}

// stampOf returns the stamp, or "" for an absent or empty field.
func stampOf(frontmatter string) string {
	match := stampCheckStamp.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// statusOf returns the page's status, or "" when it declares none.
func statusOf(frontmatter string) string {
	match := stampCheckStatus.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return match[1]
}

// workedBy returns the session ids listed under `metrics_sessions`.
func workedBy(frontmatter string) map[string]bool {
	out := map[string]bool{}
	match := stampCheckWorked.FindStringSubmatch(frontmatter + "\n")
	if match == nil {
		return out
	}
	for _, worker := range stampCheckWorker.FindAllStringSubmatch(match[1], -1) {
		out[worker[1]] = true
	}
	return out
}

// isTerminal reports whether a status counts as finished. No `status:` is not
// closed: it counts as open so a malformed file raises a violation rather than
// hiding one.
func isTerminal(status string) bool {
	return status == stampCheckTerminalCompleted || status == stampCheckTerminalAborted
}

// StampCheckClassify reads every `*.md` under tasksDir and returns the document.
func StampCheckClassify(tasksDir string) StampCheckDocument {
	document := StampCheckDocument{
		Violations: []StampCheckEntry{},
		Suspects:   []StampCheckEntry{},
		Permitted:  []StampCheckEntry{},
	}
	paths, _ := filepath.Glob(filepath.Join(tasksDir, "*.md"))
	sort.Strings(paths)

	files := map[string]string{}
	var order []string
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(path), ".md")
		files[name] = StampCheckFrontmatter(string(body))
		order = append(order, name)
	}
	document.Files = len(files)

	byStamp := map[string][]string{}
	for _, name := range order {
		stamp := stampOf(files[name])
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
			if !isTerminal(statusOf(files[name])) {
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
			workers := workedBy(files[opened[0]])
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
// document. Exit 0 clean, 1 on any violation, 2 when the directory is missing or
// holds no task file — an unreadable vault must never render as one with no
// violations.
func RunStampCheck(tasksDir string, asJSON bool, out, errOut io.Writer) int {
	info, err := os.Stat(tasksDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "stamp-check: %s is not a directory — refusing to report it clean\n", tasksDir)
		return 2
	}
	document := StampCheckClassify(tasksDir)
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
