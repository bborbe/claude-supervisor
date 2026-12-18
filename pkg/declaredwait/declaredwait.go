// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package declaredwait is the declared-wait reader — session ids whose newest
// `Stop` record declares `⏰ Ends:`.
//
// Ported from `scripts/declared-wait.py`.
//
// ⚠️ The marker is a CONTRACT, not a text heuristic. `~/.claude/CLAUDE.md`
// § Async State Closer scopes `⏰ Ends:` to the 🟡 WAITING panel alone — the one
// state whose validity rule is *a machine produces the change*. Deliberately NOT
// `⏰ Next:`, the general-purpose forward pointer, which appears on rows waiting on
// nothing at all.
//
// ⚠️ The NEWEST `Stop` record is the rule. The log is append-only, so an older
// `⏰ Ends:` outlives the wait it declared and would pin the row forever.
//
// ⚠️ A well-formed but STALE declaration is the expensive case: if a declared wake
// never fires and the session writes no later `Stop` record, the newest record keeps
// carrying the marker and every consumer suppresses on it indefinitely. The `Stop`
// record's own `ts` is when the wait was rendered, so every declaration gets a
// verdict and only `declared` suppresses:
//
//   - `declared` — re-rendered within MaxAge, naming a clock still in the future, or
//     naming a card (a card wait's clock is a re-check time, not a deadline).
//   - `expired` — not re-rendered for MaxAge, naming no future clock and no card.
//
// ⚠️ Two clocks. `LastTS` is the newest render and drives the re-check. `TS` is when
// the CURRENT wait began — the first `Stop` of the trailing run whose `⏰ Ends:`
// names the same observable (compared with volatile tokens stripped, so a re-render
// with a new ETA is the same wait). Were `TS` the newest render, every hourly
// re-park would reset the 24 h escalation clock and a dead wait would never be
// carded.
//
// ⚠️ A `Stop` record is a rendered closer panel, never a raised gate — the same
// discriminator who-needs-me's `is_open_gate()` reads to reach the OPPOSITE
// conclusion. A session that is genuinely gated is therefore never claimed here.
//
// ⚠️ A failed read is not a negative. A missing, unreadable or torn log leaves the
// session absent from the set, which is the safe direction: every consumer uses this
// to REMOVE a false stuck/problem/nudge verdict.
package declaredwait

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// EndsMarker is the contract's marker.
const EndsMarker = "⏰ Ends:"

// DefaultMaxAge is how long a declaration stays live without a re-render.
const DefaultMaxAge = 3600 * time.Second

// Verdicts.
const (
	// VerdictDeclared suppresses the nudge.
	VerdictDeclared = "declared"
	// VerdictExpired is not a wait: the session is re-driven.
	VerdictExpired = "expired"
)

// Mechanisms.
const (
	// MechanismSessionBound names a wake living inside the session.
	MechanismSessionBound = "session-bound"
	// MechanismExternal names a wait on something outside the session.
	MechanismExternal = "external"
)

// sessionBoundRe mirrors the operator's global closer rule (§ Async State Closer).
// Widen both.
//
// The background-task-id alternative (`\bb[a-z0-9]{8}\b` with at least one non-hex
// letter) is taskIDRe below: RE2 has no lookahead, so the two conditions are checked
// separately rather than in one pattern.
var sessionBoundRe = regexp.MustCompile(
	`(?i)\b(?:Monitor\b|ScheduleWakeup|CronCreate|run_in_background` +
		`|\bbackground\s+(?:bash|shell|task|watcher|poll|sub-?agent)\b` +
		`|\bbg\s+(?:bash|shell|task|watcher)\b|\bharness\s+tasks?\b)`,
)

// taskIDRe matches a Claude Code background-task id: `b` + 8 lower-case
// alphanumerics. The non-hex-letter condition is applied by isBackgroundTaskID, so a
// short commit SHA never matches.
var taskIDRe = regexp.MustCompile(`(?i)\bb[a-z0-9]{8}\b`)

// hexLetterRe reports whether a run carries a letter beyond hex.
var hexLetterRe = regexp.MustCompile(`(?i)[a-f]`)

