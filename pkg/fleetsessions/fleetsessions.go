// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetsessions is the fleet roster: every Claude Code session on the
// machine, newest first, with what each one is working on.
//
// Ported from `scripts/fleet-sessions.py`. The roster is ALWAYS every project —
// every transcript under the projects root, no time filter and no scope. There is
// no scope to get wrong, so a sweep can never silently narrow and read an
// out-of-scope live session as gone.
//
// Four readers feed one render, and each is a place the port can drift:
//
//   - liveness is the LAST `timestamp` of a session transcript
//     (`<projects>/<escaped-cwd>/<session-id>.jsonl`), falling back to the file's
//     mtime. This covers fresh sessions too, which write a transcript without
//     `--resume` in `ps`.
//   - the work mapping is the vault `claude_session_id:` frontmatter stamp →
//     the task or goal page's title. Which subdirectory holds those pages is
//     read from `vault-cli config list`, so a vault folder rename needs no edit
//     here; a vault the config does not list falls back to PROBE_DIRS.
//   - spawn mode and attribution come from the supervisor's spawn ledger, read
//     over HTTP from the attention store. A session the ledger does not know
//     renders `unknown` for both — an absent record means NOT RECORDED, which is
//     a different claim from NOT SPAWNED, and a blank would erase the difference.
//   - the live count and the `●` marker come from `ps -axww -o args=`.
//
// ⚠️ The two spawn counts are derived at render time from `spawned_at` over two
// buckets, because `spawned_at` is UTC-only and the day boundary therefore has
// two defensible readings. Both are printed and each is labelled, rather than one
// being silently chosen.
package fleetsessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Unknown is what an absent ledger record renders for mode and attribution. It is
// spelled out rather than left blank so a reader can tell "not recorded" apart
// from a value the ledger actually carries.
const Unknown = "unknown"

const (
	// ledgerPath is the spawn ledger's endpoint path.
	ledgerPath = "/api/1.0/session-ledger"
	// defaultEndpoint is the attention store's base when nothing overrides it.
	defaultEndpoint = "http://localhost:18080"
	// ledgerTimeout bounds the ledger read.
	ledgerTimeout = 15 * time.Second
	// ledgerAttempts and ledgerRetryDelay cover the intermittent failure the single
	// retry exists for.
	ledgerAttempts   = 2
	ledgerRetryDelay = 250 * time.Millisecond
	// vaultCLITimeout bounds `vault-cli config list`.
	vaultCLITimeout = 10 * time.Second
	// transcriptTail is how far back the last-message read reaches. The last
	// message is at the end by definition, and reading every transcript whole
	// would turn one roster render into a read of the fleet's entire history.
	transcriptTail = 8192
	// stampHead is how far into a task page the `claude_session_id` stamp is
	// looked for. Roughly three in four task pages carry no stamp, so reading
	// every body in full would pay for text the match never looks at.
	stampHead = 600
)

// uuidPattern is the session-id shape, used to keep non-session `*.jsonl` files
// out of the roster.
const uuidPattern = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

var (
	uuidRE = regexp.MustCompile(`^` + uuidPattern + `$`)
	// stampRE matches the vault's frontmatter stamp; the optional quote accepts
	// both the bare and the quoted spelling.
	stampRE = regexp.MustCompile(`claude_session_id:\s*["']?(` + uuidPattern + `)`)
	// resumeRE finds a `--resume <session-id>` in one `ps` argv line.
	resumeRE = regexp.MustCompile(`--resume\s+(` + uuidPattern + `)`)
	// obsidianLabelRE and workspaceLabelRE name a project from its escaped cwd.
	obsidianLabelRE  = regexp.MustCompile(`Obsidian-([A-Za-z0-9]+)`)
	workspaceLabelRE = regexp.MustCompile(`workspaces-([A-Za-z0-9._-]+)`)
)

// probeDirs are the task/goal folders probed for a vault the vault-cli config does
// not list (the assistant vaults). Both folder generations are listed so an
// unconfigured vault survives the 2026-09-13 rename.
var probeDirs = []string{"25 Tasks", "24 Tasks", "24 Goals", "23 Goals", "tasks"}

