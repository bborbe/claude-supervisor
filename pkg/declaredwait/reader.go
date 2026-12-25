// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package declaredwait

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// Reader is a per-log caching declared-wait reader.
//
// DeclaredWaitIDs costs O(total log bytes) on a cold read — measured 2026-12-19
// at 4 036 logs / 197 MB — and the session census calls it once a minute. The
// reader keeps each log's time-independent wait candidate keyed by path and
// reuses it while the file's size and mtime are unchanged, so steady state reads
// only the logs that changed since the previous call.
//
// Freshness bound: every call stats each log, and a changed log is re-read on
// that same call. A log rewritten to the same byte length without advancing its
// mtime would be served stale — the same invalidation rule sweepgate's
// eventLogCache uses.
//
// The verdict is never cached: expiry depends on the caller's clock, so it is
// recomputed from the cached candidate on every call.
//
// Reader is safe for concurrent use.
type Reader struct {
	mu    sync.Mutex
	files map[string]*waitFile

	// readFile and stat are the filesystem seams a test counts through. Nil means
	// os.ReadFile / os.Stat.
	readFile func(path string) ([]byte, error)
	stat     func(path string) (os.FileInfo, error)
	// scanDir lists the state directory with size and mtime in one bulk pass, so
	// DeclaredWaitIDs pays one getattrlistbulk scan instead of a glob plus one
	// os.Stat per log. Nil means bulkdir.ScanDir.
	scanDir func(ctx context.Context, dir string) ([]bulkdir.Entry, error)
}

// waitFile is one log's cached fold.
type waitFile struct {
	size    int64
	modTime time.Time
	// candidate is the time-independent part of the log's current wait, and found
	// says whether the newest Stop record declares one at all. A found=false entry
	// is cached too: a log with no live wait is the common case and still saves a
	// re-read.
	candidate waitCandidate
	found     bool
}

// waitCandidate is a log's current wait with the time-dependent verdict left out.
type waitCandidate struct {
	ts        *float64
	lastTS    *float64
	ends      string
	mechanism string
}

// NewReader returns an empty caching reader.
func NewReader() *Reader {
	return &Reader{
		files:    map[string]*waitFile{},
		readFile: os.ReadFile,
		stat:     os.Stat,
	}
}

// defaultReader backs the package-level functions, so every in-process caller
// shares one cache without threading a Reader through.
var defaultReader = NewReader()

// DeclaredWait reports whether sid's newest `Stop` record carries a LIVE `⏰ Ends:`
// declaration. Live means verdict `declared`.
//
// A log that is missing, unreadable or malformed, or that holds no `Stop` record at
// all, is false.
func DeclaredWait(cfg Config, sid string) bool {
	return defaultReader.DeclaredWait(cfg, sid)
}

// DeclaredWaitIDs returns every session id whose newest `Stop` record declares a
// live `⏰ Ends:`, sorted.
//
// The whole-store form, for the renderers: they classify every live row at once and
// a per-session call would re-open the directory for each.
//
// ⚠️ The cost is O(total log bytes) on a cold read, and unbounded over a session's
// lifetime — the logs are append-only and never truncated, so a long-lived store
// only grows. The production consumers call this once per process, render, or
// session-census tick (the census bounds that read with its fleet-rows timeout).
// Unchanged logs are served from the Reader's cache.
func DeclaredWaitIDs(cfg Config) []string {
	return defaultReader.DeclaredWaitIDs(cfg)
}

// WaitRecord returns sid's current wait, and whether it declares one.
//
// It returns false — never an error — on a missing, unreadable or malformed log, or
// one holding no `Stop` record at all.
func WaitRecord(cfg Config, sid string) (Record, bool) {
	return defaultReader.WaitRecord(cfg, sid)
}

