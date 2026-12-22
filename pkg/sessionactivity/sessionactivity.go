// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionactivity classifies every live Claude session by whether it is
// actually working — the Go port of the installed `session-activity` script.
//
// Buckets (first match wins):
//
//	working       >= WorkCalls model calls in the window
//	light         1..WorkCalls-1 calls in the window
//	gated         no calls, and parked on the operator — either registry status
//	              `waiting`, or a background shell running under a panel whose
//	              last line was `👤 You:` (a waiting verb)
//	watching      no calls, a background shell running (`shell`), last closer
//	              names a machine wait (`⏰ Ends:`) — holds a slot only to poll
//	unclassified  no calls, a background shell running, but the last panel
//	              names neither `⏰ Ends:` nor `👤 You:`
//	idle          no calls, no background shell, nothing running
//	unknown       no transcript found
//
// The episode's first-closer timestamp is persisted per session id under
// `$SESSION_ACTIVITY_STATE` (default: watching.json under the Claude state dir)
// so the duration survives a transcript that rotates or disappears. Read-only over the fleet. Never prints
// command lines (MCP args can carry auth headers).
package sessionactivity

import (
	"bufio"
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
	"sync"
	"time"
	"unicode"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	// WorkCalls is the model-call count at which a session reads `working`.
	WorkCalls = 5
	// TailBytes bounds how much of a transcript tail is read.
	TailBytes = 8_000_000
	// PanelTail is how much of a turn's tail is searched for its state panel.
	// The panel is the last thing in the turn, so the nearest state line to the
	// end is the turn's own state; a wider window would start matching emoji
	// quoted in the turn's body.
	PanelTail = 800
	// DefaultWindowMin is the default activity window in minutes.
	DefaultWindowMin = 15
	// DefaultStateRelPath is the default per-session watching-state file,
	// relative to HOME.
	DefaultStateRelPath = ".claude/state/session-activity/watching.json"
)

// TestSessionPrefixes are the session-name prefixes the supervisor's own test
// suite and drills create. They are not work: no manager could close them and no
// operator wants them closed, so a census that counts them reports a population
// nobody can act on. Enumerated as prefixes — not one opaque regex — so a reader
// can say which session matched and why.
//
// ⚠️ The match is anchored at the START of the name. `claude-wrapper` itself
// begins with `claude-`, so an unanchored or substring test would exclude the
// real work session "The Supervisor Runs in Go Inside claude-wrapper, ...".
var TestSessionPrefixes = []string{
	"drill-work",
	"claude-wrapper",
	"claude-supervisor-",
}

// TestSessionNamePattern is the bare `claude-XX` rule — exactly two lowercase
// hex characters and nothing else. A prefix cannot express "exactly two", and
// the bare `claude-` prefix would swallow `claude-wrapper`.
const TestSessionNamePattern = `^claude-[0-9a-f]{2}$`

var testSessionNameRE = regexp.MustCompile(TestSessionNamePattern)

// IsTestSession reports whether name belongs to the supervisor's own test/drill
// harness.
//
// Deliberately separate from BucketFor: the bucket is a fact about the session's
// ACTIVITY, and "was this session spawned by the test suite" is a different fact
// about it. Folding the second into the first would make `idle` mean two things
// at once.
func IsTestSession(name string) bool {
	if name == "" {
		return false
	}
	for _, prefix := range TestSessionPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return testSessionNameRE.MatchString(name)
}

var stateMarkers = []struct {
	marker string
	name   string
}{
	{"🟡 WAITING", "watching"},
	{"🟢 ACTIVE", "working"},
	{"🔵 READY", "ready"},
	{"🔴 BLOCKED", "blocked"},
	{"⚪ DONE", "done"},
}

// PanelState returns which state a turn ended in, read from its own closer
// panel, or "" when the turn carries no panel at all (a plain work turn that
// wrote no state line). Reading the *last* marker line rather than testing for a
// substring keeps a turn that merely quotes `🟡 WAITING` in its body — a fleet
// table, a quoted closer — from being counted as a waiting closer.
func PanelState(text string) string {
	trimmed := strings.TrimRightFunc(text, unicode.IsSpace)
	runes := []rune(trimmed)
	if len(runes) > PanelTail {
		runes = runes[len(runes)-PanelTail:]
	}
	lines := splitLines(string(runes))
	for i := len(lines) - 1; i >= 0; i-- {
		s := strings.TrimSpace(lines[i])
		for _, m := range stateMarkers {
			if strings.HasPrefix(s, m.marker) {
				return m.name
			}
		}
	}
	return ""
}