// Config are the roster's inputs.
//
// Every field is optional: a zero Config reads the operator's own machine, which
// is what the command does. Tests set the roots and the clock.
type Config struct {
	// ProjectsDir is the transcript root. Empty means `$SUPERVISOR_PROJECTS_DIR`,
	// then `~/.claude/projects`.
	ProjectsDir string
	// ObsidianDir is the root that CONTAINS the vaults (not a vault). Empty means
	// `$OBSIDIAN_DIR`, then `~/Documents/Obsidian`.
	ObsidianDir string
	// Endpoint is the attention store's base. Empty means `$ATTENTION_STORE_URL`,
	// then `http://localhost:18080`.
	Endpoint string
	// Now is the clock every age is measured against. Empty means `time.Now()`.
	Now time.Time
	// Local is the timezone the "spawned today (local)" bucket is computed in.
	// Nil means `time.Local`.
	Local *time.Location
	// ErrOut receives the ledger read's failure line. Nil discards it.
	ErrOut io.Writer
}

// Row is one roster line.
type Row struct {
	// Age is how long ago the session's transcript last moved.
	Age time.Duration
	// Project is the project label derived from the transcript's directory.
	Project string
	// SessionID is the full session id; only its first 8 characters are printed.
	SessionID string
	// Working is the title of the task or goal the session stamped, or "—".
	Working string
	// Live is true when the session id appears in a running `--resume`.
	Live bool
	// Mode and Attribution come from the spawn ledger.
	Mode        string
	Attribution string
}

// Render builds the whole roster text.
//
// The text is byte-identical to the Python's stdout, which is what the parity
// fixture pins: the column widths, the two labelled spawn counts, the `●` marker
// and the `unknown` spelling are all part of the contract its callers read.
func Render(ctx context.Context, cfg Config) string {
	projects := orDefault(cfg.ProjectsDir, orDefault(os.Getenv("SUPERVISOR_PROJECTS_DIR"), expandHome("~/.claude/projects")))
	projects = expandHome(projects)
	if !isDir(projects) {
		return "no ~/.claude/projects\n"
	}
	now := cfg.Now
	if now.IsZero() {
		now = time.Now()
	}
	local := cfg.Local
	if local == nil {
		local = time.Local
	}

	work := buildWorkMap(ctx, cfg)
	ledger, source := readLedger(cfg.Endpoint, cfg.ErrOut)
	procCount, resumed := liveProcesses(ctx)

	rows := make([]Row, 0, 64)
	for _, path := range transcriptPaths(projects) {
		sid := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if !uuidRE.MatchString(sid) {
			continue
		}
		rows = append(rows, Row{
			Age:         now.Sub(lastMessageTime(path)),
			Project:     projectLabel(filepath.Base(filepath.Dir(path))),
			SessionID:   sid,
			Working:     workingOn(work[sid]),
			Live:        resumed[sid],
			Mode:        spawnMode(ledger[sid]),
			Attribution: attribution(ledger[sid]),
		})
	}
	// Newest first. The sort is stable on the age alone, exactly as the Python's
	// `rows.sort(key=lambda r: r[0])` is.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Age < rows[j].Age })

	utcN, localN := spawnCounts(ledger, now, local)
	missing := 0
	for _, row := range rows {
		if _, ok := ledger[row.SessionID]; !ok {
			missing++
		}
	}

	var out bytes.Buffer
	fmt.Fprintf(&out, "%-12s %-12s %-4s %-10s %-44s %-11s %s\n",
		"LAST-ACTIVE", "PROJECT", "LIVE", "SESSION", "WORKING ON", "SPAWN MODE", "ATTRIBUTION")
	for _, row := range rows {
		flag := " "
		if row.Live {
			flag = "●"
		}
		fmt.Fprintf(&out, "%-12s %-12s %-4s %-10s %-44s %-11s %s\n",
			humanAge(row.Age), row.Project, flag, firstRunes(row.SessionID, 8),
			firstRunes(row.Working, 43), row.Mode, row.Attribution)
	}

	countField := "⚠️ `ps` unreadable — live `claude` session count withheld, not zero"
	if procCount != nil {
		countField = fmt.Sprintf("%d live `claude` sessions (ps, machine-wide)", *procCount)
	}
	fmt.Fprintf(&out, "\n%s · scope: all projects · ● = confirmed via --resume · "+
		"age = last transcript message (liveness proxy; <~5m ≈ active, hours ≈ stale)\n", countField)
	fmt.Fprintf(&out, "ledger: %d records from %s · %d roster rows with no ledger record "+
		"(rendered `%s`) · spawn mode + attribution are ledger-sourced, never inferred\n",
		len(ledger), source, missing, Unknown)
	fmt.Fprintf(&out, "spawned today (UTC): %d\n", utcN)
	fmt.Fprintf(&out, "spawned today (local): %d\n", localN)
	return out.String()
}

