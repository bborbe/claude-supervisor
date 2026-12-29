// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	// stuckSeconds is the runbook's `~30 min` stuck threshold.
	stuckSeconds = 30 * 60
	// liveWindow is who-needs-me.py's LIVE_WINDOW: a transcript written inside
	// five minutes proves the session is working.
	liveWindow = 5 * 60
	// stuckMarkerSeconds is the drive leg's open-tool-marker cap. An older open
	// marker is the stuck path's signal, not proof of work.
	stuckMarkerSeconds = 20 * 60
	// defaultParkSeconds is the fixed park threshold when no cadence was armed.
	defaultParkSeconds = stuckSeconds
)

// OpenBoxCount turns the `n/m` checkbox reading into the number of open boxes.
//
// `—` (no boxes) has no `/` and reads as zero open boxes, not a parse failure.
func OpenBoxCount(met string) int {
	if !strings.Contains(met, "/") {
		return 0
	}
	done, total, found := strings.Cut(met, "/")
	if !found {
		return 0
	}
	doneCount, err := strconv.Atoi(strings.TrimSpace(done))
	if err != nil {
		return 0
	}
	totalCount, err := strconv.Atoi(strings.TrimSpace(total))
	if err != nil {
		return 0
	}
	return totalCount - doneCount
}

// IdleStuck is the idle branch of the stuck rule.
//
// Four gates, all required: not parked, `phase: execution`, at least one open
// box, and the task file unchanged for at least 30 minutes.
//
// A row that records no session id at all is never stuck: this branch nudges a
// worker, and such a row never had one — it is the released-task offer `isOffer`
// admits, not a stalled worker. Without this gate an empty-id `execution` row
// ages into `⚠️ problem` and the offer never reaches it.
func IdleStuck(t Task, now time.Time) bool {
	if t.Liveness == LivenessParked {
		return false
	}
	if t.Phase != "execution" {
		return false
	}
	if idSetEmpty(t) {
		return false
	}
	if OpenBoxCount(t.Met) < 1 {
		return false
	}
	if t.Mtime.IsZero() {
		return false
	}
	return now.Sub(t.Mtime) >= stuckSeconds*time.Second
}

// ApplyStuck sets Task.Stuck and returns the busy-since map to persist.
//
// The busy branch observes the clock across ticks: a continuously busy live
// session whose ProgressHash has not moved for 30 minutes is stuck. A Progress
// write resets the clock. A non-busy row takes the idle branch. The branches are
// disjoint.
func ApplyStuck(
	tasks []Task,
	registry map[string]RegistryRecord,
	prev map[string]BusyStamp,
	now time.Time,
) map[string]BusyStamp {
	newBusy := make(map[string]BusyStamp, len(tasks))
	nowSeconds := float64(now.UnixNano()) / float64(time.Second)
	for i := range tasks {
		task := &tasks[i]
		busy := false
		if task.Session != "" {
			if rec, ok := registry[task.Session]; ok {
				busy = rec.Alive && rec.Status == "busy"
			}
		}
		if !busy {
			task.Stuck = IdleStuck(*task, now)
			continue
		}
		stamp, ok := prev[task.Name]
		if ok && stamp.Progress == task.ProgressHash {
			since := stamp.Since
			if since == 0 {
				since = nowSeconds
			}
			task.Stuck = nowSeconds-since >= stuckSeconds
			newBusy[task.Name] = BusyStamp{Since: since, Progress: task.ProgressHash}
			continue
		}
		task.Stuck = false
		newBusy[task.Name] = BusyStamp{Since: nowSeconds, Progress: task.ProgressHash}
	}
	return newBusy
}

// BlockerStatuses returns every task row's status, keyed by name.
//
// Vault-wide, not tracked-set-wide: a blocker may sit outside this topic's set,
// and resolving only within the set would read a genuine blocker as missing. That
// is why it lists the whole vault rather than reusing a subject's tracked rows —
// and why the fixture carries a task blocked by a page outside its own set.
//
// ⚠️ An unreachable index is an ERROR, never an empty map. An empty map reads as
// "no blocker is completed", which turns every blocked row into a blocked row —
// the same fail-open shape the task scan refuses.
func BlockerStatuses(ctx context.Context, tasks TaskSource, vault string) (map[string]string, error) {
	out := map[string]string{}
	if tasks == nil {
		return nil, errors.Wrapf(ctx, ErrNoTaskSource, "blocker statuses of %s", vault)
	}
	rows, err := tasks.ListTasks(ctx, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list tasks of %s", vault)
	}
	// Only the status is needed, and status is on the shallow row, so this never
	// reads a body — the same shallow split the tracked-set scan makes.
	for _, row := range rows {
		out[row.Name] = row.Status
	}
	return out, nil
}

