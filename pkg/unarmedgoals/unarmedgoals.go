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
//     reads a task as goal-bearing on the strength of a sentence. The rows come from
//     vault-api, which serves the parsed frontmatter fields.
package unarmedgoals

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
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
	// VaultAPI reads the task rows. nil uses the local vault-api index.
	VaultAPI VaultAPI
	// Vaults resolves --vault to its configured vault. nil uses the local vault-api
	// index's vault list.
	Vaults pkg.VaultLister
}

// VaultAPI is the vault-api surface the report reads task rows through: one vault's
// task rows. HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListVault(ctx context.Context, kind, vault string) ([]pkg.VaultAPIRow, error)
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

// sessionIDsFromRow returns every session id the task row records:
// `claude_session_id` plus each `metrics_sessions` entry, all lowercased and
// de-duplicated.
func sessionIDsFromRow(row pkg.VaultAPIRow) map[string]bool {
	ids := map[string]bool{}
	add := func(value string) {
		value = strings.ToLower(strings.Trim(strings.TrimSpace(value), `'"`))
		if value != "" {
			ids[value] = true
		}
	}
	add(row.SessionID)
	for _, id := range row.MetricsSessions {
		add(id)
	}
	return ids
}

// taskNameFromRow is the page's filename without `.md`, falling back to the
// row's title when the index serves no path — the same rule the other
// row-keyed readers use.
func taskNameFromRow(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		return strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md")
	}
	return row.Title
}

// rowsUnderDir returns the rows whose page sits directly in tasksDir, scoped
// relative to the vault root. The vault-api list serves the whole vault, while
// --tasks-dir names the one directory the report reads — the same non-recursive
// set the old os.ReadDir scan returned.
func rowsUnderDir(
	ctx context.Context,
	rows []pkg.VaultAPIRow,
	vaultPath, tasksDir string,
) ([]pkg.VaultAPIRow, error) {
	rel, err := filepath.Rel(resolvedPath(vaultPath), resolvedPath(tasksDir))
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return nil, errors.Errorf(
			ctx, "--tasks-dir %s is not inside --vault %s", tasksDir, vaultPath,
		)
	}
	dir := filepath.ToSlash(filepath.Clean(rel))
	out := make([]pkg.VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		// A row with no path cannot be placed in a directory; it is kept so
		// taskNameFromRow's title fallback can name it.
		if row.Path == "" {
			out = append(out, row)
			continue
		}
		path := strings.TrimPrefix(row.Path, "/")
		if filepath.ToSlash(filepath.Dir(filepath.FromSlash(path))) == dir {
			out = append(out, row)
		}
	}
	return out, nil
}

// resolvedPath returns the absolute, symlink-resolved form of path so relative,
// mixed or symlinked spellings of the same directory compare equal. A path whose
// leaf does not exist resolves its nearest existing ancestor and re-appends the
// remaining segments.
func resolvedPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		return resolved
	}
	rest := ""
	current := abs
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
		if resolved, resolveErr := filepath.EvalSymlinks(current); resolveErr == nil {
			return filepath.Join(resolved, rest)
		}
	}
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

// Collect builds the report rows from the task rows vault-api serves. `live` is never
// nil here — the caller refuses before this runs, so an unreadable registry can never
// reach the point where it looks like an empty fleet.
func Collect(
	rows []pkg.VaultAPIRow,
	live []LiveRecord,
	state func(goal, vault string) (string, bool),
	vault string,
) ([]Row, []NoSubject) {
	alive := liveIDs(live)
	type accumulator struct {
		tasks    []string
		sessions map[string]bool
	}
	goals := map[string]*accumulator{}
	noSubject := []NoSubject{}
	for _, row := range rows {
		status := strings.TrimSpace(row.Status)
		if !LiveStatuses[status] {
			continue
		}
		owning := []string{}
		for id := range sessionIDsFromRow(row) {
			if alive[id] {
				owning = append(owning, id)
			}
		}
		if len(owning) == 0 {
			continue // no live session on this task
		}
		sort.Strings(owning)
		taskName := taskNameFromRow(row)
		if taskName == "" {
			continue
		}
		named := Links(row.Goals)
		topics := Links(row.Topics)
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
	return unarmed, noSubject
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
// unreadable registry, an unresolvable vault or a vault-api failure, 0 otherwise.
func Run(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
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

	var httpClient pkg.HTTPVaultAPIClient
	if deps.VaultAPI == nil || deps.Vaults == nil {
		httpClient = pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	}
	client := deps.VaultAPI
	if client == nil {
		client = httpClient
	}
	lister := deps.Vaults
	if lister == nil {
		lister = pkg.NewVaultAPILister(httpClient)
	}
	vaultConfig, vaultErr := pkg.VaultForPath(ctx, lister, parsed.vault)
	if vaultErr != nil {
		fmt.Fprintln(out, "unarmed goals: unknown")
		fmt.Fprintf(errOut, "⚠️ vault %s could not be resolved: %v\n", parsed.vault, vaultErr)
		return 2
	}
	rows, listErr := client.ListVault(ctx, "task", vaultConfig.Name)
	if listErr != nil {
		// A failed read is `unknown`, never `0` — the same contract the registry
		// read obeys above.
		fmt.Fprintln(out, "unarmed goals: unknown")
		fmt.Fprintf(errOut, "⚠️ vault-api task list failed — cannot tell which goals carry "+
			"live sessions; this is not a count of 0: %v\n", listErr)
		return 2
	}
	// The rows are read-only: the index may hand out a shared cached slice, and
	// Collect sorts every output it builds, so nothing here mutates the slice.
	scoped, scopeErr := rowsUnderDir(ctx, rows, parsed.vault, parsed.tasksDir)
	if scopeErr != nil {
		fmt.Fprintln(out, "unarmed goals: unknown")
		fmt.Fprintf(errOut, "⚠️ %v\n", scopeErr)
		return 2
	}

	unarmed, noSubject := Collect(scoped, live, deps.State, parsed.vault)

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
