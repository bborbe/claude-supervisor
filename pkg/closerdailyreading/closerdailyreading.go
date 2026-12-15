// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closerdailyreading is one day's SC4 reading over the closer-gate-lint
// records.
//
// The goal criterion reads *"no worker closer's `⏰ Ends:` observable is a
// session-bound mechanism, over a 7-day window."* A bare `closer-gate-lint.py` run
// with no payload on stdin lints nothing and exits 0, so every such recorded `exit
// 0` certified a clean day without looking at a single closer. This reads the
// records the hook actually wrote and prints one line:
//
//	<date> closers=<n> session-bound=<n> sessions=<n> coverage=<n>/<m>
//
// Definitions, pinned:
//
//   - `closers=` — records carrying a non-null `closer`: every line the hook found
//     a `👤 You:` closer on. `no-closer` is the only reason that leaves it null.
//     `not-a-gate` DOES carry it — the hook found a closer line and then ruled it is
//     not an ask — and those records are counted, because the session-bound check
//     runs BEFORE the gate checks, so a `⏰ Ends:` on a non-gate closer was judged
//     too. On 2026-11-24 they were 2 672 of 3 324 `closers=` records.
//   - `session-bound=` — **distinct sessions** among those records whose
//     session-bound class is non-null. Distinct, not records: a re-blocked closer
//     re-emits its original `class` under `reason: blocked-retry`, so a record count
//     would report one session twice. ⚠️ The class is **re-derived** from each
//     record's `ends` with the lint's own classifier, not read from the stored
//     `class`: that field is a judgement made by whichever classifier the hook
//     shipped when the record was written, so a detector fix would otherwise apply
//     only to new records. A record with no `ends` (every record before 2026-11-19,
//     and every `blocked-retry`) cannot be re-judged and falls back to its stored
//     `class` — the fail-closed direction, so history is never silently cleared.
//   - `sessions=` — distinct `session_id` values among the `closers=` records.
//   - `coverage=<n>/<m>` — `n` is `sessions=`; `m` is the same day's census
//     `sessions` value, supplied with `--census-sessions` (or read from the goal
//     page's readings row with `--goal-page`). `unknown` when neither is given.
//
// Exit codes (a non-zero exit is the reading refusing to certify):
//
//	0  records present, no session-bound observable, coverage at or above floor
//	2  at least one session-bound observable — the day is NOT clean
//	3  no records for the day — an empty read cannot certify a clean day
//	4  coverage below the floor, or no denominator to check it against
//	1  usage or IO error
//
// ⚠️ 2 outranks 4: when a day is both unclean and thinly covered, the substantive
// finding is the session-bound observable, not the population size.
//
// ⚠️ Ported from the Python reader this command replaces;
// `docs/closer-gate-lint-reasons.md`
// names this command as the canonical classification behind the daily SC4 reading.
// Its stdout, stderr and exit codes are reproduced byte-for-byte.
package closerdailyreading

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

// The reading's exit codes. Only ExitClean certifies a day.
const (
	ExitClean        = 0
	ExitUsage        = 1
	ExitSessionBound = 2
	ExitEmpty        = 3
	ExitCoverage     = 4
)

// DefaultRoot is the hook's record directory when its own override is unset and
// XDG_STATE_HOME is unset: this service's own state root, the directory
// `scripts/closer-gate-lint.py` writes after the move off `~/.claude/state`.
const DefaultRoot = "~/.local/state/claude-supervisor/closer-gate-lint"

// DefaultRootEnv is the hook's own override, honoured here too.
//
// ⚠️ `closer-gate-lint.py` resolves its record directory from this variable first,
// so a host that sets it writes somewhere else — and a reading that ignored it would
// look in the default directory, find nothing, and exit 3 on every day.
const DefaultRootEnv = "SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR"

// CoverageFloor is the census population floor. Below this fraction the hook's own
// coverage is unproven and the day cannot be certified, whatever it read.
const CoverageFloor = 0.9