// Run renders the roster to out and returns the exit code. The command has no
// failure exit: an unreadable ledger or `ps` degrades the render rather than
// aborting it, because the roster is the view's primary job.
func Run(ctx context.Context, out io.Writer, cfg Config) int {
	_, err := io.WriteString(out, Render(ctx, cfg))
	if err != nil {
		return 1
	}
	return 0
}

// transcriptPaths returns every `*/*.jsonl` under the projects root.
func transcriptPaths(projects string) []string {
	paths, err := filepath.Glob(filepath.Join(projects, "*", "*.jsonl"))
	if err != nil {
		return nil
	}
	return paths
}

// workingOn returns the title the roster shows for a session: the first of its
// stamped titles, with the routine daily-driver pages sorted last.
//
// The ordering is the Python's: a page whose title starts with one of the routine
// prefixes sorts after every other page, so a session that stamped both a real
// task and a daily note shows the task.
func workingOn(titles []string) string {
	if len(titles) == 0 {
		return "—"
	}
	sorted := append([]string(nil), titles...)
	sort.SliceStable(sorted, func(i, j int) bool {
		iRoutine, jRoutine := isRoutineTitle(sorted[i]), isRoutineTitle(sorted[j])
		if iRoutine != jRoutine {
			return !iRoutine
		}
		return sorted[i] < sorted[j]
	})
	return sorted[0]
}

// isRoutineTitle reports whether a page title is one of the routine daily-driver
// pages the roster sorts last.
func isRoutineTitle(title string) bool {
	for _, prefix := range []string{"Start Day", "Check", "Cleanup", "Feed", "Turn"} {
		if strings.HasPrefix(title, prefix) {
			return true
		}
	}
	return false
}

// projectLabel names a project from the escaped cwd directory name.
func projectLabel(dirname string) string {
	if match := obsidianLabelRE.FindStringSubmatch(dirname); match != nil {
		return match[1]
	}
	if match := workspaceLabelRE.FindStringSubmatch(dirname); match != nil {
		return "ws:" + firstRunes(match[1], 16)
	}
	trimmed := strings.Trim(dirname, "-")
	parts := strings.Split(trimmed, "-")
	return firstRunes(parts[len(parts)-1], 16)
}

// humanAge renders an age in the roster's coarse buckets.
func humanAge(age time.Duration) string {
	sec := age.Seconds()
	switch {
	case sec < 90:
		return fmt.Sprintf("%ds ago", int(sec))
	case sec < 5400:
		return fmt.Sprintf("%dm ago", int(sec/60))
	case sec < 172800:
		return fmt.Sprintf("%dh ago", int(sec/3600))
	default:
		return fmt.Sprintf("%dd ago", int(sec/86400))
	}
}

