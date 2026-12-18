// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import "time"

// CollectSignalsInput is everything the signal collection needs. Every input is
// passed in, so the composition is testable without a live fleet.
type CollectSignalsInput struct {
	// LiveIDs is the registry's session ids. nil means the registry is unreadable,
	// which cannot prove anything dead.
	LiveIDs map[string]bool
	// Records is the `needs` feed.
	Records []FeedRecord
	// Panes is the live pane set. nil means the pane list read failed, which cannot
	// prove a pane is gone.
	Panes map[string]bool
	// PaneTitles is pane id -> title from the same read, for the exit-record join.
	PaneTitles map[string]string
	// Tool is the `tool` feed, for the stuck predicate.
	Tool []FeedRecord
	// WaitIDs is the declared-wait set, which suppresses a nudge.
	WaitIDs map[string]bool
	// BusyIDs and ResumedIDs supersede a rendered panel.
	BusyIDs    map[string]bool
	ResumedIDs map[string]bool
	// StuckMin is the threshold, in minutes, past which a running session counts as
	// stuck.
	StuckMin int
	// Now pins the clock.
	Now time.Time
	// TranscriptAge reads a session's transcript age in seconds; ok=false means no
	// transcript, which is the maximal stale reading.
	TranscriptAge func(sid string) (float64, bool)
	// FromTranscript re-derives a session's live closer.
	FromTranscript func(FeedRecord) string
	// PostedCloser returns the closer a session already posted a card for.
	PostedCloser func(sid string) string
	// TaskStatus reads a session's anchored task status.
	TaskStatus func(FeedRecord) string
}

// Signals is the collected signal set the row builder consumes.
type Signals struct {
	GateIDs     map[string]bool
	StuckIDs    map[string]bool
	Attribution map[string]string
	Panes       map[string]bool
	PaneTitles  map[string]string
	PanelIDs    map[string]bool
	WaitIDs     map[string]bool
}

// CollectSignals composes the gate, stuck, panel and wait signals from the feed.
//
// Mirrors who-needs-me's own pipeline, so the board's gate predicate and the
// operator's `Needs you` section are built from the same definitions.
func CollectSignals(in CollectSignalsInput) Signals {
	quiet := QuietSessionIDs(in.Records, in.LiveIDs, in.TranscriptAge)

	needs := make([]FeedRecord, 0, len(in.Records))
	for _, r := range in.Records {
		if IsLive(r, in.Panes, quiet) {
			needs = append(needs, ReclassifyIdle(r, in.FromTranscript, in.PostedCloser))
		}
	}

	ctx := GateContext{FromTranscript: in.FromTranscript, TaskStatus: in.TaskStatus}
	ctx.OpenPanes = openPaneSet(needs, ctx)
	gates := filterGates(needs, ctx)
	gateIDs := idsOf(gates)

	stuck := stuckIDs(in.Tool, in.Panes, quiet, in.StuckMin, in.Now)
	for sid := range in.WaitIDs {
		delete(stuck, sid)
	}

	panels := RenderedPanels(needs, ctx, in.BusyIDs, in.ResumedIDs)

	return Signals{
		GateIDs:     gateIDs,
		StuckIDs:    stuck,
		Attribution: GateAttribution(toGateRecords(gates), gateIDs),
		Panes:       in.Panes,
		PaneTitles:  in.PaneTitles,
		PanelIDs:    idsOf(panels),
		WaitIDs:     in.WaitIDs,
	}
}

func openPaneSet(needs []FeedRecord, ctx GateContext) map[string]bool {
	out := map[string]bool{}
	for _, r := range needs {
		if IsOpenGate(r, ctx) {
			out[r.Pane] = true
		}
	}
	return out
}

func filterGates(needs []FeedRecord, ctx GateContext) []FeedRecord {
	out := make([]FeedRecord, 0, len(needs))
	for _, r := range needs {
		if IsOpenGate(r, ctx) {
			out = append(out, r)
		}
	}
	return out
}

func idsOf(records []FeedRecord) map[string]bool {
	out := map[string]bool{}
	for _, r := range records {
		if r.SessionID != "" {
			out[r.SessionID] = true
		}
	}
	return out
}

func stuckIDs(tool []FeedRecord, panes, quiet map[string]bool, stuckMin int, now time.Time) map[string]bool {
	cutoff := float64(now.Unix()) - float64(stuckMin*60)
	out := map[string]bool{}
	for _, r := range tool {
		if IsLive(r, panes, quiet) && r.TS < cutoff {
			out[r.SessionID] = true
		}
	}
	return out
}

func toGateRecords(records []FeedRecord) []GateRecord {
	out := make([]GateRecord, 0, len(records))
	for _, r := range records {
		out = append(out, GateRecord{SessionID: r.SessionID, Pane: r.Pane, Kind: r.Kind})
	}
	return out
}
