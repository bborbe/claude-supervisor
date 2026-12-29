// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package parkevent is the park threshold and the one-watch-per-event store —
// ported from `scripts/park-event.py` with identical arguments, stdout and exit
// codes.
//
// Three facts decide whether a worker parks instead of holding a fleet slot for
// hours, and each of them used to live in prose or in a round's memory:
//
//   - THE THRESHOLD. A wait expected to end within ThresholdSeconds stays
//     resident under its watcher; anything longer parks. It is a constant here so
//     a doc, a step and a test all read the same number.
//   - THE EVENT KEY. Two sessions waiting on the same metric, image bump or
//     review each armed their own watcher. The key is written onto the TASK, not
//     only into this store, so a restarted round re-derives the watch from disk
//     instead of posting a second one.
//   - THE MEMBERSHIP. A watch is not a process: the fleet round asks this store
//     what is due. "One watch" means one entry carrying every session parked on
//     that key.
//
// THE RECORD. A park is only closable when the task page carries a
// `later (on …)` line; the fleet round reads a deferred row without one as
// `unverifiable` and never frees its slot. `register` writes that line itself,
// because a parking session that skipped the step held its slot for ever.
package parkevent

import (
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Exit codes, identical to the Python's.
const (
	// ExitOK — the verb succeeded.
	ExitOK = 0
	// ExitUsage — a usage or validation error.
	ExitUsage = 2
	// ExitMissing — no such watch.
	ExitMissing = 3
	// ExitStoreUnreadable — the watch store could not be read. Distinct from
	// ExitOK with nothing due: an unreadable store is not an empty one, and a
	// wake that reports it as empty records every parked row as abandoned.
	ExitStoreUnreadable = 4
)

// ThresholdSeconds is the single home of the park threshold. A worker whose only
// open items wait on a machine event expected to take longer than this parks and
// frees its slot.
const ThresholdSeconds = 15 * 60

// LivenessTimeout bounds the liveness probe a `due` line asks. The round is on a
// clock; the real probe answers in ~50 ms, so this is a ceiling, not an
// expectation.
const LivenessTimeout = 5 * time.Second

// Store states reported by StoreState.
const (
	// StoreReadable — the store was read, so "nothing due" is a real negative.
	StoreReadable = "readable"
	// StoreAbsent — the directory does not exist. On a fresh install that is the
	// ordinary "nothing has ever parked" state.
	StoreAbsent = "absent"
	// StoreUnreadable — the directory is there but cannot be listed. A fault.
	StoreUnreadable = "unreadable"
)

// Watch is one event key's record. Field names and JSON shape are the Python's,
// because `due --json` is consumed by the Go tick and was consumed by
// `park-nudge.py`.
type Watch struct {
	// Event is the human description the caller registered.
	Event string `json:"event"`
	// Slug is the stable filename token, `readable-<digest>`.
	Slug string `json:"slug"`
	// RecheckAt is the full ISO-8601 instant with offset. Never date-only: the
	// time of day is the whole point of a park re-check.
	RecheckAt string `json:"recheck_at"`
	// CreatedAt is when the watch was first registered.
	CreatedAt string `json:"created_at"`
	// Sessions are the parked members.
	Sessions []string `json:"sessions"`
	// Tasks maps session id → task name. `due` must name the TASK, because
	// `/supervisor:open --task "<name>"` is what resumes it.
	Tasks map[string]string `json:"tasks"`
	// ReparkCount is persisted because the parked session has exited by the time
	// the round re-checks; nothing else survives to count re-parks.
	ReparkCount int `json:"repark_count"`
	// Subject is the stable identity of the deferred subject — e.g.
	// "topic:AI Character Studio" or "task:Some Task". One watch per subject: a
	// register for the same subject reuses its record in place (same slug and
	// created_at, new event text and recheck instant) instead of minting a new
	// record under a slug derived from the new event text, which embeds the new
	// defer instant. Empty on records written before this field existed.
	Subject string `json:"subject,omitempty"`
	// WakeOn is the machine-checkable event that ends the wait before RecheckAt.
	// nil — every record written before the field existed, and every date-only or
	// free-text park — means only the clock wakes this watch.
	WakeOn *WakeOn `json:"wake_on,omitempty"`
	// FiredAt is when the daemon saw WakeOn happen. A fired watch is not probed
	// again until a session registers a structured event on it anew.
	FiredAt string `json:"fired_at,omitempty"`
	// FiredEvent names the occurrence that fired, so re-registering the same event
	// does not fire for that occurrence again.
	FiredEvent string `json:"fired_event,omitempty"`
}

// WatchMissingError reports that no watch file exists for a key. Distinct from an
// unreadable one: absence is the normal first-register case, while an unreadable
// record holds live memberships that must never be silently replaced.
type WatchMissingError struct {
	Key   string
	Known []string
}

// Error renders the Python's message, including the keys that DO exist — the
// commonest miss is a caller holding a slug or a wrong identifier, and a bare
// "no watch" reads as "nothing is parked" rather than "you passed the wrong key".
func (w WatchMissingError) Error() string {
	known := strings.Join(w.Known, ", ")
	if known == "" {
		known = "none"
	}
	return "no watch for event key '" + w.Key + "' (known: " + known + ")"
}

// ErrEmptyEventKey is returned by Slugify for a blank key. A sentinel rather than
// a `context.Background()`-built error: this is a pure function, and inventing a
// context to build a static message is the defect the `no-context-background-in-business-logic`
// rule exists to catch.
var ErrEmptyEventKey = stderrors.New("event key is empty — name the event, not 'waiting'")

// InstantError reports a re-check value that is not a full ISO-8601 instant.
//
// ⚠️ Date-only input is REFUSED rather than defaulted to midnight: the whole point
// of the park re-check is its time of day, and a silent midnight default is the
// truncation this store exists to remove — reintroduced at the write side, where
// it would be invisible.
type InstantError struct {
	// What names the flag or field being parsed, so the message is actionable.
	What string
	// Detail carries the value and the expected shape.
	Detail string
}

// Error renders `<what> <detail>`.
func (e InstantError) Error() string { return e.What + " " + e.Detail }

// DueWatch is one due watch as `due --json` prints it.
type DueWatch struct {
	Watch
	// Live is the liveness word per member: yes / no / unknown.
	Live map[string]string `json:"live"`
}

// DueStore is `due --json`'s top level.
//
// ⚠️ An object, not a bare list: a list cannot say whether the store was read, so
// an unreadable store and an empty one would render identically.
type DueStore struct {
	Store  string      `json:"store"`
	Reason string      `json:"reason"`
	Due    []*DueWatch `json:"due"`
}

var (
	dateOnlyPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	nonSlugPattern  = regexp.MustCompile(`[^a-z0-9]+`)
)

// Humanize renders a duration the way `threshold` prints it: `15m`, `2h`, `45s`.
func Humanize(seconds int) string {
	switch {
	case seconds%3600 == 0:
		return strconv.Itoa(seconds/3600) + "h"
	case seconds%60 == 0:
		return strconv.Itoa(seconds/60) + "m"
	default:
		return strconv.Itoa(seconds) + "s"
	}
}

// Slugify returns a stable filename for an event key without losing key
// distinctness.
//
// ⚠️ A plain `lower().replace(' ', '-')` collides two different keys onto one
// file ("metric a/b" and "metric a-b"), and a collision here silently merges two
// watches — the exact defect the store exists to prevent. The digest is therefore
// part of the name, not a fallback for long keys only.
func Slugify(key string) (string, error) {
	norm := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(key))), " ")
	if norm == "" {
		return "", ErrEmptyEventKey
	}
	readable := strings.Trim(nonSlugPattern.ReplaceAllString(norm, "-"), "-")
	if len(readable) > 48 {
		readable = readable[:48]
	}
	if readable == "" {
		readable = "event"
	}
	sum := sha256.Sum256([]byte(norm))
	return readable + "-" + hex.EncodeToString(sum[:])[:8], nil
}