// ApplyBlockedUpstream sets BlockedByUnmet and BlockedUpstream.
//
// A row is blocked while AT LEAST ONE named blocker is not completed. A missing,
// unreadable, aborted or status-less blocker counts as unmet. An empty
// `blocked_by` satisfies the clause vacuously, so it never makes a row blocked.
func ApplyBlockedUpstream(tasks []Task, statuses map[string]string) {
	for i := range tasks {
		unmet := make([]string, 0)
		for _, name := range tasks[i].BlockedBy {
			if statuses[name] != "completed" {
				unmet = append(unmet, name)
			}
		}
		tasks[i].BlockedByUnmet = unmet
		tasks[i].BlockedUpstream = len(unmet) > 0
	}
}

// ParkThreshold reads the armed cadence and returns 2x its interval.
//
// The basis is ALWAYS returned and the caller always prints it: a silent default
// is the defect this exists to remove. Without a cadence record the threshold is
// the fixed 1800 seconds and armed is false.
func ParkThreshold(
	cfg Config,
	branch, subject string,
	now time.Time,
) (seconds int, basis string, armed bool) {
	slug, err := Slug(context.Background(), subject)
	if err != nil {
		return defaultParkSeconds,
			"no cadence record for " + subject + "; fixed 1800s", false
	}
	path := stateReadPath(cfg, branch+"--"+slug+".cadence")
	raw, err := os.ReadFile(path)
	if err == nil {
		if interval, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil &&
			interval > 0 {
			return 2 * interval,
				"2 x cadence " + strconv.Itoa(interval) + "s (armed) from " + path, true
		}
	}
	return defaultParkSeconds, "no cadence record at " + path + "; fixed 1800s", false
}

// ParkedOnUnregisteredGate reports a live worker parked on a gate the feed never
// registered. All eight conditions are required.
func ParkedOnUnregisteredGate(
	t Task,
	now time.Time,
	parkSeconds int,
	registry map[string]RegistryRecord,
) bool {
	if finishedStatus(t.Status) {
		return false
	}
	if t.Phase != "execution" {
		return false
	}
	if OpenBoxCount(t.Met) < 1 {
		return false
	}
	if t.Mtime.IsZero() {
		return false
	}
	if now.Sub(t.Mtime) < time.Duration(parkSeconds)*time.Second {
		return false // working — the file moved inside the threshold
	}
	if t.FeedGate {
		return false // a registered gate — the feed row is the report
	}
	if t.Liveness != LivenessLive {
		return false // no live owner — orphan or stuck, not a park
	}
	if t.InFlight {
		return false // working — the session is mid-tool-call
	}
	return true
}

// ApplyUnregisteredParks sets FeedGate and UnregisteredPark on every row.
//
// It reads t.Session only, never the whole id set, so the feed-derived flags agree
// about whose record they read.
func ApplyUnregisteredParks(
	ctx context.Context,
	cfg Config,
	tasks []Task,
	feed map[string]FeedRecord,
	records []FeedRecord,
	registry map[string]RegistryRecord,
	now time.Time,
	parkSeconds int,
) {
	gc := parkGateContext(ctx, tasks, records)
	for i := range tasks {
		sid := tasks[i].Session
		tasks[i].FeedGate = sid != "" && IsOpenGate(ctx, feed[sid], gc)
		tasks[i].InFlight = SessionInFlight(ctx, cfg, sid, registry, now)
		tasks[i].UnregisteredPark = ParkedOnUnregisteredGate(
			tasks[i], now, parkSeconds, registry)
	}
}