// splitLines splits on the line boundaries the transcript panels use.
func splitLines(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

// Transcript returns the newest transcript file for sid under projectsDir, or ""
// when none exists.
func Transcript(projectsDir, sid string) string {
	pattern := filepath.Join(projectsDir, "*", sid+".jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return ""
	}
	best := ""
	var bestMod time.Time
	for _, match := range matches {
		info, statErr := os.Stat(match)
		if statErr != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestMod) {
			best = match
			bestMod = info.ModTime()
		}
	}
	return best
}

// transcriptIndex answers the newest transcript path for a session id from ONE
// listing of the projects tree, instead of one `filepath.Glob` per session.
//
// ⚠️ `Transcript` globs `<projects>/*/<sid>.jsonl`, which lists every project
// directory for every session — measured 2026-12-22 on the v0.584.0 300 s
// profile: `sessionactivity.Transcript` 0.73 s (47 % of
// `sessionactivity.JSON`) in `path/filepath.Glob` over ~451 directories and
// ~93k files. One listing serves every session in the run.
type transcriptIndex struct {
	// paths maps a session id to every matching `<projects>/<project>/<sid>.jsonl`
	// path, in the order filepath.Glob returns them (sorted).
	paths map[string][]string
}

// newTranscriptIndex lists the projects tree once. A project entry that cannot
// be read is skipped, the same as a glob that matched nothing there.
func newTranscriptIndex(projectsDir string) *transcriptIndex {
	index := &transcriptIndex{paths: map[string][]string{}}
	projects, err := os.ReadDir(projectsDir)
	if err != nil {
		return index
	}
	for _, project := range projects {
		// ⚠️ filepath.Glob's `*` matches dot-names too (unlike a shell); include
		// every project entry so the index agrees with Transcript.
		projectDir := filepath.Join(projectsDir, project.Name())
		files, readErr := os.ReadDir(projectDir)
		if readErr != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			sid := strings.TrimSuffix(name, ".jsonl")
			index.paths[sid] = append(index.paths[sid], filepath.Join(projectDir, name))
		}
	}
	return index
}

// path returns the newest matching transcript for sid, or "" when none exists —
// the same choice Transcript makes (newest mtime, first path on a tie).
func (i *transcriptIndex) path(sid string) string {
	if i == nil {
		return ""
	}
	best := ""
	var bestMod time.Time
	for _, match := range i.paths[sid] {
		info, statErr := os.Stat(match)
		if statErr != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestMod) {
			best = match
			bestMod = info.ModTime()
		}
	}
	return best
}

