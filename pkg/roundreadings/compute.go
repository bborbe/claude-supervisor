// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"math"
	"path/filepath"
	"sort"
	"time"
)

// FeedProbe is the probe name a failed feed read is reported under.
const FeedProbe = "GET /api/1.0/who-needs-me"

// JoinProbe is the probe name a failed pane→session join is reported under.
const JoinProbe = "gate-owner-filter.py feed join"

// The four resolution states. Two of them mean NO family value in the document came
// from an observation, and a reader rendering a table from either renders a quiet
// fleet out of nothing.
const (
	ResolutionEmpty      = "empty"
	ResolutionUnresolved = "unresolved"
	ResolutionPartial    = "partial"
	ResolutionResolved   = "resolved"
)

// TrackedRow is one task a tracked member resolved to.
//
// Status is the task's status as read (`completed`, `aborted`, `in_progress`, …);
// an empty or unreadable status is NOT finished and keeps the full liveness
// lookups.
type TrackedRow struct {
	Name     string
	Status   string
	Sessions []string
	MTime    *float64
}

// Probe is one read that failed this round, with its own error.
type Probe struct {
	Probe string `json:"probe"`
	Error string `json:"error"`
}

// Resolution records what the tracked set actually resolved to, as counts rather
// than an adjective.
type Resolution struct {
	State          string   `json:"state"`
	Tracked        int      `json:"tracked"`
	MatchedMembers int      `json:"matched_members"`
	ResolvedRows   int      `json:"resolved_rows"`
	Unresolved     []string `json:"unresolved"`
	Unrecorded     []string `json:"unrecorded"`
}

// Row is one tracked row's reading.
type Row struct {
	IDs          []string `json:"ids"`
	Liveness     string   `json:"liveness"`
	InFlight     string   `json:"in_flight"`
	InFlightLimb string   `json:"in_flight_limb"`
	Feed         string   `json:"feed"`
	ExternalWait string   `json:"external_wait"`
	TaskMTime    *float64 `json:"task_mtime"`
	Stuck        string   `json:"stuck"`
	StuckReason  string   `json:"stuck_reason"`
	Resolved     bool     `json:"resolved"`
	Unrecorded   bool     `json:"unrecorded,omitempty"`
}

// Document is the readings document.
type Document struct {
	Subject              string                 `json:"subject"`
	RecordedAt           float64                `json:"recorded_at"`
	RecordedAtISO        string                 `json:"recorded_at_iso"`
	RoundStartedAt       float64                `json:"round_started_at"`
	ParkThresholdSeconds float64                `json:"park_threshold_seconds"`
	FeedState            string                 `json:"feed_state"`
	FeedCounts           map[string]int         `json:"feed_counts"`
	Resolution           Resolution             `json:"resolution"`
	Probes               []Probe                `json:"probes"`
	MCPServer            map[string]interface{} `json:"mcp_server"`
	Rows                 map[string]Row         `json:"rows"`
}

// ComputeInput is everything the assembler reads.
//
// ⚠️ The three seams — Tracked/MatchedMembers, Registry and TranscriptAge — are
// INJECTED rather than reached for. The Python established this shape for `feed` and
// `mcp_probe`, and extending it keeps Compute a pure assembler: `resolve_tracked_by_member`
// reads the vault, `registry_records` and `session_transcript_age` read the registry and
// a transcript, and all three belong to scripts with their own port owners.
type ComputeInput struct {
	Subject        string
	Members        []string
	Tracked        []TrackedRow
	MatchedMembers []string
	// Registry is the raw `session-liveness` records; nil means unreadable.
	Registry     map[string]map[string]interface{}
	Feed         Feed
	Endpoint     string
	AttentionDir string
	ProjectsDir  string
	// VaultRoot scopes the unrecorded-session scan; "" disables it.
	VaultRoot string
	// PaneCachePath memoises the events-log pane join across invocations; "" folds
	// every log on each call (the parity path).
	PaneCachePath  string
	Interval       float64
	Now            float64
	RoundStartedAt float64
	// MCPProbe nil carries `unread` with the reason — never silently absent.
	MCPProbe map[string]interface{}
	// Liveness answers a row's liveness verdict. status is the row's task
	// status: the seam skips the per-id heartbeat lookups for a finished status
	// (`completed` / `aborted`) and keeps the full probe for every other value,
	// including an empty one.
	Liveness      func(sessionIDs []string, status string) string
	TranscriptAge func(string) float64
}

