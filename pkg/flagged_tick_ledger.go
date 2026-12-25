// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/bborbe/errors"
)

// readRows bounds one predicate read.
//
// The real script takes ~2 minutes; a hung read would otherwise stall the single
// goroutine and every later tick with it.
//
// It returns a SNAPSHOT, not just the eligible rows: a source that can answer all
// three per-tick reads from one download is asked once, so the close pass and the
// deferred count stop re-listing every kind. A source that cannot (a fixture, the
// exec source) is read per consumer exactly as before, through the same optional
// interfaces the tick used to probe at each call site.
func (t *FlaggedTick) readRows(ctx context.Context) (FlaggedRowSnapshot, error) {
	timeout := t.ReadTimeout
	if timeout <= 0 {
		timeout = predicateTimeout
	}
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if snapshotter, ok := t.Source.(FlaggedRowSnapshotter); ok {
		snap, err := snapshotter.Snapshot(readCtx)
		if err != nil {
			return FlaggedRowSnapshot{}, errors.Wrap(ctx, err, "read flagged rows")
		}
		return snap, nil
	}
	rows, err := t.Source.Rows(readCtx)
	if err != nil {
		return FlaggedRowSnapshot{}, errors.Wrap(ctx, err, "read flagged rows")
	}
	snap := FlaggedRowSnapshot{Rows: rows}
	if source, ok := t.Source.(ClosableRowSource); ok {
		snap.ClosableRows, snap.ClosableErr = source.ClosableRows(readCtx)
		snap.ClosableRead = true
	}
	if source, ok := t.Source.(DeferredRowSource); ok {
		snap.DeferredRows, snap.DeferredErr = source.DeferredRows(readCtx)
		snap.DeferredRead = true
	}
	return snap, nil
}

// ledgerRows reads the ledger once for a tick.
//
// A nil result means the read could not run. Every consumer degrades to its
// empty-map behaviour rather than refusing rows: the store is a safety margin
// here, not a gate, and turning a store outage into a fleet-wide stall is the
// failure this shape exists to avoid.
func (t *FlaggedTick) ledgerRows(ctx context.Context) []LedgerRow {
	rows, _ := t.ledgerRowsOK(ctx)
	return rows
}

// ledgerRowsOK is ledgerRows plus whether the read answered. The tick's
// `live_count_source=` diagnostic reuses this answer instead of paying a second
// ledger read inside the spawn-cap census.
func (t *FlaggedTick) ledgerRowsOK(ctx context.Context) ([]LedgerRow, bool) {
	return t.readLedgerRowsOK(ctx, t.Ledger)
}

// openableLedgerRows serves the read-only Openable endpoint.
//
// It reads the snapshot when one is wired, and the raw ledger otherwise. The
// endpoint is read per board request and never nudges, so a five-second-old row
// can only make it report a row as openable that the tick would hold — the
// residual divergence its own comment already documents. The tick's guard path
// deliberately does NOT come through here: a spawn missed there reopens a row
// that is already running.
func (t *FlaggedTick) openableLedgerRows(ctx context.Context) []LedgerRow {
	if t.SnapshotLedger != nil {
		return t.readLedgerRows(ctx, t.SnapshotLedger)
	}
	return t.ledgerRows(ctx)
}

func (t *FlaggedTick) readLedgerRows(ctx context.Context, reader LedgerReader) []LedgerRow {
	rows, _ := t.readLedgerRowsOK(ctx, reader)
	return rows
}

func (t *FlaggedTick) readLedgerRowsOK(
	ctx context.Context, reader LedgerReader,
) ([]LedgerRow, bool) {
	if reader == nil {
		return nil, false
	}
	var rows []LedgerRow
	var err error
	if tickReader, ok := reader.(LedgerTickReader); ok {
		rows, err = tickReader.TickRows(ctx)
	} else {
		rows, err = reader.Rows(ctx)
	}
	if err != nil {
		// ⚠️ Both consumers go dark on this failure, not just the guard: a tick
		// that opened rows while the store was down logs no `resume_delay=` at
		// all. Naming only the guard would leave an operator reading this line
		// during an outage with no idea the metric is dark too.
		t.logf("flagged-tick: ledger read failed, recently-spawned guard and "+
			"resume_delay measurement inactive: %v", err)
		return nil, false
	}
	return rows, true
}

// endedSessions returns the session ids whose ledger status is terminal.
//
// It exists so a skip can be labelled truthfully: `not-absent` asserts the
// predicate could not prove the session gone, and a terminal ledger status is
// proof that it is. Unlike recentlySpawned, this does NOT skip terminal rows —
// they are the whole point.
func endedSessions(rows []LedgerRow) map[string]struct{} {
	// LAST ROW WINS, per the ledger's own contract. "Any terminal row" is wrong:
	// a session that is resumed keeps its id, and its later row re-opens the
	// status to `running`. Scanning for any terminal row would then mark a LIVE
	// session dead and label its skip not-absent-dead, which is the exact lie
	// this function exists to stop. Caught in review 2026-11-19.
	last := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.SessionID == "" {
			continue
		}
		last[row.SessionID] = row.Status
	}
	out := make(map[string]struct{}, len(last))
	for sessionID, status := range last {
		if terminalLedgerStatuses[status] {
			out[sessionID] = struct{}{}
		}
	}
	return out
}

