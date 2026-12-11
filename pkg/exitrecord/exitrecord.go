// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package exitrecord answers which live manager panes run without the exit recorder,
// so their death would leave no record.
//
// Ported from `scripts/exit-record-coverage.py`.
//
// `session-exit-record.py` records how a pane ended, but only for a pane whose spawn
// installed the writer. A manager opened by hand runs with no writer, and until this
// reader nothing read the store, so the absence was invisible until the manager died
// and left nothing to attribute — measured 2026-11-01, when the fleet manager died at
// midday with no record.
//
// ⚠️ The test is a spawn line whose pid is still alive, not "the pane has a log".
// Three traps:
//
//  1. A fresh manager spawn writes `kind=spawn … session=-`: its session id does not
//     exist until the tab registers one, so requiring the line to name the session
//     would flag every correctly-spawned manager.
//  2. The store is keyed on the pane, and wezterm reuses pane ids. A spawn line whose
//     pid is dead is therefore no evidence for the pane's current occupant.
//  3. A live spawn line proves the writer STARTED, not that it is still running. A
//     live spawn must therefore be corroborated by a fresh heartbeat: every line's
//     `pid=` is the wrapped pid, never the observer's, so heartbeat recency is the
//     only evidence the writer lives.
//
// ⚠️ Pane resolution is by title, and an unresolved pane is UNKNOWN, never clean. A
// check that cannot run must not read as one that found nothing.
//
// Only manager-role sessions are checked; the caller supplies them.
package exitrecord

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// PrefixFloor is the shortest shared prefix that counts as a match; anything shorter
// is a coincidence.
const PrefixFloor = 20

// HeartbeatStaleSeconds is how old a writer's last evidence may be before its pane
// counts as UNRECORDED.
//
// The observer appends a heartbeat every interval (default 30 s), so 45 s is 1.5
// intervals: a writer killed just after a beat is caught 45 s later, one killed just
// before is caught after 15 s. Raising it lets a dead writer hide longer; lowering it
// flags a writer that is merely between beats.
const HeartbeatStaleSeconds = 45

// KeeperStaleSeconds is how old the exit-observer keeper's own heartbeat may be.
const KeeperStaleSeconds = 300

// stateRoot is this service's own state root, outside `~/.claude/state` (which belongs
// to the claude-wrapper daemon) and honouring `XDG_STATE_HOME` as the Python side does.
func stateRoot() string {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "claude-supervisor")
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "state", "claude-supervisor")
}

// DefaultStoreDir is where the per-pane record logs live.
func DefaultStoreDir() string {
	return filepath.Join(stateRoot(), "session-exit")
}

// controlRe strips ANSI escape sequences, control characters (C0/C1) and the
// invisible format characters (zero-width, bidi overrides, BOM) before a name reaches
// the operator's terminal.
//
// A BEL or an SGR sequence survives a whitespace fold and executes in the terminal it
// is printed to. The format characters matter for a second reason: they render as
// nothing, so a name made only of them stays truthy and would defeat the session-id
// fallback in UnknownLine.
var controlRe = regexp.MustCompile(
	`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b.` +
		`|[\x00-\x1f\x7f-\x9f\x{200b}-\x{200f}\x{202a}-\x{202e}\x{2060}-\x{206f}\x{feff}]`,
)

// whitespaceRe collapses a whitespace run.
var whitespaceRe = regexp.MustCompile(`\s+`)

// rawStampRe is a record line's leading stamp shape.
var rawStampRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)

// stampLayout is the store's UTC timestamp format.
const stampLayout = "2006-01-02T15:04:05Z"

// Row is one manager's coverage verdict.
type Row struct {
	// SessionID is the manager session's id.
	SessionID string
	// Name is the manager's registry name.
	Name string
	// Pane is the resolved pane id, or "" when the pane is unresolvable.
	Pane string
	// Line is the rendered action line; set on unrecorded rows only.
	Line string
}

// Coverage is the whole answer.
type Coverage struct {
	// Unrecorded are managers whose death would leave no end line.
	Unrecorded []Row
	// Unknown are managers whose pane could not be resolved.
	Unknown []Row
	// Recorded are the resolved, covered panes. It is not decoration — it is the
	// keeper's watch list: a response that watches only the panes already reported
	// broken can never see the FIRST death.
	Recorded []Row
}