// ReadWait is WaitRecord for a caller that acts on "no wait": a log that exists but
// cannot be read is an error, never an absent declaration.
func ReadWait(cfg Config, sid string) (Record, bool, error) {
	if sid == "" || strings.ContainsAny(sid, `/\`) {
		return Record{}, false, nil
	}
	data, err := os.ReadFile(filepath.Join(StateDir(cfg.StateDir), sid+".events.jsonl"))
	if os.IsNotExist(err) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	candidate, found := candidateFromLog(data)
	if !found {
		return Record{}, false, nil
	}
	return candidate.record(sid, cfg), true, nil
}

// DeclaredWait is Reader.DeclaredWait: whether sid declares a live wait.
func (r *Reader) DeclaredWait(cfg Config, sid string) bool {
	record, ok := r.WaitRecord(cfg, sid)
	return ok && record.Verdict == VerdictDeclared
}

// DeclaredWaitIDs is Reader.DeclaredWaitIDs: every session id declaring a live
// wait, sorted.
func (r *Reader) DeclaredWaitIDs(cfg Config) []string {
	// Clean the base: filepath.Join and filepath.Glob both return cleaned paths,
	// so an override like "/tmp/state/" or "/tmp/a/../state" would never compare
	// equal to filepath.Dir(path) and its pruned entries would never be evicted.
	base := filepath.Clean(StateDir(cfg.StateDir))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureLocked()
	entries, err := r.scanDir(context.Background(), base)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool, len(entries))
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir || !strings.HasSuffix(entry.Name, ".events.jsonl") {
			continue
		}
		path := filepath.Join(base, entry.Name)
		seen[path] = true
		sid := strings.TrimSuffix(entry.Name, ".events.jsonl")
		candidate, found := r.candidateAt(path, entry.Size, entry.ModTime, entry.SizeKnown)
		if found && candidate.record(sid, cfg).Verdict == VerdictDeclared {
			out = append(out, sid)
		}
	}
	// Drop entries for logs that no longer exist under this directory, so a pruned
	// log vanishes on the next call and the cache does not grow forever.
	for path := range r.files {
		if filepath.Dir(path) == base && !seen[path] {
			delete(r.files, path)
		}
	}
	sort.Strings(out)
	return out
}

// WaitRecord is Reader.WaitRecord: sid's current wait and whether it declares one.
func (r *Reader) WaitRecord(cfg Config, sid string) (Record, bool) {
	// ⚠️ A sid is not a path. An id carrying a separator would read outside the
	// store; this is defence-in-depth rather than a live traversal.
	if sid == "" || strings.ContainsAny(sid, `/\`) {
		return Record{}, false
	}
	path := filepath.Join(StateDir(cfg.StateDir), sid+".events.jsonl")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureLocked()
	candidate, found := r.candidateLocked(path)
	if !found {
		return Record{}, false
	}
	return candidate.record(sid, cfg), true
}

// ensureLocked fills the zero-value defaults.
func (r *Reader) ensureLocked() {
	if r.files == nil {
		r.files = map[string]*waitFile{}
	}
	if r.readFile == nil {
		r.readFile = os.ReadFile
	}
	if r.stat == nil {
		r.stat = os.Stat
	}
	if r.scanDir == nil {
		r.scanDir = bulkdir.ScanDir
	}
}

// candidateLocked returns path's cached candidate, re-reading the log only when
// its size or mtime moved.
func (r *Reader) candidateLocked(path string) (waitCandidate, bool) {
	info, err := r.stat(path)
	if err != nil {
		delete(r.files, path)
		return waitCandidate{}, false
	}
	return r.candidateAt(path, info.Size(), info.ModTime(), true)
}

// candidateAt returns path's cached candidate for a version with the given size
// and mtime. A listing entry with no known size falls back to one stat.
func (r *Reader) candidateAt(
	path string,
	size int64,
	modTime time.Time,
	sizeKnown bool,
) (waitCandidate, bool) {
	if !sizeKnown {
		return r.candidateLocked(path)
	}
	if entry, ok := r.files[path]; ok &&
		entry.size == size && entry.modTime.Equal(modTime) {
		return entry.candidate, entry.found
	}
	data, err := r.readFile(path)
	if err != nil {
		delete(r.files, path)
		return waitCandidate{}, false
	}
	candidate, found := candidateFromLog(data)
	r.files[path] = &waitFile{
		size:      size,
		modTime:   modTime,
		candidate: candidate,
		found:     found,
	}
	return candidate, found
}

// record pairs the cached candidate with the caller's clock to produce the
// Record WaitRecord returned before the cache existed.
func (c waitCandidate) record(sid string, cfg Config) Record {
	ts := copyFloat(c.ts)
	lastTS := copyFloat(c.lastTS)
	nowSeconds := float64(cfg.now().UnixNano()) / 1e9
	clock, hasClock := latestClock(c.ends)
	// A card wait is pollable: its clock is when to re-check, not a deadline, so a
	// past clock does not expire it. An all-digit run is a number, not a card id, so
	// it is not exempt.
	cardWait := false
	for _, handle := range cardWaitRe.FindAllStringSubmatch(c.ends, -1) {
		if len(handle) > 1 && hexLetterRe.MatchString(handle[1]) {
			cardWait = true
			break
		}
	}
	expired := lastTS != nil &&
		nowSeconds-*lastTS > cfg.maxAge().Seconds() &&
		!(hasClock && clock > nowSeconds) &&
		!cardWait
	verdict := VerdictDeclared
	if expired {
		verdict = VerdictExpired
	}
	return Record{
		SessionID: sid,
		TS:        ts,
		LastTS:    lastTS,
		Ends:      c.ends,
		Verdict:   verdict,
		Mechanism: c.mechanism,
	}
}

// copyFloat returns an independent copy of value, or nil.
func copyFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	number := *value
	return &number
}

// eventLine is the narrow slice of one event-log line the fold reads.
//
// Decoding a whole line into map[string]any allocated a map and every field's
// value — including the long `detail` of open/close lines that are not `Stop`
// records — on a store measured at 197 MB. RawMessage keeps a non-string `detail`
// or `ts` from failing the line, matching the map decode's tolerance.
type eventLine struct {
	Event  string          `json:"event"`
	Detail json.RawMessage `json:"detail"`
	TS     json.RawMessage `json:"ts"`
}

// stopRecord is one parsed `Stop` record.
type stopRecord struct {
	detail string
	ts     *float64
}

// candidateFromLog folds one log's `Stop` records into its current wait
// candidate.
//
// A missing, unreadable or malformed log, or one holding no `Stop` record at all,
// is found=false. The fold matches the pre-cache readStops/WaitRecord pair line
// for line: a torn final line is skipped, a non-dict line is skipped, and only
// `event == "Stop"` records count.
func candidateFromLog(data []byte) (waitCandidate, bool) {
	var stops []stopRecord
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec eventLine
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			// A torn final line is expected, not exceptional: the hook appends while
			// this reads.
			continue
		}
		// ⚠️ A line that parses to a bare string or list is SKIPPED, not fatal to the
		// file: a non-dict would discard a valid Stop record already collected earlier
		// in the same log, flipping the session back to "not declared".
		if rec.Event != "Stop" {
			continue
		}
		stops = append(stops, stopRecord{
			detail: rawString(rec.Detail),
			ts:     rawNumber(rec.TS),
		})
	}
	return candidateFromStops(stops)
}

// candidateFromStops derives the newest Stop's wait and the trailing run of
// renders naming the same observable.
func candidateFromStops(stops []stopRecord) (waitCandidate, bool) {
	if len(stops) == 0 {
		return waitCandidate{}, false
	}
	newest := stops[len(stops)-1]
	if !HasEnds(newest.detail) {
		return waitCandidate{}, false
	}
	ends := EndsText(newest.detail)
	lastTS := newest.ts
	start := newest
	for index := len(stops) - 2; index >= 0; index-- {
		candidate := stops[index]
		if !HasEnds(candidate.detail) || !sameWait(EndsText(candidate.detail), ends) {
			break
		}
		start = candidate
	}
	ts := start.ts
	if ts == nil {
		ts = lastTS
	}
	mechanism := MechanismExternal
	if isSessionBound(ends) {
		mechanism = MechanismSessionBound
	}
	return waitCandidate{ts: ts, lastTS: lastTS, ends: ends, mechanism: mechanism}, true
}

// rawString decodes a JSON string field leniently: a non-string value reads as "".
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

// rawNumber decodes a JSON number field leniently.
//
// ⚠️ A non-numeric ts is nil, never 0. Zero is a real epoch (1970) and would make a
// record with no readable timestamp look like a wait declared half a century ago —
// the escalation would card it immediately on no evidence.
func rawNumber(raw json.RawMessage) *float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return &value
}