// cardWaitRe matches a card wait. A card wait's clock is a RE-CHECK TIME, not a
// deadline: the observable is "the card is answered (pollable)" and the ISO time
// only says when to poll again, so a past clock must not expire a card wait.
//
// Keyed on the word `card` / `item` / `poll`, optionally backticked, followed by a
// hex id. Never bare hex — a commit SHA is 7-40 hex, and hexLetterRe rejects an
// all-digit run (a count, not a store id).
var cardWaitRe = regexp.MustCompile(
	"(?i)(?:\\b(?:card|item)(?:[ _-]?id)?|\\bpoll)\\b[\\s:#`'\"]*([0-9a-f]{8,})\\b",
)

// clockRe matches an ISO date or datetime in the slot.
var clockRe = regexp.MustCompile(
	`(\d{4}-\d{2}-\d{2})(?:[T ](\d{2}:\d{2})(?::\d{2})?(Z|[+-]\d{2}:?\d{2})?)?`,
)

// volatileRe matches tokens that change between renders of ONE wait — clock times,
// dates, ETAs, ages, durations. Everything else (a PR number, a version, an id)
// names the observable and must still distinguish two waits: `PR #753` and
// `PR #754` are different waits.
var volatileRe = regexp.MustCompile(
	`(?i)\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?)?` +
		`|~?\s*\b\d{1,2}:\d{2}(?::\d{2})?\b` +
		`|~?\s*\d+(?:\.\d+)?\s*(?:ms|s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?|d|days?)\b` +
		`|~\s*\d+`,
)

var whitespaceRe = regexp.MustCompile(`\s+`)

// Record is one session's current wait.
type Record struct {
	// SessionID is the session the record belongs to.
	SessionID string
	// TS is when this wait BEGAN, in epoch seconds, or nil when unreadable.
	TS *float64
	// LastTS is the newest render, in epoch seconds, or nil when unreadable.
	LastTS *float64
	// Ends is the text after the `⏰ Ends:` marker.
	Ends string
	// Verdict is VerdictDeclared or VerdictExpired.
	Verdict string
	// Mechanism is MechanismSessionBound or MechanismExternal.
	Mechanism string
}

// Config are the reader's inputs. A zero value reads the operator's own store.
type Config struct {
	// StateDir is the attention state directory; default ATTENTION_STATE_DIR, then
	// `~/.claude/state/attention`.
	StateDir string
	// MaxAge is how long a declaration stays live without a re-render; default
	// SUPERVISOR_WAIT_MAX_AGE_S, then 3600 s.
	MaxAge time.Duration
	// Now is the clock; the zero value means time.Now.
	Now time.Time
}

// StateDir resolves the attention state directory.
func StateDir(override string) string {
	if override != "" {
		return override
	}
	if env := os.Getenv("ATTENTION_STATE_DIR"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "~/.claude/state/attention"
	}
	return filepath.Join(home, ".claude", "state", "attention")
}

// maxAge resolves the staleness bound.
func (c Config) maxAge() time.Duration {
	if c.MaxAge > 0 {
		return c.MaxAge
	}
	if env := os.Getenv("SUPERVISOR_WAIT_MAX_AGE_S"); env != "" {
		if seconds, err := strconv.ParseFloat(env, 64); err == nil && seconds > 0 {
			return time.Duration(seconds * float64(time.Second))
		}
	}
	return DefaultMaxAge
}

// now resolves the clock.
func (c Config) now() time.Time {
	if !c.Now.IsZero() {
		return c.Now
	}
	return time.Now()
}

// DeclaredWait reports whether sid's newest `Stop` record carries a LIVE `⏰ Ends:`
// declaration. Live means verdict `declared`.
//
// A log that is missing, unreadable or malformed, or that holds no `Stop` record at
// all, is false.
func DeclaredWait(cfg Config, sid string) bool {
	record, ok := WaitRecord(cfg, sid)
	return ok && record.Verdict == VerdictDeclared
}