// parseTimestamp mirrors Python's `datetime.fromisoformat(value.replace("Z",
// "+00:00"))`, returning false when the value is missing or unparseable.
func parseTimestamp(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	normalized := strings.ReplaceAll(value, "Z", "+00:00")
	layouts := []string{
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02T15:04:05-07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// readState reads the persisted per-session first-closer timestamps. An
// unreadable or non-object file reads as empty.
func readState(path string) map[string]string {
	content, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	var raw map[string]any
	if unmarshalErr := json.Unmarshal(content, &raw); unmarshalErr != nil || raw == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(raw))
	for key, value := range raw {
		if s, ok := value.(string); ok {
			out[key] = s
		}
	}
	return out
}

// writeState persists the watching state, best effort: a state file we cannot
// write must never fail the reading.
//
// The temp file is created in the target directory with a unique name so two
// concurrent runs cannot clobber each other's staged file.
func writeState(path string, data map[string]string) {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o750)
	}
	content := renderStateJSON(data)
	tmp, err := os.CreateTemp(dir, ".session-activity-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// renderStateJSON renders the state file as Python's
// `json.dump(data, indent=1, sort_keys=True)` does: sorted keys, one-space
// indent, ASCII-escaped strings, no trailing newline.
func renderStateJSON(data map[string]string) []byte {
	if len(data) == 0 {
		return []byte("{}")
	}
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, key := range keys {
		b.WriteString(" ")
		b.WriteString(pyQuote(key))
		b.WriteString(": ")
		b.WriteString(pyQuote(data[key]))
		if i < len(keys)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}")
	return []byte(b.String())
}

// WatchingMinutes returns the minutes since the first `🟡 WAITING` closer of the
// current watching episode. nil means UNKNOWN, never 0: a session with no
// transcript and no persisted record has not been measured, and a 0 would read as
// a legal short wait.
func WatchingMinutes(firstISO *string, now time.Time) *int {
	if firstISO == nil {
		return nil
	}
	ts, ok := parseTimestamp(*firstISO)
	if !ok {
		return nil
	}
	minutes := int(now.Sub(ts).Minutes())
	if minutes < 0 {
		minutes = 0
	}
	return &minutes
}

// ScanResult is what one transcript scan found.
type ScanResult struct {
	Calls           int
	OutTok          int
	LastEnds        string
	LastYou         bool
	FirstWatching   *string
	LastPanel       string
	EndedByActivity bool

	// calls is every in-window assistant call the scan has seen, kept so an
	// incremental scan can recompute the sliding-window totals without
	// re-reading the whole tail.
	calls []scanCall
}

// scanCall is one counted assistant call: its timestamp truncated to 19
// characters (the form countCall compares against the cutoff) and its output
// tokens.
type scanCall struct {
	ts     string
	outTok int
}

// scanFingerprintBytes is how many bytes before the cached offset are compared
// against the file before resuming from it. A rewritten file whose bytes there
// changed resets the cache and rescans from scratch.
const scanFingerprintBytes = 64

// scanCacheEntry is one transcript's incremental scan state.
type scanCacheEntry struct {
	info        os.FileInfo
	offset      int64
	fingerprint []byte
	cutoffISO   string
	state       ScanResult
	lastUsed    time.Time
}

var (
	scanCacheMu sync.Mutex
	scanCache   = map[string]*scanCacheEntry{}
)

// cloneScanResult copies the mutable parts of a scan result.
func cloneScanResult(s ScanResult) ScanResult {
	out := s
	if s.FirstWatching != nil {
		first := *s.FirstWatching
		out.FirstWatching = &first
	}
	if len(s.calls) > 0 {
		out.calls = append([]scanCall(nil), s.calls...)
	}
	return out
}

// readFingerprint reads the up-to-64 bytes ending at offset.
func readFingerprint(file *os.File, offset int64) ([]byte, error) {
	if offset <= 0 {
		return nil, nil
	}
	start := offset - scanFingerprintBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, offset-start)
	if _, err := file.ReadAt(buf, start); err != nil {
		return nil, err
	}
	return buf, nil
}

// pruneScanCacheLocked drops entries not used for two hours once the cache
// holds more than 512 transcripts.
func pruneScanCacheLocked() {
	if len(scanCache) <= 512 {
		return
	}
	cutoff := time.Now().Add(-2 * time.Hour)
	for path, entry := range scanCache {
		if entry.lastUsed.Before(cutoff) {
			delete(scanCache, path)
		}
	}
}

