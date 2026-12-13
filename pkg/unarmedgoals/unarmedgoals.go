// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package unarmedgoals answers the reverse-index question the sweep cannot: which goals do
// LIVE sessions anchor on, while no manager was ever armed for them.
//
// The sweep classifies live sessions, so it sees what a session is doing but not what it is
// missing. This walks the other direction — live sessions → non-terminal tasks → the tasks'
// `goals:` → each goal's manager state — and reports a goal only when it has BOTH a live
// session and no manager record under either the prefixed or the pre-split name. A goal
// with no live session is never reported (there are hundreds of goals and only a handful
// carry live sessions); a goal with a record is never reported either, because a lapsed or
// stood-down manager is `manager-liveness`'s own STALE / STOPPED class.
//
// Two contracts are load-bearing and are why this is a port rather than a rewrite:
//
//   - **A failed read is `unknown`, never `0`.** An unreadable session registry prints
//     `unarmed goals: unknown` and exits non-zero, because "no unarmed goals" and "I could
//     not ask" must not render the same.
//   - **Frontmatter only.** Task bodies quote these keys in prose, so a whole-file scan
//     reads a task as goal-bearing on the strength of a sentence.
package unarmedgoals

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
)

// LiveStatuses are the non-terminal scheduling states. A completed, aborted, on-hold or
// backlogged task is not a live session's work whatever its recorded session id says.
var LiveStatuses = map[string]bool{
	"next":        true,
	"todo":        true,
	"in_progress": true,
	"":            true,
}

// LiveRecord is one row of `liveness-oracle.py --list --json`. Only these two fields are
// read: `alive` defaults to true when absent, exactly as the Python's `r.get("alive", True)`.
type LiveRecord struct {
	SessionID string `json:"sessionId"`
	Alive     *bool  `json:"alive"`
}

// Row is one unarmed goal with the tasks that anchor on it and their live sessions.
type Row struct {
	Goal     string   `json:"goal"`
	Tasks    []string `json:"tasks"`
	Sessions []string `json:"sessions"`
}

// NoSubject is a live task carrying neither `goals:` nor `topics:` — no manager subject is
// derivable, and the subject-resolution rule forbids inventing one from `themes:`. It is
// reported rather than dropped, which is what a silent skip would do.
type NoSubject struct {
	Task     string   `json:"task"`
	Sessions []string `json:"sessions"`
}

// Report is the `--json` payload. The field order is the Python dict's insertion order and
// is load-bearing: the parity fixture compares bytes.
type Report struct {
	UnarmedGoals []Row       `json:"unarmed_goals"`
	NoSubject    []NoSubject `json:"no_subject"`
	Count        int         `json:"count"`
}

// Deps are the two instruments the report rests on. Both return ok=false for "I could not
// ask", which is a third state and never an empty answer.
type Deps struct {
	// ReadLive returns the live session records, or ok=false when the liveness read failed.
	ReadLive func(registryDir, heartbeatDir string) ([]LiveRecord, bool)
	// State returns `manager-liveness --state`'s verdict for one goal, or ok=false when
	// the subject resolves no page and no record (a dangling `goals:` link is not a
	// manager gap).
	State func(goal, vault string) (string, bool)
}

// frontmatterPattern matches the frontmatter block, and only at the very start of the file.
var frontmatterPattern = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// crlfPattern normalises the universal newlines a Python text-mode read performs. Without
// it a CRLF task page reads as "no frontmatter" — the same trap `sessionids` carries.
var crlfPattern = regexp.MustCompile(`\r\n`)

// normaliseNewlines mirrors Python's text-mode read: CRLF becomes LF before the regex runs.
func normaliseNewlines(text string) string {
	return crlfPattern.ReplaceAllString(text, "\n")
}

// Frontmatter returns the frontmatter block, or "" when the file has none.
func Frontmatter(text string) string {
	match := frontmatterPattern.FindStringSubmatch(normaliseNewlines(text))
	if match == nil {
		return ""
	}
	return match[1]
}

// Field returns the first value of a scalar frontmatter key, or ok=false.
func Field(block, key string) (string, bool) {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
	match := pattern.FindStringSubmatch(block)
	if match == nil {
		return "", false
	}
	return trimQuotes(strings.TrimSpace(match[1])), true
}

// trimQuotes mirrors the Python's `.strip('"').strip("'")`.
func trimQuotes(value string) string {
	return strings.Trim(strings.Trim(value, `"`), "'")
}

// ListField returns the items of a YAML block list under `key`, or an empty slice.
func ListField(block, key string) []string {
	header := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	item := regexp.MustCompile(`^\s+-\s+(.*)$`)
	out := []string{}
	collecting := false
	for _, line := range strings.Split(block, "\n") {
		if header.MatchString(line) {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if match := item.FindStringSubmatch(line); match != nil {
			out = append(out, trimQuotes(strings.TrimSpace(match[1])))
			continue
		}
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
			break
		}
	}
	return out
}