// ParseInstant parses a full ISO-8601 instant with an offset, or refuses.
//
// ⚠️ Date-only input is REFUSED rather than defaulted to midnight: the whole
// point of the park re-check is its time of day, and a silent midnight default is
// the truncation this store exists to remove — reintroduced at the write side,
// where it would be invisible.
func ParseInstant(raw string, what string) (time.Time, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return time.Time{}, InstantError{What: what, Detail: "is empty"}
	}
	if dateOnlyPattern.MatchString(text) {
		return time.Time{}, InstantError{What: what, Detail: "is date-only ('" + text + "') — a park re-check " +
			"needs a time and an offset, e.g. " + text + "T02:00:00+01:00"}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, InstantError{What: what, Detail: "is not ISO-8601 ('" + text + "') — expected " +
		"e.g. 2026-11-02T02:00:00+01:00"}
}

// Iso renders an instant the way the Python's `isoformat(timespec="seconds")`
// does: seconds precision, offset preserved.
func Iso(instant time.Time) string {
	return instant.Format("2006-01-02T15:04:05-07:00")
}

// IsFuture reports whether this re-check actually defers the row.
//
// A past instant is not a park — the row is due, and a `later (on …)` line naming
// it would tell the round the wait is still running when it is not.
func IsFuture(recheck string, now time.Time) bool {
	parsed, err := ParseInstant(recheck, "recheck")
	if err != nil {
		return false
	}
	return parsed.After(now)
}

// RecordText is the park's own record without the dated bullet prefix that
// `vault-cli log append` adds — the text written to the page's log file.
func RecordText(key string, action string) string {
	return "later (on " + key + "): " + action
}

// RecordLine is the park's own record as a markdown bullet line.
func RecordLine(key string, action string) string {
	return "- " + RecordText(key, action)
}

// DefaultAction is what replaces the session's live watcher when the caller names
// no `--action`.
func DefaultAction(recheck string) string {
	return "the defer_date re-check at " + recheck + " — the fleet round re-opens this row"
}