// DeclaredWaitIDs returns every session id whose newest `Stop` record declares a
// live `⏰ Ends:`, sorted.
//
// The whole-store form, for the renderers: they classify every live row at once and
// a per-session call would re-open the directory for each.
//
// ⚠️ The cost is O(total log bytes), and unbounded over a session's lifetime — the
// logs are append-only and never truncated, so a long-lived store only grows. The
// production consumers call this once per process, render, or session-census tick
// (the census bounds that read with its fleet-rows timeout).
func DeclaredWaitIDs(cfg Config) []string {
	base := StateDir(cfg.StateDir)
	paths, err := filepath.Glob(filepath.Join(base, "*.events.jsonl"))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		sid := strings.TrimSuffix(filepath.Base(path), ".events.jsonl")
		if DeclaredWait(cfg, sid) {
			out = append(out, sid)
		}
	}
	sort.Strings(out)
	return out
}

// WaitRecord returns sid's current wait, and whether it declares one.
//
// It returns false — never an error — on a missing, unreadable or malformed log, or
// one holding no `Stop` record at all.
func WaitRecord(cfg Config, sid string) (Record, bool) {
	// ⚠️ A sid is not a path. An id carrying a separator would read outside the
	// store; this is defence-in-depth rather than a live traversal.
	if sid == "" || strings.ContainsAny(sid, `/\`) {
		return Record{}, false
	}
	path := filepath.Join(StateDir(cfg.StateDir), sid+".events.jsonl")
	stops, ok := readStops(path)
	if !ok || len(stops) == 0 {
		return Record{}, false
	}
	newest := stops[len(stops)-1]
	detail, _ := newest["detail"].(string)
	if !HasEnds(detail) {
		return Record{}, false
	}
	ends := EndsText(detail)
	lastTS := asNumber(newest["ts"])
	start := newest
	for index := len(stops) - 2; index >= 0; index-- {
		candidate := stops[index]
		candidateDetail, _ := candidate["detail"].(string)
		if !HasEnds(candidateDetail) || !sameWait(EndsText(candidateDetail), ends) {
			break
		}
		start = candidate
	}
	ts := asNumber(start["ts"])
	if ts == nil {
		ts = lastTS
	}
	nowSeconds := float64(cfg.now().UnixNano()) / 1e9
	clock, hasClock := latestClock(ends)
	// A card wait is pollable: its clock is when to re-check, not a deadline, so a
	// past clock does not expire it. An all-digit run is a number, not a card id, so
	// it is not exempt.
	cardWait := false
	for _, handle := range cardWaitRe.FindAllStringSubmatch(ends, -1) {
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
	mechanism := MechanismExternal
	if isSessionBound(ends) {
		mechanism = MechanismSessionBound
	}
	return Record{
		SessionID: sid,
		TS:        ts,
		LastTS:    lastTS,
		Ends:      ends,
		Verdict:   verdict,
		Mechanism: mechanism,
	}, true
}

// readStops returns every `Stop` record in one session's log, and whether the log
// could be read at all.
func readStops(path string) ([]map[string]any, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var stops []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			// A torn final line is expected, not exceptional: the hook appends while
			// this reads.
			continue
		}
		// ⚠️ A line that parses to a bare string or list is SKIPPED, not fatal to the
		// file: a non-dict would discard a valid Stop record already collected earlier
		// in the same log, flipping the session back to "not declared".
		if rec == nil {
			continue
		}
		if event, _ := rec["event"].(string); event == "Stop" {
			stops = append(stops, rec)
		}
	}
	return stops, true
}

// EndsText returns the text after the `⏰ Ends:` marker, stripped. "" when there is
// none.
//
// ⚠️ The absent-marker guard is load-bearing: slicing from `-1 + len(marker)` yields
// a tail of the string that has nothing to do with `⏰ Ends:` — so a closer like
// `approve: start subtask 3` would "declare" `start subtask 3`.
func EndsText(detail string) string {
	index := strings.Index(detail, EndsMarker)
	if index < 0 {
		return ""
	}
	return strings.TrimSpace(detail[index+len(EndsMarker):])
}

// HasEnds reports whether a `Stop` record's detail carries a NON-EMPTY `⏰ Ends:`
// slot.
//
// ⚠️ A non-string detail is "no declaration", never an exception.
func HasEnds(detail string) bool {
	return EndsText(detail) != ""
}

// isSessionBound reports whether the slot names a wake living inside the session.
func isSessionBound(ends string) bool {
	if sessionBoundRe.MatchString(ends) {
		return true
	}
	for _, candidate := range taskIDRe.FindAllString(ends, -1) {
		if isBackgroundTaskID(candidate) {
			return true
		}
	}
	return false
}

// isBackgroundTaskID applies the non-hex-letter condition the Python expressed as a
// lookahead: at least one character beyond hex, so a short commit SHA never matches.
func isBackgroundTaskID(candidate string) bool {
	body := strings.ToLower(candidate)
	if len(body) < 9 {
		return false
	}
	for _, r := range body[1:] {
		if r >= 'g' && r <= 'z' {
			return true
		}
	}
	return false
}

// latestClock returns the latest ISO date/datetime the slot names, as epoch seconds.
//
// A bare date means the END of that local day — `defer_date: 2026-11-11` resurfaces
// the task that day, so the wait holds through it. A datetime with no offset is
// local.
func latestClock(text string) (float64, bool) {
	var best float64
	found := false
	for _, match := range clockRe.FindAllStringSubmatch(text, -1) {
		date := match[1]
		hourMinute := match[2]
		zone := match[3]
		var parsed time.Time
		if hourMinute == "" {
			day, err := time.ParseInLocation("2006-01-02", date, time.Local)
			if err != nil {
				continue
			}
			parsed = day.Add(24 * time.Hour)
		} else {
			location, layout := clockLocation(zone)
			// ⚠️ The offset must be part of the VALUE, not only of the layout. A layout
			// carrying `-07:00` against an input without it parses as an error, which
			// used to fall through to `continue` — so every declaration naming an
			// offset datetime (`… 2027-01-01T10:00+02:00`, the shape the Python's own
			// test pins as `declared`) read as naming no clock at all and flipped a live
			// wait to `expired`.
			value, err := time.ParseInLocation(layout, date+"T"+hourMinute+clockZoneSuffix(zone), location)
			if err != nil {
				continue
			}
			parsed = value
		}
		seconds := float64(parsed.Unix())
		if !found || seconds > best {
			best = seconds
			found = true
		}
	}
	return best, found
}

// clockZoneSuffix is the zone token as it must appear in a datetime VALUE: `+0200`
// becomes `+02:00`, and `Z` stays `Z`.
func clockZoneSuffix(zone string) string {
	if zone == "" {
		return ""
	}
	if zone == "Z" {
		return "Z"
	}
	if len(zone) == 5 {
		return zone[:3] + ":" + zone[3:]
	}
	return zone
}

// clockLocation maps a zone token to the location and layout its datetime parses in.
func clockLocation(zone string) (*time.Location, string) {
	switch {
	case zone == "":
		return time.Local, "2006-01-02T15:04"
	case zone == "Z":
		// `Z07:00` accepts both a literal `Z` and a numeric offset, so the appended
		// suffix parses either way.
		return time.UTC, "2006-01-02T15:04Z07:00"
	default:
		normalized := zone
		if len(zone) == 5 {
			// `+0200` -> `+02:00`
			normalized = zone[:3] + ":" + zone[3:]
		}
		location, err := time.Parse("-07:00", normalized)
		if err != nil {
			return time.Local, "2006-01-02T15:04"
		}
		return location.Location(), "2006-01-02T15:04-07:00"
	}
}

// sameWait reports whether two `⏰ Ends:` texts name the same observable, with
// clock/ETA/duration tokens ignored.
func sameWait(a, b string) bool {
	return normalizeWait(a) == normalizeWait(b)
}

// normalizeWait strips volatile tokens and collapses whitespace.
func normalizeWait(text string) string {
	stripped := volatileRe.ReplaceAllString(text, "")
	return strings.ToLower(strings.TrimSpace(whitespaceRe.ReplaceAllString(stripped, " ")))
}

// asNumber returns value as a float, or nil.
//
// ⚠️ A non-numeric ts is nil, never 0. Zero is a real epoch (1970) and would make a
// record with no readable timestamp look like a wait declared half a century ago —
// the escalation would card it immediately on no evidence.
func asNumber(value any) *float64 {
	switch typed := value.(type) {
	case float64:
		number := typed
		return &number
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return nil
		}
		return &parsed
	}
	return nil
}