// Record is one line of a `<session>.jsonl` file, as this reader needs it.
type Record struct {
	TS        json.RawMessage `json:"ts"`
	SessionID *string         `json:"session_id"`
	Closer    *string         `json:"closer"`
	Ends      *string         `json:"ends"`
	Class     *string         `json:"class"`
}

// hasCloser reports whether the record carries a closer line. A null or empty
// `closer` is the `no-closer` population and drops out of every count.
func (r Record) hasCloser() bool {
	return r.Closer != nil && *r.Closer != ""
}

// DefaultRootDir is the hook's record directory: its own override if set, else the
// default.
func DefaultRootDir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := getenv(DefaultRootEnv); override != "" {
		return override
	}
	if base := strings.TrimSpace(getenv("XDG_STATE_HOME")); base != "" {
		return filepath.Join(base, "claude-supervisor", "closer-gate-lint")
	}
	return DefaultRoot
}

// RecordPaths lists every `<session>.jsonl` under root, sorted for a deterministic
// read.
func RecordPaths(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		paths = append(paths, filepath.Join(root, entry.Name()))
	}
	sort.Strings(paths)
	return paths
}

// RecordsFor returns every record whose local date is `day`, plus the counts that
// were skipped.
func RecordsFor(root, day string) (kept []Record, unreadable, unparsed, undated int) {
	for _, path := range RecordPaths(root) {
		rows, files, lines, stamps := recordsInFile(path, day)
		kept = append(kept, rows...)
		unreadable += files
		unparsed += lines
		undated += stamps
	}
	return kept, unreadable, unparsed, undated
}

// recordsInFile reads one `<session>.jsonl`, keeping the records dated `day`.
func recordsInFile(path, day string) (kept []Record, unreadable, unparsed, undated int) {
	info, statErr := os.Stat(path)
	if statErr != nil || info.IsDir() {
		// A directory named like a record file fails `open()` in the Python too.
		return nil, 1, 0, 0
	}
	handle, openErr := os.Open(path)
	if openErr != nil {
		return nil, 1, 0, 0
	}
	defer handle.Close()

	// ⚠️ A `bufio.Scanner` stops silently at its buffer cap and reports it only through
	// `Err()`, so one oversized line would drop every record after it and the day would
	// read thinner than it is. The Python iterates the file object with no cap.
	reader := bufio.NewReader(handle)
	for {
		line, readErr := reader.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			row, stamp, ok := parseLine(trimmed)
			switch {
			case !ok:
				unparsed++
			case stamp == "":
				undated++
			case stamp == day:
				kept = append(kept, row)
			}
		}
		if readErr != nil {
			break
		}
	}
	return kept, 0, unparsed, undated
}

// parseLine decodes one record line.
//
// ⚠️ `json.loads` accepts a bare `null` or a list, and the Python then rejects it as
// "not a dict". Unmarshalling `null` into a struct succeeds silently, so the shape is
// checked on the text instead. A record whose `ts` resolves to no date answers with an
// empty stamp, which the caller counts as undated rather than dropping.
func parseLine(line string) (row Record, stamp string, ok bool) {
	if line == "" || line[0] != '{' {
		return Record{}, "", false
	}
	if json.Unmarshal([]byte(line), &row) != nil {
		return Record{}, "", false
	}
	stamp, _ = LocalDate(row.TS)
	return row, stamp, true
}

// LocalDate is the local calendar date a record's UTC `ts` falls on.
func LocalDate(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	if strings.HasSuffix(text, "Z") {
		text = text[:len(text)-1] + "+00:00"
	}
	stamp, ok := parseStamp(text)
	if !ok {
		return "", false
	}
	return stamp.In(time.Local).Format("2006-01-02"), true
}

// parseStamp parses an ISO-8601 stamp. A stamp with no zone is UTC, matching the
// Python's `replace(tzinfo=utc)`.
func parseStamp(text string) (time.Time, bool) {
	if stamp, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return stamp, true
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if stamp, err := time.ParseInLocation(layout, text, time.UTC); err == nil {
			return stamp, true
		}
	}
	return time.Time{}, false
}