// Compute builds the readings document.
//
// ⚠️ NO synthesised rows. A placeholder carrying `sessions: []` is not an observation:
// FeedVerdict([], gated, "read") answers `clear` and ExternalWait([]) answers `none`, so
// N placeholders render `clear=N · none=N` for a fleet that was never read. Measured
// 2026-11-08: 38 vault-relative member paths resolved to nothing, synthesising 38 `clear`
// rows while 543 real task rows — 387 carrying a session id — went unseen. An unresolved
// member is routed to the unread vocabulary instead.
func Compute(ctx context.Context, in ComputeInput) Document {
	attentionDir := in.AttentionDir
	if attentionDir == "" {
		attentionDir = StateDir("")
	}
	// ⚠️ A nil seam reads UNKNOWN, never a panic and never a fabricated verdict. The
	// Python always had a real implementation, so this only bites a caller that has not
	// wired the probe yet — and the honest answer there is "cannot tell", which is what
	// the liveness family already carries for an unreadable store.
	if in.Liveness == nil {
		in.Liveness = func([]string, string) string { return LivenessUnknown }
	}
	if in.TranscriptAge == nil {
		in.TranscriptAge = func(string) float64 { return math.Inf(1) }
	}

	matched := make(map[string]bool, len(in.MatchedMembers))
	for _, name := range in.MatchedMembers {
		matched[name] = true
	}
	unresolved := unresolvedMembers(in.Members, matched)

	gated, joinState, joinError := GatedSessionsFromPanesWithCache(
		ctx, in.Feed, attentionDir, in.Endpoint, in.PaneCachePath)
	feedState := WorstState(orDefault(in.Feed.State, FeedStateUnread), joinState)

	probes := make([]Probe, 0, 2)
	if in.Feed.Error != "" {
		probes = append(probes, Probe{Probe: FeedProbe, Error: in.Feed.Error})
	}
	if joinError != "" {
		probes = append(probes, Probe{Probe: JoinProbe, Error: joinError})
	}

	rows := make(map[string]Row, len(in.Tracked)+len(unresolved))
	for _, tracked := range in.Tracked {
		name := tracked.Name
		if name == "" {
			name = "?"
		}
		rows[name] = computeRow(in, tracked, gated, feedState, attentionDir)
	}

	for _, name := range unresolved {
		if _, seen := rows[name]; seen {
			// A name that is both a task and a member keeps its row.
			continue
		}
		rows[name] = Row{
			IDs:          []string{},
			Liveness:     LivenessUnknown,
			InFlight:     FlightUnread,
			InFlightLimb: "no task file resolved",
			Feed:         VerdictUnread,
			ExternalWait: WaitUnread,
			TaskMTime:    nil,
			Stuck:        StuckUnread,
			StuckReason:  "no task file resolved for this name",
			Resolved:     false,
		}
	}

	unrecorded := unrecordedSessions(in, rows)
	for _, sessionID := range unrecorded {
		rows["unrecorded:"+shortID(sessionID)] = unrecordedRow(in, sessionID, gated, feedState, attentionDir)
	}

	return Document{
		Subject:              in.Subject,
		RecordedAt:           in.Now,
		RecordedAtISO:        time.Unix(int64(in.Now), 0).Format("2006-01-02T15:04:05-07:00"),
		RoundStartedAt:       in.RoundStartedAt,
		ParkThresholdSeconds: FrozenThreshold(in.Interval),
		FeedState:            feedState,
		FeedCounts:           countFeeds(rows),
		Resolution:           resolve(in, unresolved, unrecorded),
		Probes:               probes,
		MCPServer:            mcpReading(in.MCPProbe),
		Rows:                 rows,
	}
}

// computeRow assembles one resolved task's row.
func computeRow(
	in ComputeInput,
	tracked TrackedRow,
	gated map[string]bool,
	feedState string,
	attentionDir string,
) Row {
	ids := tracked.Sessions
	live := in.Liveness(ids, tracked.Status)
	flight, limb := InFlight(ids, in.Registry, attentionDir, in.Now, in.TranscriptAge)
	verdict := FeedVerdict(ids, gated, feedState)
	stuck, reason := StuckVerdict(StuckInput{
		Row:             map[string]interface{}{"mtime": mtimeValue(tracked.MTime)},
		SessionIDs:      ids,
		Live:            live,
		Feed:            verdict,
		Interval:        in.Interval,
		Now:             in.Now,
		AttentionDir:    attentionDir,
		ProjectsDir:     in.ProjectsDir,
		InFlightVerdict: flight,
		TranscriptAge:   in.TranscriptAge,
	})
	return Row{
		IDs:          ids,
		Liveness:     live,
		InFlight:     flight,
		InFlightLimb: limb,
		Feed:         verdict,
		ExternalWait: ExternalWait(ids, attentionDir),
		TaskMTime:    tracked.MTime,
		Stuck:        stuck,
		StuckReason:  reason,
		Resolved:     true,
	}
}