// Links turns `[[Name]]` into `Name` for each item, leaving bare names alone.
func Links(items []string) []string {
	pattern := regexp.MustCompile(`^\[\[(.+?)\]\]$`)
	out := make([]string, 0, len(items))
	for _, item := range items {
		stripped := strings.TrimSpace(item)
		if match := pattern.FindStringSubmatch(stripped); match != nil {
			out = append(out, match[1])
			continue
		}
		out = append(out, stripped)
	}
	return out
}

// SessionIDs returns every session id the task records: `claude_session_id` plus each
// `metrics_sessions` entry, all lowercased and de-duplicated.
func SessionIDs(block string) map[string]bool {
	ids := map[string]bool{}
	if primary, ok := Field(block, "claude_session_id"); ok && primary != "" {
		ids[strings.ToLower(primary)] = true
	}
	header := regexp.MustCompile(`^metrics_sessions:\s*$`)
	entry := regexp.MustCompile(`\bsession_id:\s*(\S+)`)
	collecting := false
	for _, line := range strings.Split(block, "\n") {
		if header.MatchString(line) {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
			break
		}
		if match := entry.FindStringSubmatch(line); match != nil {
			ids[strings.ToLower(trimQuotes(strings.TrimSpace(match[1])))] = true
		}
	}
	delete(ids, "")
	return ids
}

// liveIDs is the set of session ids that are actually alive. `alive` defaults to true when
// the record omits it, which is the Python's `r.get("alive", True)`.
func liveIDs(live []LiveRecord) map[string]bool {
	ids := map[string]bool{}
	for _, record := range live {
		if record.Alive != nil && !*record.Alive {
			continue
		}
		ids[strings.ToLower(record.SessionID)] = true
	}
	return ids
}

// Collect walks the task directory and returns the rows. `live` is never nil here — the
// caller refuses before this runs, so an unreadable registry can never reach the point where
// it looks like an empty fleet.
func Collect(
	tasksDir string,
	live []LiveRecord,
	state func(goal, vault string) (string, bool),
	vault string,
) ([]Row, []NoSubject, error) {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, nil, err
	}
	alive := liveIDs(live)
	type accumulator struct {
		tasks    []string
		sessions map[string]bool
	}
	goals := map[string]*accumulator{}
	noSubject := []NoSubject{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(tasksDir, name))
		if readErr != nil {
			continue
		}
		block := Frontmatter(string(body))
		if block == "" {
			continue
		}
		status, _ := Field(block, "status")
		if !LiveStatuses[status] {
			continue
		}
		owning := []string{}
		for id := range SessionIDs(block) {
			if alive[id] {
				owning = append(owning, id)
			}
		}
		if len(owning) == 0 {
			continue // no live session on this task
		}
		sort.Strings(owning)
		taskName := strings.TrimSuffix(name, ".md")
		named := Links(ListField(block, "goals"))
		topics := Links(ListField(block, "topics"))
		if len(named) > 0 {
			for _, goal := range named {
				row, ok := goals[goal]
				if !ok {
					row = &accumulator{sessions: map[string]bool{}}
					goals[goal] = row
				}
				row.tasks = append(row.tasks, taskName)
				for _, id := range owning {
					row.sessions[id] = true
				}
			}
			continue
		}
		if len(topics) == 0 {
			noSubject = append(noSubject, NoSubject{Task: taskName, Sessions: owning})
		}
	}

	unarmed := []Row{}
	goalNames := make([]string, 0, len(goals))
	for goal := range goals {
		goalNames = append(goalNames, goal)
	}
	sort.Strings(goalNames)
	for _, goal := range goalNames {
		verdict, ok := state(goal, vault)
		if !ok || verdict != "UNARMED" {
			continue
		}
		row := goals[goal]
		tasks := append([]string{}, row.tasks...)
		sort.Strings(tasks)
		sessions := make([]string, 0, len(row.sessions))
		for id := range row.sessions {
			sessions = append(sessions, id)
		}
		sort.Strings(sessions)
		unarmed = append(unarmed, Row{Goal: goal, Tasks: tasks, Sessions: sessions})
	}
	sort.Slice(noSubject, func(i, j int) bool { return noSubject[i].Task < noSubject[j].Task })
	return unarmed, noSubject, nil
}

// Render is the round's line, plus the rows beneath it. The wording is the Python's, byte
// for byte: `commands/steps/*` parse this text.
func Render(unarmed []Row, noSubject []NoSubject) string {
	total := len(unarmed) + len(noSubject)
	if total == 0 {
		return "unarmed goals: 0"
	}
	parts := []string{}
	if len(unarmed) > 0 {
		head := unarmed[0]
		parts = append(parts, fmt.Sprintf(
			"%d unarmed goal%s · %s (%d session%s)",
			len(unarmed), plural(len(unarmed)),
			head.Goal, len(head.Sessions), plural(len(head.Sessions)),
		))
	}
	if len(noSubject) > 0 {
		parts = append(parts, fmt.Sprintf("%d no-subject task%s",
			len(noSubject), plural(len(noSubject))))
	}
	lines := []string{"unarmed goals: " + strings.Join(parts, " · ")}
	for _, row := range unarmed {
		lines = append(lines, fmt.Sprintf(
			"    · %s — %d live session%s — no manager record under either name",
			row.Goal, len(row.Sessions), plural(len(row.Sessions)),
		))
	}
	for _, row := range noSubject {
		lines = append(lines, fmt.Sprintf(
			"    · NO-SUBJECT — %s — %d live session%s — carries neither goals: nor topics:",
			row.Task, len(row.Sessions), plural(len(row.Sessions)),
		))
	}
	return strings.Join(lines, "\n")
}