// Scan reads the transcript tail and computes the session's call count and
// episode state.
//
// The episode rule is seeded with the start a previous run persisted, so a tail
// that has rotated past the opening `🟡 WAITING` panel keeps its episode instead
// of reading as unknown. ctx cancellation stops the scan between lines, so the
// caller's timeout bounds a slow read.
func Scan(ctx context.Context, path, cutoffISO string, priorWatching *string) (ScanResult, error) {
	scanCacheMu.Lock()
	defer scanCacheMu.Unlock()
	res := ScanResult{FirstWatching: priorWatching}
	file, err := os.Open(path)
	if err != nil {
		delete(scanCache, path)
		return res, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return res, err
	}
	size := info.Size()
	priorSet := priorWatching != nil
	prior := ""
	if priorSet {
		prior = *priorWatching
	}
	entry := scanCache[path]
	cacheValid := false
	if entry != nil && os.SameFile(entry.info, info) && size >= entry.offset &&
		entry.cutoffISO <= cutoffISO {
		// The next tick's priorWatching is this entry's own result, so compare
		// against what the caller is expected to pass; any other prior means a
		// fresh reader (or an external state writer) and a full rescan.
		expectedSet := entry.state.FirstWatching != nil
		expected := ""
		if expectedSet {
			expected = *entry.state.FirstWatching
		}
		if priorSet == expectedSet && prior == expected {
			if entry.offset == 0 {
				cacheValid = true
			} else if fp, fpErr := readFingerprint(file, entry.offset); fpErr == nil &&
				bytes.Equal(fp, entry.fingerprint) {
				cacheValid = true
			}
		}
	}
	var start int64
	discardPartial := false
	if cacheValid {
		res = cloneScanResult(entry.state)
		start = entry.offset
	} else {
		if size > TailBytes {
			start = size - TailBytes
		}
		// Discard the partial first line ONLY when the seek landed mid-file. Doing
		// it unconditionally dropped a real record from any transcript smaller than
		// TailBytes, which is invisible on production-sized files and made the
		// classifier's own fixtures unreadable. A boundary that lands exactly on a
		// line start keeps that complete record.
		if start > 0 {
			var prev [1]byte
			if _, err := file.ReadAt(prev[:], start-1); err != nil {
				return res, err
			}
			discardPartial = prev[0] != '\n'
		}
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return res, err
	}
	reader := bufio.NewReaderSize(file, 64*1024)
	consumed := start
	if discardPartial {
		skipped, readErr := reader.ReadBytes('\n')
		if readErr != nil && readErr != io.EOF {
			return res, readErr
		}
		if len(skipped) > 0 && skipped[len(skipped)-1] == '\n' {
			consumed += int64(len(skipped))
		}
	}
	cacheable := true
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			scanLine(line, cutoffISO, &res)
			if line[len(line)-1] == '\n' {
				consumed += int64(len(line))
			} else {
				// A trailing partial line is folded into this result (matching the
				// original scan) but not cached: the next scan re-reads it whole.
				cacheable = false
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return res, readErr
			}
			break
		}
	}
	finalizeCalls(&res, cutoffISO)
	if cacheable {
		if fp, fpErr := readFingerprint(file, consumed); fpErr == nil {
			scanCache[path] = &scanCacheEntry{
				info:        info,
				offset:      consumed,
				fingerprint: fp,
				cutoffISO:   cutoffISO,
				state:       cloneScanResult(res),
				lastUsed:    time.Now(),
			}
			pruneScanCacheLocked()
		}
	} else {
		delete(scanCache, path)
	}
	return res, nil
}

// finalizeCalls prunes calls older than the cutoff and recomputes the result's
// call count and output-token total.
func finalizeCalls(res *ScanResult, cutoffISO string) {
	kept := res.calls[:0]
	total := 0
	for _, call := range res.calls {
		if call.ts < cutoffISO {
			continue
		}
		kept = append(kept, call)
		total += call.outTok
	}
	res.calls = kept
	res.Calls = len(kept)
	res.OutTok = total
}

// scanLine folds one transcript record into the scan result.
func scanLine(line []byte, cutoffISO string, res *ScanResult) {
	record, ok := parseAssistantRecord(line)
	if !ok {
		return
	}
	msg, _ := record["message"].(map[string]any)
	if msg == nil {
		msg = map[string]any{}
	}
	// The last panel THIS message carried, if any — distinct from res.LastPanel,
	// which spans the whole tail. The episode rule below needs to know what this
	// one message said, not what the last panel in the file said.
	msgState := applyContent(msg, record, res)
	endEpisodeByActivity(res, msgState, record["timestamp"])
	countCall(msg, record["timestamp"], cutoffISO, res)
}

// parseAssistantRecord decodes one transcript line, refusing a non-assistant
// record or unparseable JSON.
func parseAssistantRecord(line []byte) (map[string]any, bool) {
	if !bytes.Contains(line, []byte(`"assistant"`)) {
		return nil, false
	}
	var record map[string]any
	if err := json.Unmarshal(line, &record); err != nil {
		return nil, false
	}
	if typ, _ := record["type"].(string); typ != "assistant" {
		return nil, false
	}
	return record, true
}

// applyContent walks the message's text blocks and returns the last panel state
// this message carried.
func applyContent(msg, record map[string]any, res *ScanResult) string {
	msgState := ""
	content, _ := msg["content"].([]any)
	for _, rawContent := range content {
		block, ok := rawContent.(map[string]any)
		if !ok {
			continue
		}
		if blockType, _ := block["type"].(string); blockType != "text" {
			continue
		}
		text, _ := block["text"].(string)
		if state := applyTextBlock(text, record, res); state != "" {
			msgState = state
		}
	}
	return msgState
}

