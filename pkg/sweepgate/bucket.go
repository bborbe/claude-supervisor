// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"regexp"
	"strings"
	"time"
)

// The three liveness verdicts a row can carry.
const (
	LivenessLive   = "live"
	LivenessParked = "parked"
	LivenessNone   = "none"
)

// buckets maps a definitive status to its label and bucket key.
//
// An aborted task is an overlay on `done`, not a bucket of its own: it keeps the
// glyph and the tally and carries a ` · aborted` suffix.
var buckets = map[string][2]string{
	"completed": {"✅ done", "done"},
	"aborted":   {"✅ done · aborted", "done"},
	"hold":      {"⏸️ blocked/hold", "hold"},
	"backlog":   {"—", "backlog"},
}

// nonSpawableRoles are the roles that are not spawn targets: a manager does not
// spawn managers, and a human's work is not a delegate's.
var nonSpawableRoles = map[string]bool{"human": true, "manager": true}

// deferOverlayExempt are the definitive dispositions the deferred overlay must not
// override. `waiting` is exempt because a raised gate must never be hidden by a
// defer date.
var deferOverlayExempt = map[string]bool{
	"done": true, "hold": true, "backlog": true, "waiting": true,
}

// Glyphs is the bucket key -> icon map. Every key Classify can return must appear
// here and in BucketOrder.
var Glyphs = map[string]string{
	"progressing":  "🔄",
	"waiting":      "⌛",
	"approval":     "⌛",
	"unregistered": "⌛",
	"external":     "⌛",
	"declared":     "⌛",
	"hold":         "⏸️",
	"problem":      "⚠️",
	"orphaned":     "⚠️",
	"ready":        "🚀",
	"yours":        "👤",
	"done":         "✅",
	"backlog":      "◦",
	"other":        "—",
	"upstream":     "⏸️",
}

// BucketOrder is the marker's ordering. A key present in Glyphs but absent here
// is counted and then silently dropped from the marker, so both maps stay in step.
var BucketOrder = []string{
	"progressing",
	"waiting",
	"approval",
	"unregistered",
	"external",
	"declared",
	"hold",
	"problem",
	"orphaned",
	"ready",
	"yours",
	"done",
	"backlog",
	"upstream",
	"other",
}

// deferDateRe matches the date prefix of either stored shape: the bare
// `YYYY-MM-DD` and the RFC3339 datetime vault-cli writes unquoted.
var deferDateRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})`)

// deferDayRe matches the two DAY-granular shapes in full: the bare date, and the
// midnight-UTC datetime vault-cli rewrites an unquoted date to. It mirrors
// `_DATE_ONLY` and `_MIDNIGHT_UTC` in claude-supervisor's `scripts/defer-date.py`.
var deferDayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:[T ]00:00(?::00(?:\.0+)?)?Z)?$`)

// deferLocalLayouts are the datetime shapes with no offset, read as local
// wall-clock time.
var deferLocalLayouts = []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"}

// Bucket renders one row's status cell and bucket key.
//
// The hold overlay is applied FIRST and unconditionally: a hold is an operator
// statement about the session and must read as held whatever else the row says.
// The deferred overlay changes the label and leaves the key alone, and is
// suppressed for a definitive disposition.
func Bucket(now time.Time, holds map[string]Hold, t Task) (string, string) {
	label, key := Classify(now, t)
	// Read t.Session only, never the id set: the reference records that reading
	// the raw frontmatter key here compiles, runs and is inert.
	if held, ok := HeldLabel(now, holds, t.Session); ok {
		return held, key
	}
	if DeferredOverlay(now, t, key) {
		return "⏸️ deferred", key
	}
	return label, key
}

// DeferredOverlay reports whether Bucket's deferred overlay applies to a row
// whose bucket key is key: a future defer_date on a row with no definitive
// disposition.
//
// It is exported so a consumer that needs the overlay as a FACT reads Bucket's own
// rule rather than matching the rendered label or copying the exempt set.
func DeferredOverlay(now time.Time, t Task, key string) bool {
	return !deferOverlayExempt[key] && IsDeferred(now, t)
}

