// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"
	"regexp"
	"sort"
	"strings"
)

// parkedVerb is the prefix of a closer that names the event resuming the work.
// Such a row is not an open gate regardless of age: until that event fires there is
// nothing for the operator to answer.
const parkedVerb = "later (on "

// closeGate is the sanctioned "close this session" closer, in its approve: form.
const closeGate = "approve: /vault-cli:session-close"

// closeTarget is the command both sanctioned close forms must name.
const closeTarget = "/vault-cli:session-close"

// paneRef matches a pane id named inside a closer's detail.
var paneRef = regexp.MustCompile(`(?i)\bpane\s*#?\s*(\d+)\b`)

// IsParkedVerb reports whether a closer names the event that resumes the work.
func IsParkedVerb(detail string) bool {
	return strings.HasPrefix(NormalizeCloser(detail), parkedVerb)
}

// Answered reports whether the hook marked the record answered — the operator has
// acted.
func Answered(rec Record) bool {
	return rec.State == "answered"
}

// IsRenderedPanel reports whether the record is a closer panel the Stop handler
// rendered, rather than a parked gate.
//
// `Kind` cannot tell them apart: the Stop panel path and the Notification
// elicitation path both write `kind: question`. The writer is recorded in `Event`:
// "Stop" means the session ended its turn and rendered a line describing what
// waiting looks like. A record with no event predates the marker and keeps the old
// behaviour — counted as a gate.
func IsRenderedPanel(rec Record) bool {
	return rec.Event == "Stop"
}

// NamesPeerGate reports whether this closer restates another pane's gate rather
// than raising its own.
//
// Suppressed only when the named pane is itself an open gate in this run, so a
// closer that merely mentions a pane id is left alone and a real gate is never
// silently eaten.
func NamesPeerGate(rec Record, openPanes map[string]struct{}) bool {
	if len(openPanes) == 0 {
		return false
	}
	for _, named := range paneRef.FindAllStringSubmatch(rec.Detail, -1) {
		if named[1] != rec.Pane {
			if _, ok := openPanes[named[1]]; ok {
				return true
			}
		}
	}
	return false
}

// IsSuperseded reports whether a rendered closer's session has moved on, so
// nothing waits on the operator.
//
// Two independent signals, either sufficient: the registry says the session is
// busy, or its transcript shows a turn after the closer. Deliberately not a parser
// — a genuinely blocked session emits the identical closer string.
func IsSuperseded(rec Record, busyIDs, resumedIDs map[string]struct{}) bool {
	if rec.SessionID == "" {
		return false
	}
	return contains(busyIDs, rec.SessionID) || contains(resumedIDs, rec.SessionID)
}

// IsOpenGate reports whether a gate is still waiting on the operator.
//
// `openPanes` and `taskStatus` carry the context the context-dependent classes
// need; a nil `taskStatus` degrades to the text-only rule. `includePanels`
// separates a block from a soft signal: a rendered closer panel is not waiting on
// the operator, so it must not be counted as a block, but it must still be listed
// or the feed silently starts hiding panes.
func IsOpenGate(
	ctx context.Context,
	cfg Config,
	rec Record,
	openPanes map[string]struct{},
	taskStatus func(Record) string,
	includePanels bool,
) bool {
	if Answered(rec) || (rec.Kind != "permission" && rec.Kind != "question") {
		return false
	}
	if IsParkedVerb(rec.Detail) {
		return false
	}
	if isReapable(ctx, cfg, rec, taskStatus) {
		return false
	}
	if NamesPeerGate(rec, openPanes) {
		return false
	}
	if IsRenderedPanel(rec) && !includePanels {
		return false
	}
	return true
}