// applyTextBlock folds one text block's panel and waiting-verb lines into res,
// returning the panel state it named (or "").
func applyTextBlock(text string, record map[string]any, res *ScanResult) string {
	state := PanelState(text)
	if state != "" {
		res.LastPanel = state
		if state == "watching" {
			openWatchingEpisode(res, record["timestamp"])
		} else {
			res.FirstWatching = nil
		}
	}
	if strings.Contains(text, "⏰ Ends:") {
		res.LastEnds = endsText(text)
		res.LastYou = false
	} else if strings.Contains(text, "👤 You:") {
		res.LastEnds = ""
		res.LastYou = true
	}
	return state
}

// openWatchingEpisode records the first closer of a watching episode. The span
// SC3 is measured on is per EPISODE: a watcher re-arm writes another `🟡 WAITING`
// panel, which must NOT reset it. A park that begins after an ended episode is a
// NEW episode: it is open again.
func openWatchingEpisode(res *ScanResult, rawTimestamp any) {
	if res.FirstWatching != nil {
		return
	}
	if ts, ok := rawTimestamp.(string); ok && ts != "" {
		tsCopy := ts
		res.FirstWatching = &tsCopy
	}
	res.EndedByActivity = false
}

// endEpisodeByActivity ends the episode on any assistant turn after it began
// that is NOT a `🟡 WAITING` panel: the session resumed and did something else.
// A re-arm panel is the state's own transcript write and must not end the
// episode, which is why msgState gates this.
func endEpisodeByActivity(res *ScanResult, msgState string, rawTimestamp any) {
	if res.FirstWatching == nil || msgState == "watching" {
		return
	}
	tsNow, tsNowOK := timestampOf(rawTimestamp)
	tsFirst, tsFirstOK := parseTimestamp(*res.FirstWatching)
	if tsNowOK && tsFirstOK && tsNow.After(tsFirst) {
		res.FirstWatching = nil
		res.EndedByActivity = true
	}
}

// countCall counts one in-window assistant record and its output tokens.
func countCall(msg map[string]any, rawTimestamp any, cutoffISO string, res *ScanResult) {
	tsStr, _ := rawTimestamp.(string)
	if len(tsStr) > 19 {
		tsStr = tsStr[:19]
	}
	if tsStr < cutoffISO {
		return
	}
	outTok := 0
	if usage, ok := msg["usage"].(map[string]any); ok {
		if tokens, ok := usage["output_tokens"].(float64); ok {
			outTok = int(tokens)
		}
	}
	res.calls = append(res.calls, scanCall{ts: tsStr, outTok: outTok})
}

// timestampOf extracts the record's timestamp string.
func timestampOf(value any) (time.Time, bool) {
	ts, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	return parseTimestamp(ts)
}

// endsText extracts the text after the first `⏰ Ends:` marker, trimmed, first
// line, at most 90 runes — the reference's `split("⏰ Ends:", 1)[1].strip()
// .splitlines()[0][:90]`.
func endsText(text string) string {
	parts := strings.SplitN(text, "⏰ Ends:", 2)
	if len(parts) < 2 {
		return ""
	}
	rest := strings.TrimSpace(parts[1])
	if rest == "" {
		return ""
	}
	lines := splitLines(rest)
	first := ""
	if len(lines) > 0 {
		first = lines[0]
	}
	runes := []rune(first)
	if len(runes) > 90 {
		runes = runes[:90]
	}
	return string(runes)
}

// BucketFor returns which bucket one session belongs in.
//
// Extracted so the rule is testable without a live fleet: the `you` branch was
// added after three `idle` sessions turned out to be holding a background shell
// under a READY panel.
func BucketFor(calls int, status, ends string, you bool) string {
	if calls >= WorkCalls {
		return "working"
	}
	if calls > 0 {
		return "light"
	}
	if status == "waiting" {
		return "gated"
	}
	if status == "shell" && you {
		// A background shell running under a panel that ended on `👤 You:` is
		// parked on the OPERATOR, not on a machine event.
		return "gated"
	}
	if status == "shell" && ends != "" {
		return "watching"
	}
	if status == "shell" {
		// A background shell we could not attribute to a machine wait OR to the
		// operator. It is NOT `idle` — something is running — and it is NOT
		// `watching` — the panel named no `⏰ Ends:`. It gets its own name so the
		// residual is a number a reader can see.
		return "unclassified"
	}
	return "idle"
}