// Read returns `(closers, session_bound_sessions, closer_sessions)` for one day's
// records.
//
// ⚠️ A null `session_id` counts as its own distinct session, never as absent: the
// hook takes the id from the payload, so a record can carry a `class` with no id,
// and dropping it would UNDERCOUNT the session-bound population — the one direction
// that certifies a day clean. The coverage numerator keeps real ids only: a null id
// is not a session the census counted, so counting it would inflate coverage.
func Read(records []Record, classify func(string) string) (closers, sessionBound, sessions int) {
	bound := map[string]struct{}{}
	seen := map[string]struct{}{}
	for _, row := range records {
		if !row.hasCloser() {
			continue
		}
		closers++
		if classOf(row, classify) != "" {
			bound[sessionKey(row.SessionID)] = struct{}{}
		}
		if row.SessionID != nil && *row.SessionID != "" {
			seen[*row.SessionID] = struct{}{}
		}
	}
	return closers, len(bound), len(seen)
}

// sessionKey folds a null session id into one shared sentinel.
func sessionKey(id *string) string {
	if id == nil {
		return "\x00null"
	}
	return *id
}

// classOf is the record's session-bound class, re-derived from its `ends` when that
// is possible.
//
// ⚠️ A record with no `ends` cannot be re-judged, and its stored `class` is the only
// evidence there is, so it is trusted. That is the fail-closed direction: an
// un-rejudgeable record stays red rather than being silently cleared.
func classOf(row Record, classify func(string) string) string {
	if row.Ends != nil && *row.Ends != "" && classify != nil {
		return classify(*row.Ends)
	}
	if row.Class != nil {
		return *row.Class
	}
	return ""
}

// CensusFromGoalPage is the `sessions` cell of `day`'s row in a goal page's readings
// table, or nil.
//
// The column is found by its header name, not by position: the table gains a column
// once and every positional read of it silently returns the wrong number. Falls back
// to index 3 only when no header row is found at all.
func CensusFromGoalPage(path, day string) *int {
	handle, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer handle.Close()

	index := 3
	scanner := bufio.NewScanner(handle)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "|") {
			continue
		}
		raw := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		cells := make([]string, 0, len(raw))
		for _, cell := range raw {
			cells = append(cells, strings.TrimSpace(cell))
		}
		if len(cells) == 0 {
			continue
		}
		if headerIndex, found := indexOfFold(cells, "sessions"); found {
			index = headerIndex
			continue
		}
		if cells[0] != day {
			continue
		}
		if len(cells) <= index {
			return nil
		}
		value, convErr := strconv.Atoi(cells[index])
		if convErr != nil {
			return nil
		}
		return &value
	}
	return nil
}

// indexOfFold finds a cell by name, case-insensitively.
func indexOfFold(cells []string, name string) (int, bool) {
	for index, cell := range cells {
		if strings.EqualFold(cell, name) {
			return index, true
		}
	}
	return 0, false
}