// Classify is the ordinary bucket precedence, before the overlays.
//
// The order is the contract: each placement has a recorded false positive behind
// it. Do not reorder to tidy it.
func Classify(now time.Time, t Task) (string, string) {
	if pair, ok := buckets[t.Status]; ok {
		return pair[0], pair[1]
	}
	// A raised gate IS the worker asking the human. The open gate is read
	// regardless of liveness: a gate left open by a dead session still waits on
	// the operator (the reader's waiting-on-human is liveness-independent).
	if t.Phase == "human_review" || t.FeedGate {
		return "⌛ waiting-on-human", "waiting"
	}
	// A parked worker is waiting on a human, sharper than any work state — but a
	// row whose turn ended with a machine-watched wait declaration is
	// waiting-external, not waiting-on-human: the registry's transient `waiting`
	// status is not a raised gate (the runbook: confirm the gate). A genuinely
	// gated row has ExternalWait false (ApplyExternalWaits clears it on FeedGate).
	if t.Liveness == LivenessParked && !t.ExternalWait {
		return "⌛ waiting-on-human", "waiting"
	}
	// `todo` is the operator's approval boundary: unapproved work is not ready.
	if t.Phase == "todo" && !t.OperatorFlagged {
		return "⌛ waiting-approval", "approval"
	}
	// A stopped worker with a machine-watched wait: must beat in_flight.
	if t.ExternalWait {
		return "⌛ waiting-external", "external"
	}
	// Mid-tool-call work: must beat both the park cell and stuck.
	if t.InFlight {
		return "🔄 progressing", "progressing"
	}
	// A declared wait is quiet, not stalled: must beat the park cell and stuck.
	if t.DeclaredWaitActive {
		return "⌛ waiting-declared", "declared"
	}
	// A live owner parked on an unregistered gate: beats stuck, after approval.
	if t.UnregisteredPark {
		return "⌛ parked-on-unregistered-gate", "unregistered"
	}
	// The role carve-out is phase-independent: it must beat stuck and the offer.
	if isYours(t) {
		return "👤 YOURS", "yours"
	}
	// An ownerless in_progress row with a recorded session id is orphaned: the
	// worker died mid-work. It is never progressing and never stuck (the reader's
	// rule: "an ownerless in_progress row is NEVER progressing"), so this arm
	// sits before the stuck check and before the progressing fallthrough. An
	// empty id set is NOT orphaned — that row never had an owner (the runbook's
	// Orphaned exemption); a role'd row was claimed by the carve-out above.
	if isOrphaned(t) {
		return "⚠️ ORPHANED", "orphaned"
	}
	// Stuck is suppressed for a row held from outside: waiting is not stalled.
	if t.Stuck && !IsWaiting(now, t) {
		return "⚠️ problem", "problem"
	}
	if isOffer(t) {
		return offerCell(t)
	}
	if t.Status == "in_progress" {
		return "🔄 progressing", "progressing"
	}
	return "—", "other"
}

// isYours reports the non-spawnable-role carve-out. A live owner is being worked,
// so it keeps `progressing`; a genuinely blocked row is named better as blocked.
func isYours(t Task) bool {
	return nonSpawableRoles[t.Role] && !t.BlockedUpstream && t.Liveness != LivenessLive
}

// isOrphaned reports the runbook's Orphaned cell: `status: in_progress` with at
// least one recorded session id and no live owner.
//
// ⚠️ The recorded-id half is load-bearing. An EMPTY id set is NOT this bucket: an
// approved row that has never been started carries no id at all, and "no id"
// is not "a session that died" — an empty-id `in_progress` row at `phase:
// planning` is the ready-to-start offer, and one at `phase: execution` is not an
// orphan either (the runbook's Orphaned exemption). Only a row that records an
// owner and has none live is orphaned.
func isOrphaned(t Task) bool {
	if t.Status != "in_progress" || t.Liveness != LivenessNone {
		return false
	}
	if t.Session != "" {
		return true
	}
	for _, id := range t.SessionIDs {
		if id != "" {
			return true
		}
	}
	return false
}