// sessionStore returns the wrapper's durable child table, resolving it from the
// state directory when none was injected.
//
// main.go wires no Sessions, so in the daemon the field is always nil — a caller
// that treated nil as "no children" would read an empty table forever. Resolving
// here is what mergeChildSpawnTimes already did inline.
func (t *FlaggedTick) sessionStore(ctx context.Context) SessionStore {
	if t.Sessions != nil {
		return t.Sessions
	}
	dir, err := SessionRoot(ctx, "", t.Home, t.Getenv)
	if err != nil {
		t.logf("flagged-tick: session state dir unavailable: %v", err)
		return nil
	}
	return NewSessionStore(dir)
}

// childLiveness maps a session id to whether its child process is still alive,
// read once per tick from the wrapper's own session store.
//
// It exists for decision()'s "provably gone" test. A terminal ledger entry is
// not proof of death: a session whose turn closed keeps running until it exits
// (measured 2026-11-23 — `done` at 19:14:19, pid alive until 20:13:30). The
// child table is the only source that answers "is the process still there".
//
// A session ABSENT from the map is not provably gone — only an explicit `false`
// admits a row. A registry-only session has already been proved live by the
// registry, and a missing record proves nothing.
//
// An unreadable store yields an empty map, which admits nothing: a failed read
// must not be read as "every child is gone".
func (t *FlaggedTick) childLiveness(ctx context.Context) (map[string]bool, error) {
	records, err := t.childRecords(ctx)
	if err != nil {
		t.logf("flagged-tick: child table read failed, no row is provably gone: %v", err)
		return map[string]bool{}, err
	}
	return childLivenessFrom(records), nil
}

// childRecords lists the child table once. Both the liveness map and the
// spawn-time merge are built from the same listing, so one tick pays for one
// List instead of two.
func (t *FlaggedTick) childRecords(ctx context.Context) ([]SessionRecord, error) {
	store := t.sessionStore(ctx)
	if store == nil {
		return nil, nil
	}
	return store.List(ctx)
}

// childLivenessFrom answers childLiveness from a listing already read.
func childLivenessFrom(records []SessionRecord) map[string]bool {
	out := map[string]bool{}
	for _, record := range records {
		// A pid of 0 names no process. Treat the record as unknown rather than
		// gone: admitting it would open a second session on a child that may
		// simply not have written its pid yet.
		if record.ID == "" || record.ChildPID <= 0 {
			continue
		}
		out[record.ID] = pidAlive(record.ChildPID)
	}
	return out
}

// childTable reads the child table once per tick and returns both answers the
// tick needs from it: the live-by-session map and the spawn-time merge into
// recent. Measured on the v0.597.8 profile: mergeChildSpawnTimes 0.05 s over 4
// runs, all of it sessionStore.List — a second List for childLiveness followed.
func (t *FlaggedTick) childTable(
	ctx context.Context, recent map[string]time.Time,
) (map[string]bool, error) {
	records, err := t.childRecords(ctx)
	if err != nil {
		t.logf("flagged-tick: child table read failed, recently-spawned guard is ledger-only: %v", err)
		t.logf("flagged-tick: child table read failed, no row is provably gone: %v", err)
		return map[string]bool{}, err
	}
	mergeChildSpawnTimesFrom(records, recent)
	return childLivenessFrom(records), nil
}

// endedAtBySession maps a session id to the instant its last turn ended, which
// is the start of clock for the resume-delay measurement.
//
// It is a package function rather than a method, and `recentlySpawned` lost its
// receiver in the same change, so that ONE ledger read can feed both. That shape
// matches the rest of this file (`formatCounts`, `reasonClass`, `orderFlaggedRows`,
// `labelKey`, `neverOpened` are all package-level), and neither function holds
// state: the alternative is two reads of the same store in one tick, which could
// disagree and leave the measurement describing a fleet state the decision never
// saw.
//
// ⚠️ It must NOT skip terminal ledger rows, unlike recentlySpawned below. A
// closed row is precisely the one being resumed: `ended_at` is written by the
// turn end that closed it, so skipping terminal rows would empty the map for
// exactly the rows this measurement exists for, and the metric would read as
// "never measurable" on a fleet where it should be at its largest.
func endedAtBySession(rows []LedgerRow) map[string]time.Time {
	out := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		if row.SessionID == "" || row.EndedAt == nil {
			continue
		}
		at, parseErr := time.Parse(time.RFC3339, *row.EndedAt)
		if parseErr != nil {
			continue
		}
		if prev, ok := out[row.SessionID]; !ok || at.After(prev) {
			out[row.SessionID] = at
		}
	}
	return out
}