// Run is `closer-daily-reading [--date YYYY-MM-DD] [--root DIR]
// [--census-sessions N] [--goal-page PATH]`.
func Run(argv []string, out, errOut io.Writer, getenv func(string) string) int {
	flags := flag.NewFlagSet("closer-daily-reading", flag.ContinueOnError)
	flags.SetOutput(errOut)
	dateText := flags.String("date", "", "calendar day, YYYY-MM-DD (default: today, local time)")
	rootFlag := flags.String("root", "",
		"directory of <session>.jsonl records (default: $"+DefaultRootEnv+" or "+DefaultRoot+")")
	censusFlag := flags.Int("census-sessions", 0,
		"the same day's census `sessions` value (the coverage denominator)")
	goalPage := flags.String("goal-page", "",
		"goal page whose readings row carries the census `sessions` cell")
	if err := flags.Parse(argv); err != nil {
		// argparse exits 2 on a usage error, which is this command's session-bound
		// code, so a typo'd flag would read as "the day is NOT clean".
		return ExitUsage
	}

	day, ok := resolveDay(*dateText, errOut)
	if !ok {
		return ExitUsage
	}

	root := *rootFlag
	if root == "" {
		root = DefaultRootDir(getenv)
	}
	root = expandHome(root)
	if info, statErr := os.Stat(root); statErr != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "closer-daily-reading: no such directory: %s\n", root)
		return ExitUsage
	}

	records, unreadable, unparsed, undated := RecordsFor(root, day)
	if unreadable != 0 || unparsed != 0 || undated != 0 {
		fmt.Fprintf(errOut,
			"closer-daily-reading: skipped %d unreadable file(s), %d unparsable and %d undated line(s)\n",
			unreadable, unparsed, undated)
	}

	closers, sessionBound, sessions := Read(records, closergatelint.SessionBoundClass)
	census := resolveCensus(flags, censusFlag, goalPage, day)

	coverage := "unknown"
	if census != nil {
		coverage = strconv.Itoa(*census)
	}
	fmt.Fprintf(out, "%s closers=%d session-bound=%d sessions=%d coverage=%d/%s\n",
		day, closers, sessionBound, sessions, sessions, coverage)

	return decide(len(records), sessionBound, sessions, census, day, errOut)
}

// resolveDay is the calendar day the reading covers.
func resolveDay(dateText string, errOut io.Writer) (string, bool) {
	if dateText == "" {
		return time.Now().In(time.Local).Format("2006-01-02"), true
	}
	stamp, err := time.ParseInLocation("2006-01-02", dateText, time.Local)
	if err != nil {
		fmt.Fprintf(errOut, "closer-daily-reading: --date must be YYYY-MM-DD, got '%s'\n", dateText)
		return "", false
	}
	return stamp.Format("2006-01-02"), true
}

// resolveCensus is the coverage denominator: the flag when it was given, else the
// goal page's cell.
//
// `--census-sessions 0` is a real input (a zero population cannot certify a day), so
// presence is read from the flag visit, never from the value.
func resolveCensus(flags *flag.FlagSet, censusFlag *int, goalPage *string, day string) *int {
	given := false
	flags.Visit(func(visited *flag.Flag) {
		if visited.Name == "census-sessions" {
			given = true
		}
	})
	if given {
		return censusFlag
	}
	if *goalPage != "" {
		return CensusFromGoalPage(expandHome(*goalPage), day)
	}
	return nil
}

// decide is the exit-code cascade. ⚠️ Order is the contract: a session-bound
// observable outranks a thin population, because the substantive finding is the
// observable, not the population size.
func decide(recordCount, sessionBound, sessions int, census *int, day string, errOut io.Writer) int {
	if recordCount == 0 {
		fmt.Fprintf(errOut,
			"closer-daily-reading: no records dated %s — an empty read cannot certify a clean day\n", day)
		return ExitEmpty
	}
	if sessionBound != 0 {
		fmt.Fprintf(errOut,
			"closer-daily-reading: %d session(s) ended on a session-bound observable — the day is NOT clean\n",
			sessionBound)
		return ExitSessionBound
	}
	if census != nil && *census <= 0 {
		// ⚠️ A non-positive denominator makes the floor vacuous: `sessions < 0` is
		// never true, so a day with zero coverage would certify clean — exactly the
		// vacuous pass this reading replaces.
		fmt.Fprintf(errOut,
			"closer-daily-reading: census sessions=%d is not a population — coverage cannot be proven against it\n",
			*census)
		return ExitCoverage
	}
	if census == nil {
		fmt.Fprintf(errOut,
			"closer-daily-reading: no census denominator — coverage unproven (pass --census-sessions or --goal-page)\n")
		return ExitCoverage
	}
	if float64(sessions) < CoverageFloor*float64(*census) {
		fmt.Fprintf(errOut,
			"closer-daily-reading: coverage %d/%d is below the %.0f%% floor — the hook went silent for most of the population\n",
			sessions, *census, CoverageFloor*100)
		return ExitCoverage
	}
	return ExitClean
}

// expandHome resolves a leading `~`.
func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