// bucketOrder is the display and sort order of the buckets.
var bucketOrder = []string{
	"working",
	"light",
	"gated",
	"watching",
	"unclassified",
	"idle",
	"unknown",
}

func bucketIndex(bucket string) int {
	for i, name := range bucketOrder {
		if name == bucket {
			return i
		}
	}
	return len(bucketOrder)
}

// SessionRow is one session's activity reading.
type SessionRow struct {
	SID           string
	Name          string
	Status        string
	Bucket        string
	Calls         int
	OutTok        int
	QuietMin      *int
	WatchingMin   *int
	WatchingSince *string
	WaitsOn       *string
	TestSession   bool
}

// Result is one complete activity reading.
type Result struct {
	WindowMin                 int
	Sessions                  []SessionRow
	Counts                    map[string]int
	IdleTotal                 int
	IdleExcludingTestSessions int
	OutTokens                 int
}

// Registry is the live-session source. `pkg.SessionRegistry` satisfies it.
type Registry interface {
	Live(ctx context.Context) ([]pkg.RegistryEntry, error)
}

// Config injects the environment, clock, registry and output streams.
type Config struct {
	Env         func(string) string
	HomeDir     func() (string, error)
	Now         func() time.Time
	Registry    Registry
	ProjectsDir string
	StatePath   string
	Stdout      io.Writer
	Stderr      io.Writer
}

// DefaultConfig reads the real environment, registry and filesystem.
func DefaultConfig() Config {
	return Config{
		Env:      os.Getenv,
		HomeDir:  os.UserHomeDir,
		Now:      time.Now,
		Registry: pkg.NewSessionRegistry(""),
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
	}
}

// registryError is the refusal a registry read returns.
type registryError struct{ err error }

func (e registryError) Error() string { return e.err.Error() }
func (e registryError) Unwrap() error { return e.err }

// Collect reads every live session and builds the activity reading.
func Collect(ctx context.Context, windowMin int, cfg Config) (Result, error) {
	cfg = normalizeConfig(cfg)
	home, _ := cfg.HomeDir()
	projectsDir := cfg.ProjectsDir
	if projectsDir == "" {
		projectsDir = filepath.Join(home, ".claude", "projects")
	}
	statePath := cfg.StatePath
	if statePath == "" {
		if configured := cfg.Env("SESSION_ACTIVITY_STATE"); configured != "" {
			statePath = configured
		} else {
			statePath = filepath.Join(home, DefaultStateRelPath)
		}
	}
	entries, err := cfg.Registry.Live(ctx)
	if err != nil {
		return Result{}, registryError{err: err}
	}
	// The Python registry oracle returns its rows sorted by session id; sort
	// here so the stable bucket/token sort below is deterministic.
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].SessionID < entries[j].SessionID
	})

	now := cfg.Now()
	cutoff := time.Unix(now.Unix()-int64(windowMin)*60, 0).UTC().Format("2006-01-02T15:04:05")
	persisted := readState(statePath)
	// One listing of the transcript tree serves every session in this run: the
	// per-session filepath.Glob was 47 % of the run's CPU (see transcriptIndex).
	transcripts := newTranscriptIndex(projectsDir)
	nextState := map[string]string{}
	out := make([]SessionRow, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return Result{}, errors.Wrap(ctx, err, "session-activity scan cancelled")
		}
		row, next, hasNext, rowErr := buildRow(ctx, entry, now, cutoff, projectsDir, transcripts, persisted)
		if rowErr != nil {
			return Result{}, errors.Wrapf(ctx, rowErr, "session %s", entry.SessionID)
		}
		if hasNext {
			nextState[entry.SessionID] = next
		}
		out = append(out, row)
	}
	writeState(statePath, nextState)
	return summarize(out, windowMin), nil
}