// recentlySpawned maps session id — and, for a never-opened row, labelKey(task
// name) — to its ledger spawn time.
func recentlySpawned(rows []LedgerRow) map[string]time.Time {
	out := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		// A spawn the ledger has CLOSED is not a spawn to stay away from.
		//
		// The window exists so a row whose session has not yet registered is not
		// opened a second time, and that hazard is gone once the session has
		// ended. Keeping a closed spawn in this map suppresses a row whose
		// worker finished its turn WITHOUT finishing the task: the row is dark,
		// eligible, and untouched for the rest of the window. Measured
		// 2026-11-16 17:47 — 30 of 33 ABSENT rows suppressed, the oldest at 84
		// minutes, every one of their ledger entries already terminal.
		//
		// ⚠️ One direction only, like every reader of this field: a terminal
		// status proves the session ENDED; every other value, an absent one
		// included, proves nothing and still suppresses.
		if terminalLedgerStatuses[row.Status] {
			continue
		}
		at, parseErr := time.Parse(time.RFC3339, row.SpawnedAt)
		if parseErr != nil {
			continue
		}
		out[row.SessionID] = at
		// A never-opened row has no session id to look up, so its spawn is also
		// filed under its label — the task name both spawn paths record. Without
		// this the next tick, which can come before the worker writes its
		// `claude_session_id`, would open the same row a second time.
		if row.Label != "" {
			key := labelKey(row.Label)
			if prev, ok := out[key]; !ok || at.After(prev) {
				out[key] = at
			}
		}
	}
	return out
}

// mergeChildSpawnTimes adds the spawn times of the wrapper's own live children.
//
// This is what keeps the double-open guard alive while the attention-controller
// is down: the durable per-session `record.json` is on disk, so it answers when
// the ledger cannot. A record whose child pid is gone is not a spawn to stay away
// from, and a record with no pid check would suppress a row forever.
func (t *FlaggedTick) mergeChildSpawnTimes(ctx context.Context, out map[string]time.Time) {
	records, err := t.childRecords(ctx)
	if err != nil {
		t.logf("flagged-tick: child table read failed, recently-spawned guard is ledger-only: %v", err)
		return
	}
	mergeChildSpawnTimesFrom(records, out)
}

// mergeChildSpawnTimesFrom adds the spawn times of the wrapper's own live
// children from a listing already read.
func mergeChildSpawnTimesFrom(records []SessionRecord, out map[string]time.Time) {
	for _, record := range records {
		if record.ID == "" || !pidAlive(record.ChildPID) {
			continue
		}
		if prev, ok := out[record.ID]; !ok || record.StartedAt.After(prev) {
			out[record.ID] = record.StartedAt
		}
	}
}

// labelKey is the recently-spawned map's key for a spawn found by label.
//
// The prefix keeps a label from ever colliding with a session id. The key carries
// no vault — the ledger row does not record one — so two same-named tasks in
// different vaults suppress each other for one window. That errs toward not
// opening, never toward a duplicate.
func labelKey(label string) string {
	return "label:" + label
}

// neverOpened reports whether the row is a flagged row that has never had a
// session: the predicate read its liveness as `none` because there was no id to
// probe, and routed it to a fresh open (`create`) or the operator's own
// workspace (`direct`).
//
// ⚠️ The empty session id is load-bearing. Under `--no-liveness` the predicate
// reports `none` for EVERY row, including ones that do have a session — and
// opening those fresh would start a second conversation beside a live one.
//
// ⚠️ Tasks only. For a goal or topic the predicate returns `create` whenever its
// manager chain is live OR unreadable (it routes to `open-manager` only on a
// proven-dead chain), so admitting a goal/topic `none`+`create` row would open a
// duplicate manager beside a live one.
func neverOpened(row FlaggedRow) bool {
	if row.Kind != "task" || row.Liveness != "none" || row.SessionID != "" {
		return false
	}
	return row.Branch == "create" || row.Branch == "direct"
}

// neverOpenedManager reports whether the row is a goal or topic with no session
// at all, on the predicate's `create` branch.
//
// ⚠️ Unlike neverOpened this is NOT sufficient to open: the predicate returns
// `create` for a goal or topic whose manager chain is live OR unreadable, so the
// tick probes the registry (see rowFreshness) before treating it as fresh.
func neverOpenedManager(row FlaggedRow) bool {
	if row.Kind != "goal" && row.Kind != "topic" {
		return false
	}
	if row.Liveness != "none" || row.SessionID != "" {
		return false
	}
	// ⚠️ `ResolveBranch` returns `open-manager` for a goal or topic whose chain is
	// PROVEN dead — it never returns `create` for these kinds. Requiring `create`
	// alone meant this branch never matched a real source row, so every flagged
	// goal and topic was skipped as `not-absent` and the feature opened nothing.
	// Measured 2026-11-21: two flagged never-opened rows, `branch: open-manager`,
	// `liveness: none`, `session_id: null` — the tick logged `opened=0` and
	// `not-absent:15` on every cycle.
	return row.Branch == "create" || row.Branch == "open-manager"
}