// unrecordedRow assembles one live session no TRACKED page records.
//
// ⚠️ These are NOT the synthesised placeholders refused above — each carries a real
// registry id, so every family on it is an observation rather than a default.
func unrecordedRow(
	in ComputeInput,
	sessionID string,
	gated map[string]bool,
	feedState string,
	attentionDir string,
) Row {
	ids := []string{sessionID}
	// An unrecorded row is a LIVE registry session with no tracked page — never a
	// finished task, so it always takes the full probe (empty status).
	live := in.Liveness(ids, "")
	flight, limb := InFlight(ids, in.Registry, attentionDir, in.Now, in.TranscriptAge)
	verdict := FeedVerdict(ids, gated, feedState)
	stuck, reason := StuckVerdict(StuckInput{
		Row:             map[string]interface{}{"mtime": nil},
		SessionIDs:      ids,
		Live:            live,
		Feed:            verdict,
		Interval:        in.Interval,
		Now:             in.Now,
		AttentionDir:    attentionDir,
		ProjectsDir:     in.ProjectsDir,
		InFlightVerdict: flight,
		TranscriptAge:   in.TranscriptAge,
	})
	return Row{
		IDs:          ids,
		Liveness:     live,
		InFlight:     flight,
		InFlightLimb: limb + " (no tracked page records this session)",
		Feed:         verdict,
		ExternalWait: ExternalWait(ids, attentionDir),
		TaskMTime:    nil,
		Stuck:        stuck,
		StuckReason:  reason,
		// No TRACKED page carries this session — the same marker an unresolved
		// member row carries, and here it names WHY rather than reading as a lost task.
		Resolved:   false,
		Unrecorded: true,
	}
}

// unrecordedSessions lists live registry sessions this round's TRACKED set does not
// account for, scoped to this vault.
//
// ⚠️ The condition is "no TRACKED page records this session", never "no page records
// this session" — a session recorded on a page OUTSIDE the tracked set lands here too,
// and the limb says so. Measured 2026-11-12: 18 of 33 rows carrying the bare claim named
// a session a page under `25 Tasks/` already recorded.
//
// Scope is this vault: a session parked in another vault is that vault's round to
// report, and sweeping every cwd in would drown the one park this exists to show.
func unrecordedSessions(in ComputeInput, rows map[string]Row) []string {
	if in.VaultRoot == "" || in.Registry == nil {
		return nil
	}
	covered := make(map[string]bool, len(rows))
	for _, row := range rows {
		for _, sessionID := range row.IDs {
			covered[sessionID] = true
		}
	}

	ids := make([]string, 0, len(in.Registry))
	for sessionID := range in.Registry {
		ids = append(ids, sessionID)
	}
	sort.Strings(ids)

	out := make([]string, 0, len(ids))
	for _, sessionID := range ids {
		if covered[sessionID] {
			continue
		}
		record := in.Registry[sessionID]
		cwd := asString(record["cwd"])
		if cwd == "" {
			continue
		}
		// Lexical, not EvalSymlinks: the Python's `os.path.realpath` returns the
		// path even when it does not exist, and a registry record may name a cwd
		// that has since been removed. EvalSymlinks would error and silently drop
		// the session — the opposite of what this scan exists to surface.
		if !Under(filepath.Clean(cwd), in.VaultRoot) {
			continue
		}
		// `alive` is three-state, and only an explicit false is a dead session.
		// `nil` is "cannot tell" and is KEPT — reading it as death is the silent
		// direction.
		if alive, ok := record["alive"].(bool); ok && !alive {
			continue
		}
		out = append(out, sessionID)
	}
	return out
}

// countFeeds tallies the feed family from the rows themselves, so the document cannot
// carry a total that disagrees with its own table.
func countFeeds(rows map[string]Row) map[string]int {
	counts := map[string]int{VerdictGated: 0, VerdictClear: 0, VerdictUnread: 0}
	for _, row := range rows {
		counts[row.Feed]++
	}
	return counts
}

// resolve records what the tracked set resolved to.
func resolve(in ComputeInput, unresolved, unrecorded []string) Resolution {
	state := ResolutionResolved
	switch {
	case len(in.Members) == 0:
		state = ResolutionEmpty
	case len(in.Tracked) == 0:
		state = ResolutionUnresolved
	case len(unresolved) > 0:
		state = ResolutionPartial
	}
	if unresolved == nil {
		unresolved = []string{}
	}
	if unrecorded == nil {
		unrecorded = []string{}
	}
	return Resolution{
		State:          state,
		Tracked:        len(in.Members),
		MatchedMembers: len(in.MatchedMembers),
		ResolvedRows:   len(in.Tracked),
		Unresolved:     unresolved,
		Unrecorded:     unrecorded,
	}
}

// mcpReading carries the MCP server's version gap, or `unread` with the reason.
func mcpReading(probe map[string]interface{}) map[string]interface{} {
	if probe != nil {
		return probe
	}
	return map[string]interface{}{"state": "unread", "error": "not probed by this call"}
}

// unresolvedMembers returns the members that admitted no task, deduplicated in order.
func unresolvedMembers(members []string, matched map[string]bool) []string {
	seen := make(map[string]bool, len(members))
	out := make([]string, 0, len(members))
	for _, name := range members {
		if matched[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// mtimeValue renders a task file's mtime for the stuck ladder: nil stays nil, which
// is what makes a row without one read `unread` rather than `frozen`.
func mtimeValue(mtime *float64) interface{} {
	if mtime == nil {
		return nil
	}
	return *mtime
}

// orDefault returns value, or fallback when value is empty.
func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