// normalizeConfig fills the production defaults for nil fields.
func normalizeConfig(cfg Config) Config {
	if cfg.Env == nil {
		cfg.Env = os.Getenv
	}
	if cfg.HomeDir == nil {
		cfg.HomeDir = os.UserHomeDir
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Registry == nil {
		cfg.Registry = pkg.NewSessionRegistry("")
	}
	return cfg
}

// buildRow computes one session's row and the watching start to persist.
func buildRow(
	ctx context.Context,
	entry pkg.RegistryEntry,
	now time.Time,
	cutoff string,
	projectsDir string,
	transcripts *transcriptIndex,
	persisted map[string]string,
) (SessionRow, string, bool, error) {
	sid := entry.SessionID
	status := entry.Status
	if status == "" {
		status = "?"
	}
	name := entry.Name
	if name == "" {
		name = "-"
	}
	name = truncateRunes(name, 70)
	first, hasFirst := persisted[sid]
	var firstPtr *string
	if hasFirst {
		firstCopy := first
		firstPtr = &firstCopy
	}
	path := transcripts.path(sid)
	if path == "" && transcripts == nil {
		path = Transcript(projectsDir, sid)
	}
	if path == "" {
		// No transcript: fall back to the persisted record instead of reporting
		// nothing. Only a session with neither reads `unknown`.
		return SessionRow{
			SID:           sid,
			Name:          name,
			Status:        status,
			Bucket:        "unknown",
			WatchingMin:   WatchingMinutes(firstPtr, now),
			WatchingSince: firstPtr,
			TestSession:   IsTestSession(name),
		}, first, first != "", nil
	}
	scanned, scanErr := Scan(ctx, path, cutoff, firstPtr)
	if scanErr != nil {
		return SessionRow{}, "", false, scanErr
	}
	// `Scan` owns the whole episode rule, seeded with the start a previous run
	// persisted. The only thing buildRow adds is the distinction between "ended
	// by a panel" and "ended by activity", which both land on nil.
	firstOut := scanned.FirstWatching
	if scanned.EndedByActivity {
		firstOut = nil
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		return SessionRow{}, "", false, statErr
	}
	quiet := int(now.Sub(info.ModTime()).Minutes())
	bucket := BucketFor(scanned.Calls, status, scanned.LastEnds, scanned.LastYou)
	var waitsOn *string
	if bucket == "watching" && scanned.LastEnds != "" {
		ends := scanned.LastEnds
		waitsOn = &ends
	}
	row := SessionRow{
		SID:           sid,
		Name:          name,
		Status:        status,
		Bucket:        bucket,
		Calls:         scanned.Calls,
		OutTok:        scanned.OutTok,
		QuietMin:      &quiet,
		WatchingMin:   WatchingMinutes(firstOut, now),
		WatchingSince: firstOut,
		WaitsOn:       waitsOn,
		TestSession:   IsTestSession(name),
	}
	next := ""
	hasNext := false
	if firstOut != nil && *firstOut != "" {
		next, hasNext = *firstOut, true
	}
	return row, next, hasNext, nil
}

// summarize sorts the rows and computes the counts and token totals.
func summarize(out []SessionRow, windowMin int) Result {
	sort.SliceStable(out, func(i, j int) bool {
		oi, oj := bucketIndex(out[i].Bucket), bucketIndex(out[j].Bucket)
		if oi != oj {
			return oi < oj
		}
		return out[i].OutTok > out[j].OutTok
	})
	counts := make(map[string]int, len(bucketOrder))
	for _, bucket := range bucketOrder {
		counts[bucket] = 0
	}
	idleExcludingTest := 0
	totalTok := 0
	for _, row := range out {
		counts[row.Bucket]++
		if row.Bucket == "idle" && !row.TestSession {
			idleExcludingTest++
		}
		totalTok += row.OutTok
	}
	return Result{
		WindowMin:                 windowMin,
		Sessions:                  out,
		Counts:                    counts,
		IdleTotal:                 counts["idle"],
		IdleExcludingTestSessions: idleExcludingTest,
		OutTokens:                 totalTok,
	}
}

// JSON collects the activity reading and renders its JSON payload.
func JSON(ctx context.Context, windowMin int, cfg Config) ([]byte, error) {
	result, err := Collect(ctx, windowMin, cfg)
	if err != nil {
		return nil, err
	}
	return RenderJSON(result), nil
}

// truncateRunes keeps at most n runes of s.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// pyQuote renders s as Python's json.dumps with ensure_ascii=True does.
func pyQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04x`, r)
			case r < 0x7f:
				b.WriteRune(r)
			case r <= 0xffff:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				// Python encodes astral characters as a UTF-16 surrogate pair.
				adjusted := r - 0x10000
				high := 0xd800 + (adjusted >> 10)
				low := 0xdc00 + (adjusted & 0x3ff)
				fmt.Fprintf(&b, `\u%04x\u%04x`, high, low)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