// isOffer reports the approved-and-not-yet-started arm. `next` is kept because
// many rows carry it with no phase key; `planning` is the narrow approved state.

// isOffer reports the approved-and-not-yet-started arm.
//
// `next` is kept because many rows carry it with no phase key; `planning` is
// the narrow approved state. `execution` joins it only for a row that records
// no session id at all: a row that advanced past planning with no recorded
// worker is a released task no worker ever claimed — it has no id to resume,
// so the orphan path's crash-loop cap and staleness clause cannot apply to it,
// and without the offer it is claimed by no bucket and never opens. A row at
// `execution` that carries any recorded id keeps the old outcome: it belongs to
// the orphan/resume path, not to this arm.
func isOffer(t Task) bool {
	if t.Status == "next" {
		return true
	}
	if t.Status != "in_progress" {
		return false
	}
	switch t.Phase {
	case "planning":
		return true
	case "execution":
		return idSetEmpty(t)
	}
	return false
}

// idSetEmpty reports that the row records no session id anywhere: neither
// `claude_session_id` nor any `metrics_sessions` entry. It reads the whole id
// set the way SessionCell does — SessionIDs when populated, falling back to
// Session for a hand-built row — because a recorded metrics_sessions id is
// positive evidence a worker existed, and an empty id set alone cannot tell
// "never started" from "worker died".
func idSetEmpty(t Task) bool {
	if len(t.SessionIDs) > 0 {
		return false
	}
	return t.Session == ""
}

// offerCell resolves the offer arm: a live owner is progressing, an unmet blocker
// is upstream, otherwise the row is ready to start.
func offerCell(t Task) (string, string) {
	if t.Liveness == LivenessLive {
		return "🔄 progressing", "progressing"
	}
	if t.BlockedUpstream {
		return "⏸️ blocked/upstream", "upstream"
	}
	return "🚀 ready-to-start", "ready"
}

// StatusLabel is the bucket icon for a bare status, used by topic and goal rows.
//
// It builds the neutral row Bucket requires rather than re-implementing the
// status-to-glyph mapping. The nil hold store and the neutral row's empty session
// make the hold and defer overlays inert.
func StatusLabel(now time.Time, t Task) string {
	neutral := Task{
		Status:   t.Status,
		Phase:    "",
		Session:  "",
		Liveness: LivenessNone,
		Stuck:    false,
	}
	label, _ := Bucket(now, nil, neutral)
	return label
}

// IsDeferred reports whether defer_date is still ahead of now.
//
// `defer_date` is defer-UNTIL and is stored in two granularities, read the way
// claude-supervisor's `scripts/defer-date.py` (`defer_state`) reads them:
//
//   - a timed value — RFC3339 with a time that is not exactly midnight UTC, or a
//     wall-clock datetime with no offset (local) — is an INSTANT: deferred while
//     that instant is after now. A park written for later today stays deferred
//     until its wake, not until the calendar day ends.
//   - a day-granular value — the bare `YYYY-MM-DD`, or the `YYYY-MM-DDT00:00:00Z`
//     vault-cli rewrites an unquoted date to — is a CALENDAR DATE: deferred while
//     that date is after today's local date.
//
// Any other value keeps the date-prefix rule; a value with no date prefix, or an
// absent one, is false.
//
// The clock is a parameter, never time.Now(): the reference's date.today() is the
// only non-injected clock in this port.
func IsDeferred(now time.Time, t Task) bool {
	if instant, ok := parseDeferInstant(t.DeferDate); ok {
		return instant.After(now)
	}
	year, month, date, ok := parseDeferDate(t.DeferDate)
	if !ok {
		return false
	}
	// ⚠️ Compare calendar dates, never instants, for a day-granular value. It names
	// a date with no zone; parsed as UTC and compared against a LOCAL midnight it
	// reads as "after" on every UTC+ host, so a task whose defer expires TODAY stays
	// deferred for the whole day — no action line, stuck suppressed — which is
	// exactly the dead park the defer rule exists to avoid. The reference compares
	// date to date (`sweep-gate.py:2004`, `day > date.today()`), and so does this.
	todayYear, todayMonth, todayDate := now.Local().Date()
	if year != todayYear {
		return year > todayYear
	}
	if month != todayMonth {
		return month > todayMonth
	}
	return date > todayDate
}