// Config are the reader's inputs.
type Config struct {
	// StoreDir is the record store; default SUPERVISOR_SESSION_EXIT_DIR, then
	// `~/.claude/state/session-exit`.
	StoreDir string
	// Alive overrides the pid probe, for tests. Nil means kill(pid, 0).
	Alive func(pid int) bool
}

// StoreDir resolves the store directory.
func (c Config) storeDir() string {
	if c.StoreDir != "" {
		return c.StoreDir
	}
	if env := os.Getenv("SUPERVISOR_SESSION_EXIT_DIR"); env != "" {
		return expandHome(env)
	}
	return DefaultStoreDir()
}

// alive resolves the pid probe.
func (c Config) alive() func(int) bool {
	if c.Alive != nil {
		return c.Alive
	}
	return processAlive
}

// processAlive reports whether pid still exists. EPERM means it exists and belongs to
// someone else.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// Printable returns text safe to print: no ANSI escape sequences, no control or
// format characters.
func Printable(text string) string {
	return controlRe.ReplaceAllString(text, "")
}

// Normalize is a casefolded name without leading glyphs or doubled spaces.
func Normalize(text string) string {
	text = strings.TrimSpace(norm.NFKC.String(text))
	// Strip leading characters that are neither a letter, a digit, an underscore nor
	// an opening parenthesis — the status glyph and spinner frames live there.
	index := 0
	for index < len(text) {
		r, size := utf8.DecodeRuneInString(text[index:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '(' {
			break
		}
		index += size
	}
	text = text[index:]
	text = whitespaceRe.ReplaceAllString(text, " ")
	// Go has no casefold; ToLower agrees with it for every name this store carries.
	return strings.ToLower(strings.TrimSpace(text))
}

// ResolvePane returns the one pane id whose title names name.
//
// Exact normalized equality wins; otherwise one side must be a prefix of the other
// (either may be the truncated one) for exactly one pane, with the shorter side at
// least PrefixFloor characters. Ambiguity resolves to no match.
func ResolvePane(name string, panes map[string]string) (string, bool) {
	key := Normalize(name)
	if key == "" {
		return "", false
	}
	titles := make(map[string]string, len(panes))
	for pane, title := range panes {
		titles[pane] = Normalize(title)
	}
	exact := make([]string, 0, 1)
	for pane, title := range titles {
		if title == key {
			exact = append(exact, pane)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) > 1 {
		return "", false
	}
	hits := make([]string, 0, 1)
	keyLen := utf8.RuneCountInString(key)
	for pane, title := range titles {
		if title == "" {
			continue
		}
		titleLen := utf8.RuneCountInString(title)
		if min(titleLen, keyLen) < PrefixFloor {
			continue
		}
		if strings.HasPrefix(title, key) || strings.HasPrefix(key, title) {
			hits = append(hits, pane)
		}
	}
	if len(hits) == 1 {
		return hits[0], true
	}
	return "", false
}

// Field returns one `name=value` field of a tab-separated record line, or "".
func Field(line, name string) string {
	for _, part := range strings.Split(line, "\t") {
		if strings.HasPrefix(part, name+"=") {
			return part[len(name)+1:]
		}
	}
	return ""
}

// HasLiveSpawn reports whether any `kind=spawn … writer=trap` line names a live pid.
func HasLiveSpawn(lines []string, alive func(int) bool) bool {
	for _, line := range lines {
		if Field(line, "kind") != "spawn" || Field(line, "writer") != "trap" {
			continue
		}
		if pid, ok := parsePID(Field(line, "pid")); ok && alive(pid) {
			return true
		}
	}
	return false
}

// ResolvePaneBySession returns the pane whose record carries sessionID.
//
// ⚠️ A title match is the only join ResolvePane has, and it breaks whenever a tab is
// retitled or a session is renamed — measured 2026-11-18: all eight live manager rows
// resolved to none, so the keeper built an EMPTY watch set and `unrecorded: 0` read as
// "all healthy" while nothing was being checked at all. The store already holds this
// join — each record line carries `session=` — so fall back to it.
func ResolvePaneBySession(sessionID string, records map[string][]string, alive func(int) bool) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	hits := make([]string, 0, 2)
	for pane, lines := range records {
		for _, line := range lines {
			if Field(line, "session") == sessionID {
				hits = append(hits, pane)
				break
			}
		}
	}
	if len(hits) == 0 {
		return "", false
	}
	live := make([]string, 0, len(hits))
	for _, pane := range hits {
		if HasLiveSpawn(records[pane], alive) {
			live = append(live, pane)
		}
	}
	pool := live
	if len(pool) == 0 {
		pool = hits
	}
	if len(pool) == 1 {
		return pool[0], true
	}
	newest := make(map[string]*time.Time, len(pool))
	for _, pane := range pool {
		newest[pane] = LastSeen(records[pane], alive)
	}
	var top time.Time
	for _, stamp := range newest {
		// A missing stamp is a TIE, not a loss: dropping it would let a stamped stale
		// pane beat the unstamped current one.
		if stamp == nil {
			return "", false
		}
		if stamp.After(top) {
			top = *stamp
		}
	}
	winners := make([]string, 0, 1)
	for pane, stamp := range newest {
		if stamp.Equal(top) {
			winners = append(winners, pane)
		}
	}
	if len(winners) == 1 {
		return winners[0], true
	}
	return "", false
}

// LastSeen returns when the writer was last provably alive: newest heartbeat, else
// newest live spawn. Nil means no line proves the writer ever ran.
//
// ⚠️ Only heartbeats AT OR AFTER the newest live spawn line count. A reused pane id
// leaves the previous occupant's heartbeats in the same file, and reading those would
// mark a pane that was just re-spawned stale in the moment before its new observer's
// first beat.
//
// The stamp is fixed-width, so its string order IS its time order — compare the raw
// strings and parse only the winner. Measured 2026-12-07: parsing every line with
// strptime cost 24 s of a 94 s fleet-board run.
func LastSeen(lines []string, alive func(int) bool) *time.Time {
	var spawnRaw string
	haveSpawn := false
	beatRaws := make([]string, 0, len(lines))
	for _, line := range lines {
		switch Field(line, "kind") {
		case "spawn":
			if Field(line, "writer") != "trap" {
				continue
			}
			raw, ok := rawStamp(line)
			pid, pidOK := parsePID(Field(line, "pid"))
			if ok && pidOK && alive(pid) && (!haveSpawn || raw > spawnRaw) {
				spawnRaw = raw
				haveSpawn = true
			}
		case "heartbeat":
			raw, ok := rawStamp(line)
			if !ok {
				continue
			}
			beatRaws = append(beatRaws, raw)
		}
	}
	// Filtering happens AFTER the whole file is read, not as each line is seen: the
	// spawn line may come last, and a heartbeat seen before it would otherwise be
	// compared against a spawn bound that was not yet known.
	beatRaw := ""
	haveBeat := false
	for _, raw := range beatRaws {
		if haveSpawn && raw < spawnRaw {
			continue
		}
		if !haveBeat || raw > beatRaw {
			beatRaw = raw
			haveBeat = true
		}
	}
	best := ""
	if haveBeat {
		best = beatRaw
	} else if haveSpawn {
		best = spawnRaw
	}
	if best == "" {
		return nil
	}
	if parsed, ok := stamp(best); ok {
		return &parsed
	}
	return lastSeenSlow(lines, alive)
}

// lastSeenSlow is LastSeen parsing every stamp — the reference the fast path must
// agree with.
func lastSeenSlow(lines []string, alive func(int) bool) *time.Time {
	var spawn *time.Time
	for _, line := range lines {
		if Field(line, "kind") != "spawn" || Field(line, "writer") != "trap" {
			continue
		}
		pid, ok := parsePID(Field(line, "pid"))
		if !ok || !alive(pid) {
			continue
		}
		parsed, ok := stamp(line)
		if !ok {
			continue
		}
		if spawn == nil || parsed.After(*spawn) {
			value := parsed
			spawn = &value
		}
	}
	var best *time.Time
	for _, line := range lines {
		if Field(line, "kind") != "heartbeat" {
			continue
		}
		parsed, ok := stamp(line)
		if !ok {
			continue
		}
		if spawn != nil && parsed.Before(*spawn) {
			continue
		}
		if best == nil || parsed.After(*best) {
			value := parsed
			best = &value
		}
	}
	if best != nil {
		return best
	}
	return spawn
}

// StalePanes returns pane → age in seconds for panes whose writer has gone silent past
// threshold.
//
// A pane with no record at all is absent: it is already UNRECORDED for having no spawn
// line, and giving it a second reason would only blur the two cases.
func StalePanes(records map[string][]string, alive func(int) bool, now time.Time, threshold time.Duration) map[string]int {
	out := make(map[string]int, len(records))
	for pane, lines := range records {
		seen := LastSeen(lines, alive)
		if seen == nil {
			continue
		}
		age := now.Sub(*seen)
		if age > threshold {
			out[pane] = int(age.Seconds())
		}
	}
	return out
}

// CoverageFor classifies the given manager sessions.
//
// managers is session id → name, panes is pane id → title, records is pane id → record
// lines. stale is StalePanes' output: a pane with a live spawn line but a silent writer
// is unrecorded too, and its line says which of the two failures it is.
func CoverageFor(
	managers map[string]string,
	panes map[string]string,
	records map[string][]string,
	alive func(int) bool,
	stale map[string]int,
) Coverage {
	result := Coverage{}
	sessionIDs := make([]string, 0, len(managers))
	for sid := range managers {
		sessionIDs = append(sessionIDs, sid)
	}
	sort.Strings(sessionIDs)
	for _, sid := range sessionIDs {
		name := managers[sid]
		pane, ok := ResolvePane(name, panes)
		if !ok {
			// ⚠️ A manager whose tab was retitled is still a manager with a pane. Without
			// this fallback it lands in unknown with no pane, and every consumer that keys
			// on pane — the keeper's watch set above all — silently watches nothing.
			pane, ok = ResolvePaneBySession(sid, records, alive)
		}
		if !ok {
			result.Unknown = append(result.Unknown, Row{SessionID: sid, Name: name})
			continue
		}
		age, hasAge := stale[pane]
		if HasLiveSpawn(records[pane], alive) && !hasAge {
			result.Recorded = append(result.Recorded, Row{SessionID: sid, Name: name, Pane: pane})
			continue
		}
		reason := "runs without the exit recorder (no live `kind=spawn` line)"
		if hasAge {
			reason = "runs with a silent exit recorder (last heartbeat " + strconv.Itoa(age) + " s old)"
		}
		result.Unrecorded = append(result.Unrecorded, Row{
			SessionID: sid,
			Name:      name,
			Pane:      pane,
			Line: "⚠️ UNRECORDED: " + Printable(name) + " — pane " + pane + ", session " +
				firstEight(sid) + " " + reason + "; its death would leave no record",
		})
	}
	return result
}

// UnknownLine renders the unknown count as an action line, and whether there is one.
func UnknownLine(result Coverage) (string, bool) {
	count := len(result.Unknown)
	if count == 0 {
		return "", false
	}
	names := make([]string, 0, count)
	for _, row := range result.Unknown {
		name := strings.TrimSpace(Printable(row.Name))
		if name == "" {
			name = firstEight(row.SessionID)
		}
		names = append(names, name)
	}
	return "⚠️ UNRECORDED unknown: " + strconv.Itoa(count) +
		" manager pane(s) unresolvable from `wezterm cli list` — " + strings.Join(names, ", "), true
}

// AllUnknown is every manager as unknown — the answer when the check itself cannot
// run.
func AllUnknown(managers map[string]string) Coverage {
	result := Coverage{}
	sessionIDs := make([]string, 0, len(managers))
	for sid := range managers {
		sessionIDs = append(sessionIDs, sid)
	}
	sort.Strings(sessionIDs)
	for _, sid := range sessionIDs {
		result.Unknown = append(result.Unknown, Row{SessionID: sid, Name: managers[sid]})
	}
	return result
}

// KeeperHealth returns the exit-observer keeper's own heartbeat state and age.
//
// state is `ok`, `stale`, or `absent`; an absent file is not ok, because a keeper that
// never ran looks exactly like one that stopped. The age is nil for absent.
func KeeperHealth(cfg Config, now time.Time, path string) (string, *int) {
	if path == "" {
		path = filepath.Join(cfg.storeDir(), "keeper-heartbeat")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "absent", nil
	}
	beatAt, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	if err != nil {
		// The Python's `float(handle.read().strip() or 0)` reads an empty file as 0,
		// which is "declared half a century ago" — absent is the honest answer here.
		if strings.TrimSpace(string(data)) == "" {
			return "absent", nil
		}
		return "absent", nil
	}
	age := int(float64(now.UnixNano())/1e9 - beatAt)
	if age <= KeeperStaleSeconds {
		return "ok", &age
	}
	return "stale", &age
}

// KeeperLine renders the keeper's state as an action line, and whether there is one.
func KeeperLine(state string, age *int) (string, bool) {
	switch state {
	case "ok":
		return "", false
	case "absent":
		return "⚠️ The exit-observer keeper has never written a heartbeat — nothing is re-arming " +
			"a dead writer, so every pane above can stay unrecorded indefinitely.", true
	default:
		value := 0
		if age != nil {
			value = *age
		}
		return "⚠️ The exit-observer keeper's heartbeat is " + strconv.Itoa(value) +
			" s old — if it has died, nothing is re-arming a dead writer and every pane above " +
			"stays unrecorded.", true
	}
}

// ReadRecords returns pane id → lines from the store. An absent store reads as empty.
//
// panes narrows the read to those pane ids; a nil slice reads the whole store, which is
// what a caller with no resolved set still gets.
//
// A torn write by the trap can leave invalid UTF-8, so bytes are read as-is rather than
// raised on — one damaged record must not blind the check to every other pane.
func ReadRecords(cfg Config, panes []string) map[string][]string {
	out := map[string][]string{}
	dir := cfg.storeDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	var wanted map[string]bool
	if panes != nil {
		wanted = make(map[string]bool, len(panes))
		for _, pane := range panes {
			wanted[pane] = true
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "pane-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		pane := name[len("pane-") : len(name)-len(".log")]
		if wanted != nil && !wanted[pane] {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		lines := make([]string, 0, 16)
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			lines = append(lines, strings.TrimSuffix(line, "\r"))
		}
		out[pane] = lines
	}
	return out
}

// LiveCoverage is CoverageFor over the live store.
//
// panesRead false (an unreadable `wezterm cli list`) makes every manager unknown — it
// cannot prove a pane either way.
func LiveCoverage(cfg Config, managers map[string]string, panes map[string]string, panesRead bool, now time.Time) Coverage {
	if !panesRead {
		return AllUnknown(managers)
	}
	alive := cfg.alive()
	// Resolve first, then read only the panes that resolved: CoverageFor looks up a
	// record by the pane it resolved, so a file for any other pane can never be
	// consulted.
	//
	// ⚠️ The narrowing is conditional, and that condition is load-bearing. When any
	// manager fails the title join, its `pane-<id>.log` is exactly the file that would
	// resolve it — CoverageFor's session fallback reads the session id out of that log.
	// Measured 2026-11-18: every manager failed the title join, so this read was the
	// difference between a watch set of 0 and of 12.
	resolved := make([]string, 0, len(managers))
	unresolved := false
	for _, name := range managers {
		if pane, ok := ResolvePane(name, panes); ok {
			resolved = append(resolved, pane)
		} else {
			unresolved = true
		}
	}
	var wanted []string
	if !unresolved {
		wanted = resolved
		if wanted == nil {
			wanted = []string{}
		}
	}
	records := ReadRecords(cfg, wanted)
	return CoverageFor(managers, panes, records, alive, StalePanes(records, alive, now, HeartbeatStaleSeconds*time.Second))
}

// firstEight is a session id's first eight characters.
func firstEight(sessionID string) string {
	if len(sessionID) <= 8 {
		return sessionID
	}
	return sessionID[:8]
}

// parsePID parses a bare positive integer, and whether it was one.
func parsePID(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	pid, err := strconv.Atoi(value)
	if err != nil {
		return 0, false
	}
	return pid, true
}

// rawStamp returns a record line's leading stamp string when it has the stamp's shape.
func rawStamp(line string) (string, bool) {
	head := line
	if index := strings.Index(line, "\t"); index >= 0 {
		head = line[:index]
	}
	if !rawStampRe.MatchString(head) {
		return "", false
	}
	return head, true
}

// stamp parses a record line's UTC timestamp.
func stamp(line string) (time.Time, bool) {
	head := line
	if index := strings.Index(line, "\t"); index >= 0 {
		head = line[:index]
	}
	parsed, err := time.ParseInLocation(stampLayout, head, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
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

// min returns the smaller of two ints.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