// parkGateContext carries the pane set and the task-status lookup the gate
// predicate needs at the parks pass.
//
// The pane set is built from the full record list, not from the collapsed feed:
// the reference derives it from the records it read, and a pane whose gate record
// lost the one-per-session collapse is invisible to names_peer_gate otherwise.
func parkGateContext(ctx context.Context, tasks []Task, records []FeedRecord) GateContext {
	status := make(map[string]string, len(tasks))
	for _, task := range tasks {
		if task.Session != "" {
			status[task.Session] = task.Status
		}
	}
	gc := GateContext{
		TaskStatus: func(rec FeedRecord) string {
			return status[rec.SessionID]
		},
	}
	// The pane set is the first pass, and it carries the same task-status lookup
	// the second pass uses: the reference's first pass is not context-free, so a
	// zero context here would suppress a live closer the reference shows.
	gc.Panes = openPanes(ctx, records, gc)
	return gc
}

// ApplyExternalWaits sets ExternalWait from the row's current owner's newest Stop
// record.
//
// records is a session-id → newest Stop record map (NewestStopRecords over the
// event-log fold), never the collapsed one-record-per-session feed: the fold's
// collapse keeps the first record (or a raised gate), so an older Stop carrying
// `⏰ Ends:` would file a row external forever and a newer Stop declaring one
// would be missed (the reader's `roundreadings/wait.go` `EndsSlot` tie-break).
//
// A row with an open gate (FeedGate) is never an external wait: a raised gate is
// the worker asking the human, not a machine-watched wait. ApplyUnregisteredParks
// runs before this and sets FeedGate.
func ApplyExternalWaits(tasks []Task, records map[string]FeedRecord) {
	for i := range tasks {
		sid := tasks[i].Session
		tasks[i].ExternalWait = sid != "" && !tasks[i].FeedGate && IsExternalWait(records[sid])
	}
}

// NewestStopRecords picks each session's newest Stop record from the event-log
// fold.
//
// The attention log is append-only, so every Stop record a session ever wrote
// stays in the fold; the declaration is the NEWEST one only. Ties keep the first
// seen (the fold is ordered by item id, so the choice is stable).
func NewestStopRecords(records []FeedRecord) map[string]FeedRecord {
	out := make(map[string]FeedRecord)
	for _, rec := range records {
		if rec.Event != "Stop" || rec.SessionID == "" {
			continue
		}
		prev, ok := out[rec.SessionID]
		if !ok || rec.TS > prev.TS {
			out[rec.SessionID] = rec
		}
	}
	return out
}

// ApplyDeclaredWaits sets DeclaredWaitActive from the row's own declared_wait.
//
// A present-but-empty or null-spelled value is not a declaration. The flag is
// RENDER-ONLY and is not a Digest input.
func ApplyDeclaredWaits(tasks []Task) {
	for i := range tasks {
		raw := strings.TrimSpace(tasks[i].DeclaredWait)
		tasks[i].DeclaredWaitActive = raw != "" && !yamlNulls[raw]
	}
}

// SessionInFlight reports whether a session is mid-tool-call.
//
// Three limbs in order: the registry's status, the session's open tool marker, and
// the transcript mtime. False means "not proven in flight", never "dead".
func SessionInFlight(
	ctx context.Context,
	cfg Config,
	sid string,
	registry map[string]RegistryRecord,
	now time.Time,
) bool {
	if sid == "" {
		return false
	}
	if rec, ok := registry[sid]; ok {
		if rec.Status == "shell" {
			return true
		}
		if rec.Status == "waiting" {
			return false
		}
	}
	if cfg.inFlight != nil {
		if cfg.inFlight.marker(cfg, sid).inFlight(now) {
			return true
		}
		return cfg.inFlight.transcript(cfg, sid).inFlight(now)
	}
	if markerInFlight(filepath.Join(cfg.ToolMarkerDir, sid+".tool.json"), now) {
		return true
	}
	return transcriptInFlight(cfg, sid, now)
}

// markerInFlight reads one `<sid>.tool.json` marker.
func markerInFlight(path string, now time.Time) bool {
	return readMarkerFact(path).inFlight(now)
}

// transcriptInFlight checks both transcript shapes against the live window.
//
// The nested shape is a glob over every project directory, so it lists all of
// them for ONE session id. A pass that carries a transcript index (PrepareShared)
// answers the same candidates from its one listing instead.
func transcriptInFlight(cfg Config, sid string, now time.Time) bool {
	return readTranscriptFact(cfg, sid).inFlight(now)
}

// finishedStatus reports whether a page's status means its work is over. `hold` is
// not finished: it is a pause the operator ends.
func finishedStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "completed", "aborted":
		return true
	default:
		return false
	}
}