// RenderedPanels returns the closers still waiting on the operator, oldest first.
//
// One home for the composition, so the block count and the rendered list cannot
// disagree about which rows are panels. A superseded row leaves the list: it is no
// longer a panel row, so removing it is a reclassification rather than a hidden
// pane.
func RenderedPanels(
	ctx context.Context,
	cfg Config,
	records []Record,
	openPanes map[string]struct{},
	taskStatus func(Record) string,
	busyIDs, resumedIDs map[string]struct{},
) []Record {
	panels := make([]Record, 0, len(records))
	for _, rec := range records {
		if !IsRenderedPanel(rec) || Answered(rec) {
			continue
		}
		if IsSuperseded(rec, busyIDs, resumedIDs) {
			continue
		}
		if !IsOpenGate(ctx, cfg, rec, openPanes, taskStatus, true) {
			continue
		}
		panels = append(panels, rec)
	}
	sort.SliceStable(panels, func(i, j int) bool { return panels[i].TS < panels[j].TS })
	return panels
}

// ReclassifyIdle re-derives an `idle` record from its transcript.
//
// The Stop hook may predate the closer-panel rule, so an `idle` row carrying a real
// ask is a question the operator has not seen. An absent, `nothing`, or parked
// closer is genuinely idle and stays out of the gate list. `postedCloser` is the
// ask this session already posted a card for; identity, not recency, decides —
// a closer carrying a DIFFERENT ask than the one recorded must still reach the
// board.
func ReclassifyIdle(ctx context.Context, cfg Config, rec Record, postedCloser string) Record {
	if rec.Kind != "idle" {
		return rec
	}
	// The transcript is the only source here, with no `Detail` fallback: the
	// reference reads `closer_from_transcript(rec)` directly, so an idle record
	// whose hook-written `Detail` is stale must stay idle rather than become a
	// phantom question. (The fallback is right for `isReapable`, which asks what
	// the session's closer is *now*; it is wrong here, which asks whether a live
	// closer exists at all.)
	ask, err := CloserFromTranscript(ctx, cfg, rec.SessionID)
	if err != nil {
		return rec
	}
	if ask == "" || strings.HasPrefix(ask, "nothing") || IsParkedVerb(ask) {
		return rec
	}
	if ask == postedCloser {
		return rec
	}
	rec.Kind = "question"
	rec.Detail = ask
	return rec
}

// currentCloser is the session's live closer, re-derived from the transcript.
//
// `Detail` is written once by the hook and never refreshed, so a hook-written
// question record goes stale the moment its session clears one gate and raises
// another. Falls back to `Detail` when no transcript is readable, so a record whose
// session file is gone is classified on what the hook recorded rather than dropped.
func currentCloser(ctx context.Context, cfg Config, rec Record) string {
	if line, err := CloserFromTranscript(ctx, cfg, rec.SessionID); err == nil && line != "" {
		return line
	}
	return rec.Detail
}

// isReapable reports a close gate whose anchored task already reads completed.
//
// Fails safe: no resolver, or an unresolvable task, leaves it an open gate.
func isReapable(ctx context.Context, cfg Config, rec Record, taskStatus func(Record) string) bool {
	if !isCloseGateCloser(currentCloser(ctx, cfg, rec)) {
		return false
	}
	if taskStatus == nil {
		return false
	}
	return taskStatus(rec) == "completed"
}

// pickFirst matches a `pick — 1. <first option> · 2. …` menu and captures the
// first (recommended) option. Both sanctioned close forms count: the `approve:`
// form and a pick menu whose FIRST option is session-close. A menu whose first
// option is other work is not a close gate — the operator is being offered
// something else — which is why only group 1 is tested.
var pickFirst = regexp.MustCompile(`^pick\s*[—–-]\s*1\.\s*(.*?)(?:\s*·\s*2\.|$)`)

func isCloseGateCloser(text string) bool {
	normalized := NormalizeCloser(text)
	if normalized == "" || IsParkedVerb(normalized) {
		return false
	}
	if strings.HasPrefix(normalized, closeGate) {
		return true
	}
	match := pickFirst.FindStringSubmatch(normalized)
	return match != nil && strings.Contains(match[1], closeTarget)
}