// plural is the Python's `"" if n == 1 else "s"`.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// args are the parsed flags.
type args struct {
	vault        string
	tasksDir     string
	registryDir  string
	heartbeatDir string
	json         bool
}

// Run is `unarmed-goals --vault V --tasks-dir D [--registry-dir D] [--heartbeat-dir D]
// [--json]`. The exit codes are the Python's: 1 for a missing tasks dir, 2 for an
// unreadable registry, 0 otherwise.
func Run(argv []string, out, errOut io.Writer, deps Deps) int {
	parsed := &args{}
	for index := 0; index < len(argv); index++ {
		switch argv[index] {
		case "--vault":
			parsed.vault = nextValue(argv, &index)
		case "--tasks-dir":
			parsed.tasksDir = nextValue(argv, &index)
		case "--registry-dir":
			parsed.registryDir = nextValue(argv, &index)
		case "--heartbeat-dir":
			parsed.heartbeatDir = nextValue(argv, &index)
		case "--json":
			parsed.json = true
		default:
			fmt.Fprintf(errOut, "unrecognized arguments: %s\n", argv[index])
			return 2
		}
	}
	if parsed.tasksDir == "" {
		fmt.Fprintln(errOut, "the following arguments are required: --tasks-dir")
		return 2
	}
	if parsed.vault == "" {
		fmt.Fprintln(errOut, "the following arguments are required: --vault")
		return 2
	}
	if info, statErr := os.Stat(parsed.tasksDir); statErr != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "❌ tasks dir not found: %s\n", parsed.tasksDir)
		return 1
	}

	live, ok := deps.ReadLive(parsed.registryDir, parsed.heartbeatDir)
	if !ok {
		// The third state. Never `0` — an unreadable registry and an empty fleet must not
		// render the same, because only one of them is a fact about the fleet.
		fmt.Fprintln(out, "unarmed goals: unknown")
		fmt.Fprintln(errOut, "⚠️ session registry unreadable — cannot tell which goals carry "+
			"live sessions; this is not a count of 0")
		return 2
	}

	unarmed, noSubject, err := Collect(parsed.tasksDir, live, deps.State, parsed.vault)
	if err != nil {
		fmt.Fprintf(errOut, "❌ %v\n", err)
		return 1
	}

	if parsed.json {
		payload := Report{
			UnarmedGoals: unarmed,
			NoSubject:    noSubject,
			Count:        len(unarmed) + len(noSubject),
		}
		encoded, encodeErr := encodeJSON(payload)
		if encodeErr != nil {
			fmt.Fprintf(errOut, "❌ %v\n", encodeErr)
			return 1
		}
		fmt.Fprintln(out, string(encoded))
		return 0
	}

	fmt.Fprintln(out, Render(unarmed, noSubject))
	return 0
}

// encodeJSON renders the report the way the Python's `json.dump(..., indent=2)` does.
//
// ⚠️ Two divergences from Go's default were measured on this repo's own payloads: Python's
// `json.dumps` escapes neither `<`/`>`/`&` (Go's default does) nor leaves non-ASCII bare
// (Python escapes it to `\uXXXX`, Go does not). A goal name carrying an em dash or an
// umlaut is ordinary in these vaults, and the fixture compares bytes.
func encodeJSON(payload any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return escapeNonASCII(bytes.TrimRight(buffer.Bytes(), "\n")), nil
}

// escapeNonASCII renders every rune outside ASCII as `\uXXXX`, which is what Python's
// `json.dumps` does by default (`ensure_ascii=True`). A rune above the BMP becomes a
// surrogate pair, matching Python.
func escapeNonASCII(encoded []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(encoded))
	ascii := true
	for _, b := range encoded {
		if b >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return encoded
	}
	for _, r := range string(encoded) {
		switch {
		case r < 0x80:
			out.WriteByte(byte(r))
		case r > 0xFFFF:
			high, low := utf16.EncodeRune(r)
			writeUnicodeEscape(&out, high)
			writeUnicodeEscape(&out, low)
		default:
			writeUnicodeEscape(&out, r)
		}
	}
	return out.Bytes()
}

// writeUnicodeEscape writes one `\uXXXX` escape.
func writeUnicodeEscape(out *bytes.Buffer, r rune) {
	fmt.Fprintf(out, `\u%04x`, r)
}

// nextValue consumes the value after a flag.
func nextValue(argv []string, index *int) string {
	*index++
	if *index < len(argv) {
		return argv[*index]
	}
	return ""
}
