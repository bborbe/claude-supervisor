// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"regexp"
	"sort"
	"strings"
)

const (
	// CloseGate is the sanctioned `approve:` closer that asks to close the session.
	CloseGate = "approve: /vault-cli:session-close"
	// CloseTarget is the command a close gate names.
	CloseTarget = "/vault-cli:session-close"
	// ParkedVerb marks a closer that names the event which resumes the work. Until
	// that event fires there is nothing for the operator to answer.
	ParkedVerb = "later (on "
)

var (
	entity    = regexp.MustCompile(`(?i)&(?:nbsp|#160|#xa0);`)
	paneRef   = regexp.MustCompile(`(?i)\bpane\s*#?\s*(\d+)\b`)
	pickFirst = regexp.MustCompile(`^pick\s*[—–-]\s*1\.\s*(.*?)(?:\s*·\s*2\.|$)`)
)

// NormalizeCloser reduces a closer verb to a comparable form: entities stripped
// and whitespace collapsed. Panes have emitted `👤 You: &nbsp;&nbsp;nothing`; the
// entity is text, so `startswith("nothing")` missed it.
func NormalizeCloser(text string) string {
	return strings.TrimSpace(strings.Join(strings.Fields(entity.ReplaceAllString(text, " ")), " "))
}

// IsParkedVerb reports whether a closer names the event that resumes the work.
func IsParkedVerb(detail string) bool {
	return strings.HasPrefix(NormalizeCloser(detail), ParkedVerb)
}

// IsCloseGateCloser reports whether a closer's decision is closing the session.
//
// Both sanctioned forms count — the `approve:` form and the `pick` form. A parked
// wait is rejected first, so widening a prefix test into a containment test cannot
// turn a parked wait into a close gate; and a `pick` menu whose first disposition
// is not session-close is not a close gate.
func IsCloseGateCloser(text string) bool {
	t := NormalizeCloser(text)
	if t == "" || IsParkedVerb(t) {
		return false
	}
	if strings.HasPrefix(t, CloseGate) {
		return true
	}
	m := pickFirst.FindStringSubmatch(t)
	return m != nil && strings.Contains(m[1], CloseTarget)
}

// Answered reports whether the hook marked the record answered — the operator has acted.
func Answered(rec FeedRecord) bool {
	return rec.State == "answered"
}

// IsRenderedPanel reports whether a closer panel was rendered by the `Stop` handler
// rather than a parked gate. `kind` cannot tell them apart; the writer is recorded
// in `event`. A record with no event predates the marker and keeps the old
// behaviour — counted as a gate.
func IsRenderedPanel(rec FeedRecord) bool {
	return rec.Event == "Stop"
}

// NamesPeerGate reports whether this closer restates another pane's gate rather than
// raising its own. Suppressed only when the named pane is itself an open gate in this
// run, so a closer that merely mentions a pane id is left alone.
func NamesPeerGate(rec FeedRecord, openPanes map[string]bool) bool {
	if len(openPanes) == 0 {
		return false
	}
	for _, m := range paneRef.FindAllStringSubmatch(rec.Detail, -1) {
		if m[1] != rec.Pane && openPanes[m[1]] {
			return true
		}
	}
	return false
}

// CurrentCloser is the session's live closer text, re-derived from the transcript,
// falling back to the record's cached detail when no transcript is readable.
func CurrentCloser(rec FeedRecord, fromTranscript func(FeedRecord) string) string {
	if fromTranscript != nil {
		if c := fromTranscript(rec); c != "" {
			return c
		}
	}
	return rec.Detail
}

// IsReapable reports a close gate whose anchored task already reads
// `status: completed`. The close is still the operator's call, so it stays visible —
// but the work is done, so it is not an open gate. Fails safe: no resolver, or an
// unresolvable task, leaves it an open gate.
func IsReapable(rec FeedRecord, fromTranscript, taskStatus func(FeedRecord) string) bool {
	if !IsCloseGateCloser(CurrentCloser(rec, fromTranscript)) {
		return false
	}
	if taskStatus == nil {
		return false
	}
	return taskStatus(rec) == "completed"
}

// IsSuperseded reports a rendered closer whose session has moved on: the registry
// says it is busy, or its transcript shows a turn after the closer. Deliberately not
// a parser — a genuinely blocked session emits the identical closer string, so the
// signal has to come from session/turn state.
func IsSuperseded(rec FeedRecord, busyIDs, resumedIDs map[string]bool) bool {
	if rec.SessionID == "" {
		return false
	}
	return busyIDs[rec.SessionID] || resumedIDs[rec.SessionID]
}

// GateContext carries the context the context-dependent gate classes need. Absent
// fields degrade to the text-only rule.
type GateContext struct {
	// OpenPanes is the set of pane ids that carry an open gate this run.
	OpenPanes map[string]bool
	// TaskStatus reads a session's anchored task status, or "" when unresolvable.
	TaskStatus func(FeedRecord) string
	// FromTranscript re-derives a session's live closer, or "" when unreadable.
	FromTranscript func(FeedRecord) string
	// IncludePanels enumerates the panel group through the same predicate, so a
	// block and a soft signal cannot disagree about which rows are panels.
	IncludePanels bool
}

// IsOpenGate reports a gate the operator has not answered yet.
func IsOpenGate(rec FeedRecord, ctx GateContext) bool {
	if Answered(rec) || (rec.Kind != "permission" && rec.Kind != "question") {
		return false
	}
	if IsParkedVerb(rec.Detail) {
		return false
	}
	if IsReapable(rec, ctx.FromTranscript, ctx.TaskStatus) {
		return false
	}
	if NamesPeerGate(rec, ctx.OpenPanes) {
		return false
	}
	if IsRenderedPanel(rec) && !ctx.IncludePanels {
		return false
	}
	return true
}

// RenderedPanels is the Rendered-panels list: closers still waiting on the operator,
// oldest first. One home for the composition, so the render and any test asking "is
// this row listed" cannot drift apart.
//
// A superseded row leaves the list: it is no longer a panel row, so removing it is a
// reclassification, not a hidden pane. The busy/resumed sets are the only input that
// can remove one, and both are empty when their probe fails — so a blind reader lists
// more, never fewer.
func RenderedPanels(records []FeedRecord, ctx GateContext, busyIDs, resumedIDs map[string]bool) []FeedRecord {
	panelCtx := ctx
	panelCtx.IncludePanels = true
	out := make([]FeedRecord, 0, len(records))
	for _, r := range records {
		if !IsRenderedPanel(r) || Answered(r) || IsSuperseded(r, busyIDs, resumedIDs) {
			continue
		}
		if !IsOpenGate(r, panelCtx) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}