// lastMessageTime is the transcript's last `timestamp`, or the file's mtime when
// the tail carries no parseable one.
//
// ⚠️ A `timestamp` that is present but unparseable falls back to the mtime rather
// than continuing to an earlier line — the Python's `strptime` raised out of the
// loop, and a roster that instead walked backwards would report a different age
// for the same file.
func lastMessageTime(path string) time.Time {
	if ts, ok := lastTimestampInTail(path); ok {
		return ts
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// lastTimestampInTail reads the transcript's tail and returns the newest
// `timestamp` in it.
func lastTimestampInTail(path string) (time.Time, bool) {
	file, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return time.Time{}, false
	}
	size := info.Size()
	start := size - transcriptTail
	if start < 0 {
		start = 0
	}
	buf := make([]byte, size-start)
	if _, err := file.ReadAt(buf, start); err != nil && size-start > 0 {
		return time.Time{}, false
	}
	lines := strings.Split(string(buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var record struct {
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.Timestamp == "" {
			continue
		}
		return parseTranscriptTimestamp(record.Timestamp)
	}
	return time.Time{}, false
}

// parseTranscriptTimestamp parses the leading 19 characters of a transcript
// timestamp as UTC. The Python sliced `ts[:19]` and parsed it with `timegm`, so a
// sub-second or offset suffix is ignored rather than rejected.
func parseTranscriptTimestamp(value string) (time.Time, bool) {
	if len(value) < 19 {
		return time.Time{}, false
	}
	parsed, err := time.ParseInLocation("2006-01-02T15:04:05", value[:19], time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// spawnMode is the ledger's `mode`, or Unknown when the session has no record or
// the record carries an empty mode.
func spawnMode(record map[string]interface{}) string {
	if mode := stringField(record, "mode"); mode != "" {
		return mode
	}
	return Unknown
}

// attribution names the manager that spawned a session and under what label.
//
// It is composed from the spawn edge the ledger records — `parent_session` (the
// manager that called spawn_agent), `agent_id` (its handle there) and `label` —
// falling back to whichever of the three is present, and to Unknown when none is.
//
// ⚠️ The wire row's spawner field is spelled `spawner_session_id` in the store's
// own contract; the Python reads `parent_session` here, and the parity fixture
// pins that reading. A fallback to the other spelling would be a behaviour change
// the port does not need, so it is not added.
func attribution(record map[string]interface{}) string {
	if record == nil {
		return Unknown
	}
	parent := firstRunes(stringField(record, "parent_session"), 8)
	agent := stringField(record, "agent_id")
	label := stringField(record, "label")
	switch {
	case parent != "" && label != "":
		return parent + " " + label
	case parent != "" && agent != "":
		return parent + " " + agent
	case label != "":
		return label
	case parent != "":
		return parent
	case agent != "":
		return agent
	default:
		return Unknown
	}
}

// liveProcesses returns the number of running `claude` processes and the session
// ids they resumed, or nil when the `ps` probe failed.
//
// ⚠️ nil, never a zero count: a zero is a measurement the roster prints as fact,
// so a failed read must not be able to produce one.
func liveProcesses(ctx context.Context) (*int, map[string]bool) {
	timeoutCtx, cancel := context.WithTimeout(ctx, vaultCLITimeout)
	defer cancel()
	out, err := exec.CommandContext(timeoutCtx, "ps", "-axww", "-o", "args=").Output()
	if err != nil {
		return nil, map[string]bool{}
	}
	count := 0
	resumed := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		// argv is `claude --settings {…} --model …`, so `--model` need not directly
		// follow `claude`; both are required, not the literal pair.
		if !strings.Contains(line, "claude") || !strings.Contains(line, "--model") {
			continue
		}
		count++
		if match := resumeRE.FindStringSubmatch(line); match != nil {
			resumed[match[1]] = true
		}
	}
	return &count, resumed
}

// spawnCounts returns (spawned today UTC, spawned today local) over `spawned_at`.
func spawnCounts(ledger Ledger, now time.Time, local *time.Location) (int, int) {
	utcDay := now.UTC().Format("2006-01-02")
	localDay := now.In(local).Format("2006-01-02")
	utcN, localN := 0, 0
	for _, record := range ledger {
		spawnedAt, ok := parseSpawnedAt(record)
		if !ok {
			continue
		}
		if spawnedAt.UTC().Format("2006-01-02") == utcDay {
			utcN++
		}
		if spawnedAt.In(local).Format("2006-01-02") == localDay {
			localN++
		}
	}
	return utcN, localN
}

// parseSpawnedAt parses a ledger row's ISO 8601 `spawned_at`; ok is false when the
// field is absent or unparseable, which is not an error — it is a row that cannot
// contribute to either count.
func parseSpawnedAt(record map[string]interface{}) (time.Time, bool) {
	value := stringField(record, "spawned_at")
	if value == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// Ledger maps a session id to its wire row.
type Ledger map[string]map[string]interface{}

// readLedger reads the spawn ledger and returns it with the source URL the footer
// names.
//
// ⚠️ A failed read is an EMPTY ledger, and that collapse is deliberate here: the
// roster must still render, and the absence degrades two columns to `unknown`
// rather than aborting the view. The failure is named on stderr so it is not
// mistaken for a fleet with no recorded spawns.
func readLedger(endpoint string, errOut io.Writer) (Ledger, string) {
	base := orDefault(endpoint, orDefault(os.Getenv("ATTENTION_STORE_URL"), defaultEndpoint))
	base = strings.TrimRight(base, "/")
	url := base + ledgerPath
	cause := "the read was never attempted"
	for attempt := 1; attempt <= ledgerAttempts; attempt++ {
		if attempt > 1 {
			time.Sleep(ledgerRetryDelay)
		}
		rows, readCause := readLedgerOnce(url)
		cause = readCause
		if rows != nil {
			return indexLedger(rows), url
		}
	}
	if errOut != nil {
		fmt.Fprintf(errOut, "session-ledger read failed: %s\n", cause)
	}
	return Ledger{}, url
}

// readLedgerOnce returns the endpoint's rows, or nil with a cause when the read
// failed. An empty slice is a real answer — a store nobody has written to.
func readLedgerOnce(url string) ([]interface{}, string) {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err.Error()
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: ledgerTimeout}
	response, err := client.Do(request)
	if err != nil {
		return nil, err.Error()
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err.Error()
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Sprintf("HTTP %d", response.StatusCode)
	}
	var payload []interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "unparseable body: expected a JSON array"
	}
	return payload, ""
}

// indexLedger maps each row's `session_id` to the row, skipping non-objects and
// rows with no id.
func indexLedger(rows []interface{}) Ledger {
	ledger := Ledger{}
	for _, entry := range rows {
		row, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		if sid, ok := row["session_id"].(string); ok && sid != "" {
			ledger[sid] = row
		}
	}
	return ledger
}

// buildWorkMap is session id → the titles of the pages that stamp it.
func buildWorkMap(ctx context.Context, cfg Config) map[string][]string {
	known := vaultDirsFromCLI(ctx)
	root := orDefault(cfg.ObsidianDir, orDefault(os.Getenv("OBSIDIAN_DIR"), expandHome("~/Documents/Obsidian")))
	root = expandHome(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		// ⚠️ An UNREADABLE vault is not an empty one, and it must not be fatal. A
		// launchd job holds no TCC grant for `~/Documents`, so ReadDir fails there;
		// an unreadable vault costs the roster its titles, not its life.
		return map[string][]string{}
	}
	work := map[string][]string{}
	for _, entry := range entries {
		vault := filepath.Join(root, entry.Name())
		if !isDir(vault) {
			continue
		}
		subs := known[realPath(vault)]
		if len(subs) == 0 {
			subs = probeDirs
		}
		for _, sub := range subs {
			dir := filepath.Join(vault, sub)
			if !isDir(dir) {
				continue
			}
			paths, err := filepath.Glob(filepath.Join(dir, "*.md"))
			if err != nil {
				continue
			}
			for _, path := range paths {
				if sid, ok := stampedSession(path); ok {
					stem := strings.TrimSuffix(filepath.Base(path), ".md")
					work[sid] = append(work[sid], stem)
				}
			}
		}
	}
	return work
}

// stampedSession returns the session id a page stamps in its first stampHead
// characters.
func stampedSession(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	head := firstRunes(string(data), stampHead)
	match := stampRE.FindStringSubmatch(head)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// vaultDirsFromCLI reads `vault-cli config list` into realpath → [tasks_dir,
// goals_dir].
//
// vault-cli's config is the single source of truth for where each vault keeps its
// tasks and goals, so a vault folder rename needs no edit here. Any failure
// returns an empty map so the caller degrades to probing rather than losing the
// work map entirely.
func vaultDirsFromCLI(ctx context.Context) map[string][]string {
	timeoutCtx, cancel := context.WithTimeout(ctx, vaultCLITimeout)
	defer cancel()
	out, err := exec.CommandContext(timeoutCtx, "vault-cli", "--output", "json", "config", "list").Output()
	if err != nil {
		return map[string][]string{}
	}
	var entries []struct {
		Path     string `json:"path"`
		TasksDir string `json:"tasks_dir"`
		GoalsDir string `json:"goals_dir"`
	}
	if err := json.Unmarshal(out, &entries); err != nil {
		return map[string][]string{}
	}
	dirs := map[string][]string{}
	for _, entry := range entries {
		path := expandHome(entry.Path)
		subs := make([]string, 0, 2)
		for _, sub := range []string{entry.TasksDir, entry.GoalsDir} {
			if sub != "" {
				subs = append(subs, sub)
			}
		}
		if path != "" && len(subs) > 0 {
			dirs[realPath(path)] = subs
		}
	}
	return dirs
}

// realPath resolves symlinks, falling back to the cleaned absolute path when the
// target cannot be resolved. Both the config's path and the walked vault go
// through this, so the join is consistent either way.
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// stringField returns record[key] as a string, or "" when it is absent or not a
// string.
func stringField(record map[string]interface{}, key string) string {
	if record == nil {
		return ""
	}
	value, ok := record[key].(string)
	if !ok {
		return ""
	}
	return value
}

// firstRunes returns at most n runes of value. Python slices by character, so a
// byte slice would cut a multi-byte title short of the width the fixture pins.
func firstRunes(value string, n int) string {
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	return string(runes[:n])
}

// orDefault returns value, or fallback when value is empty.
func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// isDir reports whether path is an existing directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