// ApplyDeferred records each row's IsDeferred state at the tick's instant.
//
// It is the enrichment behind Task.Deferred, which is an input to Digest: a
// defer_date crossing from future to due flips the bit and so moves the digest.
// Without it the digest hashed the static defer_date value and a defer coming
// due moved nothing, so a gate with no timer never woke for it.
func ApplyDeferred(tasks []Task, now time.Time) {
	for i := range tasks {
		tasks[i].Deferred = IsDeferred(now, tasks[i])
	}
}

// DeferredBeyond reports whether the row's defer still has more than floor to
// run, so a caller may treat it as a wait the operator meant rather than one
// about to pass.
//
// It answers the same question IsDeferred answers, then asks "and is the end of
// that wait more than floor away". The end of the wait is:
//
//   - for a TIMED defer_date, the instant itself;
//   - for a DAY-granular value, the local midnight of that date — the moment the
//     calendar date stops being "after today" and the row becomes due.
//
// A value IsDeferred calls not-deferred is never "beyond": a wait already due is
// not a wait. An unparseable value is not beyond either, matching IsDeferred.
func DeferredBeyond(now time.Time, t Task, floor time.Duration) bool {
	if !IsDeferred(now, t) {
		return false
	}
	if instant, ok := parseDeferInstant(t.DeferDate); ok {
		return instant.Sub(now) > floor
	}
	year, month, date, ok := parseDeferDate(t.DeferDate)
	if !ok {
		return false
	}
	resolves := time.Date(year, month, date, 0, 0, 0, 0, time.Local)
	return resolves.Sub(now) > floor
}

// cleanDeferDate strips the whitespace and the YAML quotes a stored defer_date
// may carry.
func cleanDeferDate(raw string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `'"`))
}

// parseDeferInstant returns the instant a TIMED defer_date names.
//
// It is false for the two day-granular shapes (the bare date and vault-cli's
// midnight-UTC rewrite), which are calendar dates and never instants, and for
// anything that is not a datetime. A datetime with no offset is local wall-clock
// time.
func parseDeferInstant(raw string) (time.Time, bool) {
	trimmed := cleanDeferDate(raw)
	if deferDayRe.MatchString(trimmed) {
		return time.Time{}, false
	}
	if instant, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return instant, true
	}
	for _, layout := range deferLocalLayouts {
		if instant, err := time.ParseInLocation(layout, trimmed, time.Local); err == nil {
			return instant, true
		}
	}
	return time.Time{}, false
}

// parseDeferDate parses the date prefix of either stored defer_date shape and
// returns its calendar parts.
//
// It returns Y/M/D rather than a time.Time on purpose: a time.Time carries a zone
// this value does not have, and every zone choice is a bug waiting to compare
// against the wrong midnight. See IsDeferred.
func parseDeferDate(raw string) (int, time.Month, int, bool) {
	trimmed := cleanDeferDate(raw)
	match := deferDateRe.FindStringSubmatch(trimmed)
	if match == nil {
		return 0, 0, 0, false
	}
	day, err := time.Parse("2006-01-02", match[0])
	if err != nil {
		return 0, 0, 0, false
	}
	return day.Year(), day.Month(), day.Day(), true
}

// IsWaiting reports whether something outside the worker holds the row.
//
// The stuck proxy is the task file's mtime, which a wedged worker and a correctly
// parked one satisfy identically. Suppression only: the row keeps its place.
func IsWaiting(now time.Time, t Task) bool {
	if t.Liveness == LivenessParked {
		return true
	}
	if t.BlockedUpstream {
		return true
	}
	if IsDeferred(now, t) {
		return true
	}
	return t.DeclaredWaitActive
}
