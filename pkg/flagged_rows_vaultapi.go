// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// kindDirs are the folder names each kind may live under, in probe order.
//
// The vault generations name these differently (`25 Tasks` after the 2026-09-13
// renumbering, `24 Tasks` before it, `tasks` in the older vaults), so the lister
// probes all of them rather than assuming one.
var kindDirs = []struct {
	Kind string
	Dirs []string
}{
	{"task", []string{"25 Tasks", "24 Tasks", "tasks"}},
	{"goal", []string{"24 Goals", "23 Goals", "Goals"}},
	{"topic", []string{"23 Topics", "Topics"}},
}

// taskDirsFromKindDirs returns the task folders, in probe order.
//
// The opener (`taskText`) reads this same list, so the row lister and the
// open path cannot disagree about where a task page lives. When they did, a
// row the lister had just read from `tasks/` was refused `missing-row` by the
// opener, which only knew `25 Tasks` and `24 Tasks`.
func taskDirsFromKindDirs() []string {
	for _, kind := range kindDirs {
		if kind.Kind == "task" {
			return kind.Dirs
		}
	}
	return nil
}

// ChildLister lists the supervisor's child table.
//
// One method, not the whole `Supervisor`: this source reads children to derive
// liveness and never adopts, answers or spawns, so a narrower dependency is both
// honest about what it touches and cheap to fake.
type ChildLister interface {
	List(ctx context.Context) ([]Session, error)
}

// VaultAPIFlaggedRowsSource answers the eligible flagged rows by asking the local
// vault-api, replacing the scan that read every vault page on every tick.
//
// The eligibility predicate — flagged, open, due — now lives in the index, so the
// tick and every other consumer of "which rows are eligible" cannot disagree, and
// the tick no longer walks three vault directories to answer it.
//
// The enrichment stays here, because it is knowledge only this process has:
// liveness (registry, child table, heartbeats), owner/branch resolution and the
// spawn decision. vault-api answers "which rows are eligible", not "may this row
// open now".
type VaultAPIFlaggedRowsSource struct {
	// Client answers eligibility and the per-record frontmatter.
	Client VaultAPIClient
	// Supervisor supplies the child table, one of the two primary liveness
	// sources. It takes the one method this source uses rather than the whole
	// Supervisor surface.
	Supervisor ChildLister
	// Heartbeats is corroboration only and may be nil: a store outage must not
	// hide a live worker, and it never creates a verdict.
	Heartbeats HeartbeatReader
	Registry   SessionRegistry
	// Parked reports a declared external wait on the row's own last closer. nil
	// means "none declared", which is what a caller with no park store knows.
	Parked func(sessionID string) bool
	// Now supplies the clock the defer check reads. nil means wall-clock, which is
	// what a caller with no injected clock (a test, a one-shot probe) expects.
	Now libtime.CurrentDateTimeGetter
	// TaskIndex receives the session-id index built from this snapshot's task
	// rows. nil means "nobody wants it" and the publish is skipped, which is what
	// every caller that has no resume guard in front of it gets.
	TaskIndex *TaskIndexHolder
	// Shared receives every successful full snapshot — the projected index rows
	// and the flagged rows derived from them — so the session census can resolve
	// its anchors and fleet rows from the flagged tick's read instead of
	// downloading the same index every 60 s tick. The published time is the
	// read's start. nil skips the publish.
	Shared *SharedIndexSnapshot
}

// subjectIndex is what one scan of a vault's subject pages yields: the goal →
// topic map, every subject's recorded manager session, and each goal's own
// `defer_date`.
type subjectIndex struct {
	TopicOf  map[string]string
	Sessions map[string]string
	// DeferDateOf is each goal's `defer_date`, keyed by vault + goal title. A task
	// carries its own `defer_date` on its record endpoint; the parent goal's date
	// lives only on the goal's list projection. Without this map a task under a
	// deferred goal — carrying no date of its own — read as a stalled row and
	// counted broken, although it waits on a date that will pass on its own.
	DeferDateOf map[string]string
}

// FlaggedRowSnapshot is one tick's complete read of the index: every consumer's
// row set derived from ONE unfiltered list per kind.
//
// It exists because the readers used to list every kind independently — Rows,
// ClosableRows and DeferredRows each ran their own ListAll per kind, so a single
// tick downloaded the whole vault nine times and `HTTPVaultAPIClient.ListAll` was
// the daemon's largest allocator (3 426 MB cumulative, 20.75 % of alloc_space over
// a 150 s window, measured 2026-12-11).
type FlaggedRowSnapshot struct {
	// Rows is the eligible set, exactly what Rows() returns.
	Rows []FlaggedRow
	// ClosableRows is the auto-close candidate set, and ClosableRead reports
	// whether this snapshot actually produced it. A snapshot that did not — a set
	// restored from disk, or a source with no close pass — leaves it false and the
	// tick falls back to ClosableRowSource exactly as before.
	ClosableRows []ClosableRow
	ClosableRead bool
	// ClosableErr is the close pass's read failure. It is carried rather than
	// returned because it must NOT fail the eligible read: a liveness-store outage
	// disables the close pass, it does not blind the tick.
	ClosableErr error
	// DeferredRows is the count-only deferred set, and DeferredRead reports whether
	// this snapshot produced it. DeferredErr is its read failure, carried for the
	// same reason as ClosableErr.
	DeferredRows []FlaggedRow
	DeferredRead bool
	DeferredErr  error
	// ReadAt is when this row set was read from the source. The tick's row cache
	// sets it to the live read's start or to a persisted set's read time; zero
	// means unknown. The open path carries a row's page only while the snapshot
	// is within the served-set bound, so an old cached set or a stale read after
	// predicate failures cannot bypass the open refusals.
	ReadAt time.Time
	// The unfiltered task projection is deliberately NOT a field here. It was one
	// — `TaskRows []VaultAPIRow` — and the tick's row cache then held the whole
	// task list of every vault between refreshes (97.14 MiB on v0.493.0, profile
	// 18:17:22, pid 39899), although its only reader was the task index built in
	// Snapshot. The index (9.11 MiB) is what answers "which task does this session
	// hold"; the full rows were a second copy of the same read retained for the
	// life of the cache. Snapshot now builds the index from the local read and
	// lets the unfiltered rows go.
}

// FlaggedRowSnapshotter is a source that can answer every per-tick read from one
// snapshot. A source that does not implement it is read per consumer, exactly as
// before — which is what the pre-snapshot fixtures get.
type FlaggedRowSnapshotter interface {
	Snapshot(ctx context.Context) (FlaggedRowSnapshot, error)
}

// Snapshot reads every kind once and derives all three consumer sets from it.
//
// This is the per-tick read: one ListAll per kind, shared by the eligible rows,
// the close pass and the deferred count, so the three cannot disagree about what
// the vault contained and the tick stops paying for the same download three times.
func (s VaultAPIFlaggedRowsSource) Snapshot(ctx context.Context) (FlaggedRowSnapshot, error) {
	// readAt is when the read STARTS, not when it finishes: a consumer that
	// guards its use of the published rows with a page's mtime (the answer-tier
	// TaskIndexCache.TaskOf) must treat any page written after this instant as
	// possibly newer than the rows, including one edited while the read was in
	// flight. Publishing the completion time instead would let a page edited
	// during the read keep an mtime before the snapshot and be answered stale.
	started := s.now()
	allByKind, fetchedAt, err := s.allRowsAt(ctx)
	if err != nil {
		return FlaggedRowSnapshot{}, err
	}
	// A cached row list was fetched up to the read cache's TTL before this call,
	// so the snapshot's time is the OLDEST instant any of its rows was fetched:
	// a page written after that instant may be newer than the cached row and
	// must fall back to the direct read.
	readAt := started
	if !fetchedAt.IsZero() && fetchedAt.Before(readAt) {
		readAt = fetchedAt
	}
	rows, err := s.rowsFrom(ctx, allByKind)
	if err != nil {
		return FlaggedRowSnapshot{}, err
	}
	snap := FlaggedRowSnapshot{
		Rows:         rows,
		DeferredRows: deferredRowsFrom(allByKind),
		DeferredRead: true,
	}
	// The index is published here, from the same read, so the resume guard stops
	// opening every task file in every vault to learn one field. It is built from
	// the UNFILTERED task rows because the guard's question — is this session's
	// task finished — is exactly the one the eligible set has already answered by
	// dropping the terminal rows. The rows themselves stay local: the index is the
	// only thing retained from them, so the unfiltered task projection is not
	// pinned in the tick's row cache between refreshes.
	s.TaskIndex.Set(NewTaskIndexFromIndexRows(allByKind["task"]))
	// A close-pass read failure is recorded, never returned: the eligible read is
	// the tick's primary answer and a liveness-store outage must not blind it. The
	// tick logs the error and skips the close pass, exactly as it did when it called
	// ClosableRows directly.
	closable, closableErr := s.closableRowsFrom(ctx, allByKind)
	snap.ClosableRead, snap.ClosableErr = true, closableErr
	if closableErr == nil {
		snap.ClosableRows = closable
	}
	// Publish the whole read for the consumers that would otherwise repeat it:
	// the session census resolves its anchors and fleet rows from this snapshot
	// instead of downloading the same index every 60 s tick. The time carried is
	// the read's START (readAt), so a page written while the read ran is older
	// than nothing: its mtime is after readAt and the consumer falls back.
	s.Shared.Publish(allByKind, rows, readAt)
	return snap, nil
}

// Rows asks vault-api which rows are eligible and enriches each answer.
//
// A vault-api outage returns ErrVaultAPIUnavailable, never an empty slice. The two
// are opposite answers — "nothing to do" versus "I do not know" — and a tick that
// read an outage as an empty set would silently drop every row the operator
// flagged. The caller decides: skip the tick, or serve the last good set.
func (s VaultAPIFlaggedRowsSource) Rows(ctx context.Context) ([]FlaggedRow, error) {
	allByKind, err := s.allRows(ctx)
	if err != nil {
		return nil, err
	}
	return s.rowsFrom(ctx, allByKind)
}

// rowsFrom is Rows against a list already read, so the tick's snapshot and the
// openable route cannot disagree about which rows are eligible.
// liveVerdictIndex reads the child table, heartbeats and registry once and
// returns the two liveness indexes.
//
// The first error is a fatal child-table read. The second is the registry read
// failure: it is NOT fatal to the reopen path (it makes every row UNKNOWN, which
// the branch partition carries), but it IS fatal to the close path, which must
// not close on no evidence. Returning them separately lets each caller decide.
func (s VaultAPIFlaggedRowsSource) liveVerdictIndex(ctx context.Context) (
	map[string]LivenessState, map[string]bool, error, error,
) {
	children, err := s.Supervisor.List(ctx)
	if err != nil {
		return nil, nil, nil, errors.Wrap(ctx, err, "list children")
	}
	var heartbeats []HeartbeatRow
	if s.Heartbeats != nil {
		if rows, readErr := s.Heartbeats.Rows(ctx); readErr == nil {
			heartbeats = rows
		}
	}
	verdicts, verdictErr := LivenessVerdicts(ctx, s.Registry, children, heartbeats)
	liveByID, liveByName := indexVerdicts(verdicts)
	return liveByID, liveByName, verdictErr, nil
}

func (s VaultAPIFlaggedRowsSource) rowsFrom(
	ctx context.Context, allByKind map[string][]IndexRow,
) ([]FlaggedRow, error) {
	liveByID, liveByName, verdictErr, err := s.liveVerdictIndex(ctx)
	if err != nil {
		return nil, err
	}
	// A registry read failure is NOT fatal here: it makes every row's liveness
	// UNKNOWN, which is an answer the branch partition already carries (`unknown`
	// / `degraded`). Failing the whole scan would turn a probe outage into "no
	// rows", the direction that silently drops work.

	index := subjectIndexFrom(allByKind)
	// The blocker statuses come from the same read: the old scan resolved each
	// blocker by reading its file, and a completed blocker must still be dropped or
	// its row stays blocked forever.
	statuses := blockerStatusesFrom(allByKind)

	rows := make([]FlaggedRow, 0)
	for _, kind := range kindDirs {
		eligible, listErr := s.Client.List(ctx, kind.Kind)
		if listErr != nil {
			return nil, listErr
		}
		// The eligibility query is flag-based, so a row carrying `running` but no
		// flag is absent from `eligible`. It used to be recovered by scanning the
		// unfiltered list of every kind; vault-api now answers `running=true`
		// directly, so that scan of every row is gone. The union stays additive
		// only: the flagged set is exactly what the index computed.
		running, runErr := s.Client.ListRunning(ctx, kind.Kind)
		if runErr != nil {
			return nil, runErr
		}
		for _, item := range unionRunning(eligible, running) {
			row, ok, rowErr := s.rowForItem(
				ctx, kind.Kind, item, index, statuses, liveByID, liveByName, verdictErr,
			)
			if rowErr != nil {
				// One page's read failure is that ROW's failure, never the whole
				// read's. A single unreadable page must not 500 the flagged read for
				// every vault family; the tick refuses this row by name and the
				// readable rows below still return. The row carries only what the
				// index already served (kind, vault, title, flag), which is enough to
				// name it in the payload and in the tick's refusal.
				rows = append(rows, FlaggedRow{
					Kind:     kind.Kind,
					Vault:    item.Vault,
					Name:     item.Title,
					Flag:     item.Flag,
					Priority: item.Priority,
					RowError: rowErr.Error(),
				})
				continue
			}
			if ok {
				// Set here, not in rowForItem, which is at its length budget. row.BlockedBy
				// is already the filtered list, so this sees exactly what the tick holds.
				row.BlockedNeverClears, row.BlockedUnresolvable, row.BlockedPageDefect = blockersUnresolvable(
					row.BlockedBy, item.Vault, kind.Kind, statuses,
				)
				rows = append(rows, row)
			}
		}
	}
	return s.admitAbsentGoalManagers(rows, index), nil
}

// DeferredRows lists every flagged in-progress row that carries a `defer_date` —
// the CANDIDATES for "the eligibility query hid this row".
//
// It deliberately does NOT decide whether the date has passed. The tick's own
// query (`due=now`) already applied vault-api's rule, and the count's deferred
// set is defined against that rule: `appendDeferredStates` drops every key the
// tick considered, so a row survives only if the index's query hid it. Nothing
// else hides a flagged in-progress row from the tick — `reportable` checks
// `status` alone, and the goal/topic query has no `due` filter — so what remains
// is exactly the deferred set, measured, not re-derived.
//
// ⚠️ Re-deriving it here was wrong twice. A 10-character copy dropped rows
// deferred to later today (v0.89.1, defect C). Its replacement,
// `sweepgate.IsDeferred`, reads `YYYY-MM-DDT00:00:00Z` as a calendar date ("due
// today"), while vault-api reads the same value as an instant (UTC midnight, 01:00
// local). Between local and UTC midnight those rows were in neither set: the
// private count read 85 against 95 flagged at 00:10 on v0.89.2. Any second rule
// can disagree with the index the same way; a subtraction cannot.
//
// The `defer_date` requirement keeps a row that merely lags the tick's cached row
// set (flagged since the last refresh, never deferred) from being invented as
// deferred.
//
// It is a COUNT-ONLY read: these rows are never opened, handed to a gate or
// written to. The rows carry only what the state classifier reads — key, kind,
// session and the defer flag. They carry no cwd (the deferred count reads none),
// so these rows cannot be liveness-checked.
func (s VaultAPIFlaggedRowsSource) DeferredRows(ctx context.Context) ([]FlaggedRow, error) {
	allByKind, err := s.allRows(ctx)
	if err != nil {
		return nil, err
	}
	return deferredRowsFrom(allByKind), nil
}

// deferredRowsFrom is DeferredRows against a list already read, so the tick's
// snapshot and a single-shot caller cannot disagree about the deferred set.
func deferredRowsFrom(allByKind map[string][]IndexRow) []FlaggedRow {
	rows := make([]FlaggedRow, 0)
	for _, kind := range kindDirs {
		for _, item := range allByKind[kind.Kind] {
			if !item.Flag || item.Status != "in_progress" {
				continue
			}
			if strings.TrimSpace(item.DeferDate) == "" {
				continue
			}
			rows = append(rows, FlaggedRow{
				Kind:      kind.Kind,
				Vault:     item.Vault,
				Name:      item.Title,
				Role:      item.Role,
				Mode:      item.Mode,
				SessionID: item.SessionID,
				DeferDate: item.DeferDate,
				Deferred:  true,
				Flag:      true,
			})
		}
	}
	return rows
}

// ClosableRows lists every task, goal or topic row whose page says its session
// should not be running — `status: hold`, or an in-progress row deferred beyond
// DeferredAutoCloseFloor, or a finished one — and whose recorded session is LIVE.
//
// It is the tick's auto-close candidate set, disjoint from Rows: a held row is
// not `in_progress`, so Rows never returns it, and a deferred row Rows does
// return is HELD there rather than opened. A row with no recorded session has
// nothing to close and is dropped. Liveness is the same verdict Rows computes,
// so a row whose session already ended is not offered a close.
//
// A task's own `defer_date` is read from the typed list projection, like every
// other kind's, and a task with none inherits its parent goal's, exactly as
// rowForItem reads it.
func (s VaultAPIFlaggedRowsSource) ClosableRows(ctx context.Context) ([]ClosableRow, error) {
	allByKind, err := s.allRows(ctx)
	if err != nil {
		return nil, err
	}
	return s.closableRowsFrom(ctx, allByKind)
}

// closableRowsFrom is ClosableRows against a list already read, so the tick's
// snapshot pays for the download once and the close pass still fails closed on an
// unreadable liveness store.
func (s VaultAPIFlaggedRowsSource) closableRowsFrom(
	ctx context.Context, allByKind map[string][]IndexRow,
) ([]ClosableRow, error) {
	liveByID, _, verdictErr, err := s.liveVerdictIndex(ctx)
	if err != nil {
		return nil, err
	}
	if verdictErr != nil {
		// An unreadable liveness source is not evidence of a live session. Closing
		// on no evidence is the one thing the guards exist to prevent.
		return nil, errors.Wrap(ctx, verdictErr, "liveness verdicts")
	}
	index := subjectIndexFrom(allByKind)
	unfinished := sessionsWithUnfinishedPages(allByKind)
	rows := make([]ClosableRow, 0)
	for _, kind := range kindDirs {
		for _, item := range allByKind[kind.Kind] {
			// A session stays stamped on a page after it ends, so a finished page
			// says nothing about a session that holds another, open one.
			if terminalTaskStatus(item.Status) && unfinished[item.SessionID] {
				continue
			}
			row, ok := s.closableRow(ctx, kind.Kind, item, index, liveByID)
			if ok {
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

// sessionsWithUnfinishedPages is every session recorded on a page of any kind that
// is neither completed nor aborted.
func sessionsWithUnfinishedPages(allByKind map[string][]IndexRow) map[string]bool {
	sessions := map[string]bool{}
	for _, items := range allByKind {
		for _, item := range items {
			if !terminalTaskStatus(item.Status) {
				sessions[item.SessionID] = true
			}
		}
	}
	return sessions
}

// closableRow projects one row into the close pass's vocabulary, or reports
// that it is not closable.
func (s VaultAPIFlaggedRowsSource) closableRow(
	ctx context.Context,
	kind string,
	item IndexRow,
	index subjectIndex,
	liveByID map[string]LivenessState,
) (ClosableRow, bool) {
	if strings.TrimSpace(item.SessionID) == "" {
		return ClosableRow{}, false
	}
	if liveByID[item.SessionID] != LivenessLive {
		return ClosableRow{}, false
	}
	base := ClosableRow{Kind: kind, Vault: item.Vault, Name: item.Title, SessionID: item.SessionID}
	if item.Status == "hold" {
		base.Reason = "hold"
		base.Detail = "status: hold"
		return base, true
	}
	if terminalTaskStatus(item.Status) {
		base.Reason = closableFinished
		base.Detail = "status: " + item.Status
		return base, true
	}
	if item.Status != "in_progress" {
		return ClosableRow{}, false
	}
	// Every kind's typed list projection carries `defer_date`; no record fetch is
	// needed here.
	deferDate := item.DeferDate
	if strings.TrimSpace(deferDate) == "" && kind == "task" {
		deferDate = index.parentGoalDeferDate(item.Vault, item.Goals)
	}
	deferred := strings.TrimSpace(deferDate) != "" && sweepgate.DeferredBeyond(
		s.now(), sweepgate.Task{DeferDate: deferDate}, DeferredAutoCloseFloor,
	)
	// The wanted-state decision is the one the reconcile endpoint runs for a
	// single row: a row the page says should stop (`running: false`) closes a
	// live session exactly as a deferred row does, unless the operator's flag keeps
	// it running, and nothing else in progress is closable.
	if DecideReconcile(ReconcileFacts{
		Running:         item.Running,
		RunningSet:      item.RunningSet,
		OperatorFlagged: OperatorFlagged(item.Flag, item.FlagSetBy),
		Actual:          RowActualLive,
		HoldOrDeferred:  deferred,
	}) != ReconcileClose {
		return ClosableRow{}, false
	}
	if deferred {
		base.Reason = "deferred"
		base.Detail = deferDate
		return base, true
	}
	base.Reason = "stopped"
	base.Detail = "running: false"
	return base, true
}

// subjectIndex builds the goal → topic map and every subject's recorded manager
// session from the unfiltered goal and topic lists.
//
// An outage is returned rather than swallowed: a half-built index resolves owners
// wrongly and silently, which is worse than a skipped tick.
func (s VaultAPIFlaggedRowsSource) subjectIndex(ctx context.Context) (subjectIndex, error) {
	all, err := s.allRows(ctx)
	if err != nil {
		return subjectIndex{}, err
	}
	return subjectIndexFrom(all), nil
}

// allRows reads every row of each kind once. The subject index, the blocker
// statuses and the `running` union all need the unfiltered lists, so reading
// them per consumer cost five extra list requests per tick.
// indexFieldsByKind is the projection the unfiltered read asks vault-api for.
//
// It is the union of what the consumers of that read actually read: the subject
// index, the blocker statuses, the deferred count, the task index and the close
// pass. It is derived from those consumers, never from what a row happens to
// carry.
//
// A field missing here does not fail loudly — it arrives empty, and a consumer
// resolves a wrong owner, a wrong blocker or a wrong defer date with no error at
// all. That is why the parity test asserts per consumer rather than on a sample
// field, and why this list is the thing to re-read when a consumer starts reading
// a new one.
//
// `id` is load-bearing on the task set even though no index reads it: the close
// pass fetches a task's `defer_date` from its record endpoint, keyed by the row's
// id. Dropping it there stops every deferred task from ever being closed, and the
// only symptom is an empty close set — caught by the projecting fake, not by a
// compile error.
//
// `blocked_by` on the task set is LoadDueParkIndex's: its due-park loader asks
// for this same projection so the read cache serves it from the one unfiltered
// task list already downloaded per TTL, instead of a second 11.2 MB download
// (1.99 GB of the v0.597.4 1.7 h allocation profile).
var indexFieldsByKind = map[string][]string{
	"task": {
		"id", "title", "status", "vault", "claude_session_id",
		"goals", "defer_date", "flag", "flag_set_by", "role", "mode",
		"running", "running_set", "path", "blocked_by",
	},
	"goal": {
		"title", "status", "vault", "claude_session_id",
		"defer_date", "flag", "flag_set_by", "role", "mode",
		"running", "running_set",
	},
	"topic": {
		"title", "status", "vault", "claude_session_id",
		"goals", "defer_date", "flag", "flag_set_by", "role", "mode",
		"running", "running_set",
	},
}

// VaultIndexFields returns the projection the unfiltered index read asks
// vault-api for one kind.
//
// It is exported so the session census's index read asks for the SAME field list
// as VaultAPIFlaggedRowsSource.allRows: identical requests are one read-cache
// entry (VaultReadCache), so the two consumers share one download per TTL
// instead of paying two. The slice is a copy, so a caller cannot mutate the
// table.
func VaultIndexFields(kind string) []string {
	fields := indexFieldsByKind[kind]
	out := make([]string, len(fields))
	copy(out, fields)
	return out
}

// allRows reads every row of each kind once, projected to the fields the tick's
// consumers read. The subject index, the blocker statuses, the deferred count,
// the task index and the close pass all share it, so reading them per consumer
// would cost five extra list requests per tick.
func (s VaultAPIFlaggedRowsSource) allRows(
	ctx context.Context,
) (map[string][]IndexRow, error) {
	rows, _, err := s.allRowsAt(ctx)
	return rows, err
}

// listFieldsAtReader is the optional half of the vault-api client that reports
// when the served rows were fetched. A client that does not implement it (a
// test fake) leaves the snapshot's read time to the source's own clock.
type listFieldsAtReader interface {
	ListFieldsAt(ctx context.Context, kind string, fields []string) ([]VaultAPIRow, time.Time, error)
}

// indexFieldsAtReader is the compact sibling of listFieldsAtReader: the same
// unfiltered projected read decoded into IndexRow instead of VaultAPIRow, so
// the all-vaults index does not allocate 872 bytes per row.
type indexFieldsAtReader interface {
	ListIndexFieldsAt(ctx context.Context, kind string, fields []string) ([]IndexRow, time.Time, error)
}

// allRowsAt is allRows plus the oldest fetch instant among the kinds read: a
// cached row list can be up to the read cache's TTL old, so the snapshot's
// freshness stamp is the oldest instant a row list was fetched, never the
// instant this call ran.
//
// The production client decodes into the compact IndexRow shape; a client that
// only serves the full-row projection (a test fake, an older client) is
// projected onto IndexRow after the read.
func (s VaultAPIFlaggedRowsSource) allRowsAt(
	ctx context.Context,
) (map[string][]IndexRow, time.Time, error) {
	out := make(map[string][]IndexRow, len(kindDirs))
	indexReader, hasIndex := s.Client.(indexFieldsAtReader)
	fullReader, hasFull := s.Client.(listFieldsAtReader)
	var oldest time.Time
	for _, kind := range kindDirs {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, time.Time{}, ctxErr
		}
		var items []IndexRow
		var err error
		switch {
		case hasIndex:
			var at time.Time
			items, at, err = indexReader.ListIndexFieldsAt(ctx, kind.Kind, indexFieldsByKind[kind.Kind])
			if err == nil && (oldest.IsZero() || at.Before(oldest)) {
				oldest = at
			}
		case hasFull:
			var at time.Time
			var full []VaultAPIRow
			full, at, err = fullReader.ListFieldsAt(ctx, kind.Kind, indexFieldsByKind[kind.Kind])
			if err == nil {
				items = IndexRowsFromVaultRows(full)
				if oldest.IsZero() || at.Before(oldest) {
					oldest = at
				}
			}
		default:
			var full []VaultAPIRow
			full, err = s.Client.ListFields(ctx, kind.Kind, indexFieldsByKind[kind.Kind])
			if err == nil {
				items = IndexRowsFromVaultRows(full)
			}
		}
		if err != nil {
			return nil, time.Time{}, err
		}
		out[kind.Kind] = items
	}
	return out, oldest, nil
}

// subjectIndexFrom builds the index from lists already read, so the tick does not
// list every kind twice.
func subjectIndexFrom(all map[string][]IndexRow) subjectIndex {
	index := subjectIndex{
		TopicOf:     map[string]string{},
		Sessions:    map[string]string{},
		DeferDateOf: map[string]string{},
	}
	for _, kind := range []string{"goal", "topic"} {
		for _, item := range all[kind] {
			// Keyed by vault. The scan this replaced was per-vault, so the same
			// subject name in two vaults never collided; a single global map would
			// let one vault's goal resolve the other's manager session, and the
			// collision is silent.
			if item.SessionID != "" {
				index.Sessions[vaultSubjectKey(item.Vault, kind, item.Title)] = item.SessionID
			}
			// A goal's defer_date is the only place a task's inherited park lives.
			// Recorded before the topic-only branch below, because a goal is never a
			// topic and would otherwise be skipped.
			if kind == "goal" && strings.TrimSpace(item.DeferDate) != "" {
				index.DeferDateOf[vaultSubjectKey(item.Vault, "goal", item.Title)] = item.DeferDate
			}
			if kind != "topic" {
				continue
			}
			for _, goal := range item.Goals {
				// Case-preserving: ResolveOwner looks this up with the page's own
				// title, so a folded key would never match.
				index.TopicOf[vaultSubjectKey(item.Vault, "goal", wikilinkTitle(goal))] = item.Title
			}
		}
	}
	return index
}

// parentGoalDeferDate returns the first non-empty `defer_date` among a task's
// parent goals, or "".
//
// The task endpoint serves only the task's own date, so a task parked by its
// parent goal has no date of its own to read. The goal titles on the task's list
// projection are wikilinks; `wikilinkTitle` normalises them to the same title the
// goal index is keyed by. A task with no goals, or whose goals carry no date,
// answers "" and keeps the task's own (empty) reading.
func (index subjectIndex) parentGoalDeferDate(vault string, goals []string) string {
	for _, goal := range goals {
		title := wikilinkTitle(goal)
		if deferDate := index.DeferDateOf[vaultSubjectKey(vault, "goal", title)]; strings.TrimSpace(deferDate) != "" {
			return deferDate
		}
	}
	return ""
}

// rowDeferred reports whether the row waits on a date that will pass on its own.
//
// The task's own `defer_date` is authoritative when present. Only a task with no
// date of its own inherits its parent goal's, and only the task kind is inherited:
// a goal's own date is already read from its list projection. `rowForItem` calls
// this rather than inlining it because that function is at its funlen budget.
func (s VaultAPIFlaggedRowsSource) rowDeferred(
	kind string, task sweepgate.Task, item VaultAPIRow, index subjectIndex,
) bool {
	if sweepgate.IsDeferred(s.now(), task) {
		return true
	}
	if kind != "task" || strings.TrimSpace(task.DeferDate) != "" {
		return false
	}
	parentDeferDate := index.parentGoalDeferDate(item.Vault, item.Goals)
	if parentDeferDate == "" {
		return false
	}
	return sweepgate.IsDeferred(s.now(), sweepgate.Task{DeferDate: parentDeferDate})
}

// vaultSubjectKey namespaces a subject by its vault, so two vaults that both have
// a goal called `Fleet Health` resolve to their own manager.
func vaultSubjectKey(vault, kind, name string) string {
	return vault + "\x00" + kind + "/" + name
}

// topicOfForVault projects the goal → topic map down to one vault's view, which is
// the shape ResolveOwner reads.
func topicOfForVault(index subjectIndex, vault string) map[string]string {
	prefix := vault + "\x00goal/"
	out := make(map[string]string, len(index.TopicOf))
	for key, topic := range index.TopicOf {
		if strings.HasPrefix(key, prefix) {
			out[strings.TrimPrefix(key, prefix)] = topic
		}
	}
	return out
}

// subjectLivenessInVault answers "is the session this subject's page records
// alive?" within one vault. A subject with no recorded manager is a proven false;
// an unanswerable probe is not.
func subjectLivenessInVault(
	index subjectIndex,
	vault, kind, name string,
	liveByID map[string]LivenessState,
	verdictErr error,
) *bool {
	sid := index.Sessions[vaultSubjectKey(vault, kind, name)]
	if sid == "" {
		live := false
		return &live
	}
	if verdictErr != nil {
		return nil
	}
	live := liveByID[sid] == LivenessLive
	return &live
}

// blockerStatus holds the status indexes a blocker resolves against: task, goal
// and topic titles, each vault-qualified and case-folded. A `blocked_by` may name
// any of the three kinds — a task blocked by an open goal or topic is waiting on
// it, not broken — so all three are read once per tick. Including topics is what
// keeps a valid topic blocker from reading as a page defect.
type blockerStatus struct {
	tasks, goals, topics map[string]string
}

// statusFor resolves a blocker name against tasks, then goals, then topics. ok is
// false only when the name resolves to none of them, which is the one case that
// reads "no such subject".
func (b blockerStatus) statusFor(vault, name string) (status string, ok bool) {
	key := blockerName(name)
	if s, found := b.tasks[vaultSubjectKey(vault, "task", key)]; found {
		return s, true
	}
	if s, found := b.goals[vaultSubjectKey(vault, "goal", key)]; found {
		return s, true
	}
	if s, found := b.topics[vaultSubjectKey(vault, "topic", key)]; found {
		return s, true
	}
	return "", false
}

// statusIndexFrom lists every subject of one kind and maps its vault-qualified,
// case-folded title to its status. Reading from the unfiltered list is exact — a
// slug guess would not be, and a miss there silently keeps a row blocked.
func statusIndexFrom(ctx context.Context, client VaultAPIClient, kind string) (map[string]string, error) {
	items, err := client.ListAll(ctx, kind)
	if err != nil {
		return nil, err
	}
	statuses := make(map[string]string, len(items))
	for _, item := range items {
		statuses[vaultSubjectKey(item.Vault, kind, strings.ToLower(item.Title))] = item.Status
	}
	return statuses, nil
}

// blockerStatuses reads every task, goal and topic status once per tick. The task
// read is what the old scan did by reading each blocker's file; the goal and topic
// reads are new — without them a blocker naming an open goal or topic misses the
// map and reads `blocked-never-clears` instead of waiting on it.
func (s VaultAPIFlaggedRowsSource) blockerStatuses(ctx context.Context) (blockerStatus, error) {
	all, err := s.allRows(ctx)
	if err != nil {
		return blockerStatus{}, err
	}
	return blockerStatusesFrom(all), nil
}

// blockerStatusesFrom builds the three status maps from lists already read.
func blockerStatusesFrom(all map[string][]IndexRow) blockerStatus {
	return blockerStatus{
		tasks:  statusIndexFromRows(all["task"], "task"),
		goals:  statusIndexFromRows(all["goal"], "goal"),
		topics: statusIndexFromRows(all["topic"], "topic"),
	}
}

// statusIndexFromRows maps one kind's rows onto vault+kind+lower(title) → status.
func statusIndexFromRows(items []IndexRow, kind string) map[string]string {
	statuses := make(map[string]string, len(items))
	for _, item := range items {
		statuses[vaultSubjectKey(item.Vault, kind, strings.ToLower(item.Title))] = item.Status
	}
	return statuses
}

// openBlockersOf drops the blockers the index reports as completed. "Cannot verify
// it is done" stays blocked, and only a task's own blockers are resolved — the
// same rule the page-reading version applied. A blocker may name a task or a goal;
// both resolve by status, so an open goal keeps the row blocked and a completed
// goal drops it.
func openBlockersOf(blockers []string, vault, kind string, statuses blockerStatus) []string {
	if len(blockers) == 0 {
		return nil
	}
	if kind != "task" {
		return blockers
	}
	out := make([]string, 0, len(blockers))
	for _, name := range blockers {
		if status, ok := statuses.statusFor(vault, name); ok && status == "completed" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// blockersUnresolvable reports whether any blocker can never complete, naming
// the blocker and why: its status is `aborted`, or its title resolves to neither
// a task nor a goal in the index.
//
// The detail is what the broken-row card prints. A bare class name
// (`blocked-never-clears`) tells the reader the row cannot move but not which
// blocker to fix, and the row's page still shows the blocker looking
// satisfied — so the card is the only place the cause is named.
//
// `pageDefect` separates the two dead ends the reader could not tell apart: an
// ABORTED blocker is a real wait that ended, while a blocker whose title resolves
// to no page at all is a broken reference in the row's own `blocked_by`. The
// classifier names the latter as `page-defect` rather than folding it into
// `blocked-never-clears`, because the fix is to repair the row's page, not to
// chase a blocker that does not exist.
//
// An absent key is read as "no such subject", which is safe only because the
// caller has already failed the whole read when the status indexes could not be
// built — so a missing entry here is absence, not an unreadable store.
func blockersUnresolvable(
	blockers []string, vault, kind string, statuses blockerStatus,
) (string, bool, bool) {
	if len(blockers) == 0 || kind != "task" {
		return "", false, false
	}
	for _, name := range blockers {
		title := wikilinkTitle(name)
		status, ok := statuses.statusFor(vault, name)
		if !ok {
			return fmt.Sprintf("%q resolves to no task or goal", title), true, true
		}
		if status == "aborted" {
			return fmt.Sprintf("%q is aborted", title), true, false
		}
	}
	return "", false, false
}

// taskFields is the enrichment rowForItem applies to a task row.
//
// The frontmatter-derived fields come from the typed list projection
// (`VaultAPIRow`): role, mode, flag_set_by, cwd, defer_date, blocked_by,
// managed_by, goals, phase and running_set. The record endpoint is read for the
// body alone, which supplies the two body-derived fields the list projection
// does not carry (ProgressHash and Met) and the progress tail.
type taskFields struct {
	role, mode, flagSetBy, cwd, deferDate string
	blockedBy                             []string
	progressHash, progressTail            string
	met, phase, block                     string
	runningSet                            bool
}

// taskFields reads a task's enrichment from its list projection and the record
// endpoint's body.
func (s VaultAPIFlaggedRowsSource) taskFields(
	ctx context.Context,
	item VaultAPIRow,
) (taskFields, error) {
	page, err := s.Client.Page(ctx, "task", item.ID, item.Vault)
	if err != nil {
		return taskFields{}, err
	}
	progressHash, progressTail, met := pageStallFields(page)
	// A task's log file, when one exists, is the stall clock's change signal: a
	// worker that logs to its log file no longer writes `# Progress` on the
	// page, so hashing the page would read a working worker as stalled.
	logContent, hasLog, logErr := readTaskLog(ctx, s.Client, item.Vault, taskNameFromRow(item))
	if logErr != nil {
		return taskFields{}, logErr
	}
	if hasLog {
		progressHash = sweepgate.LogProgressHash(logContent)
		progressTail = sweepgate.LogProgressTail(logContent)
	}
	return taskFields{
		role:         item.Role,
		mode:         item.Mode,
		flagSetBy:    item.FlagSetBy,
		cwd:          item.Cwd,
		deferDate:    item.DeferDate,
		blockedBy:    item.BlockedBy,
		progressHash: progressHash,
		progressTail: progressTail,
		met:          met,
		phase:        item.Phase,
		runningSet:   item.RunningSet,
		// The owner ladder's task branch reads managed_by and goals off this block.
		block: ownerBlock(item.ManagedBy, item.Goals),
	}, nil
}

// rowForItem projects one eligible row into the tick's vocabulary.
//
// Every kind's enrichment — role, mode, flag_set_by, cwd, defer_date, blocked_by,
// managed_by, goals, phase, running_set — comes from the typed list projection
// (`VaultAPIRow`). Only a task's body-derived values (ProgressHash, Met and the
// progress tail) need the record endpoint's body.
func (s VaultAPIFlaggedRowsSource) rowForItem(
	ctx context.Context,
	kind string,
	item VaultAPIRow,
	index subjectIndex,
	statuses blockerStatus,
	liveByID map[string]LivenessState,
	liveByName map[string]bool,
	verdictErr error,
) (FlaggedRow, bool, error) {
	// Every kind now carries the same enrichment fields on its typed list
	// projection (`TaskItem`, `GoalItem`, `TopicItem`), so none of them is
	// kind-gated. They were, and that was the defect: a goal deferred to the future
	// opened its manager early, a goal's own role was ignored, and its blockers and
	// provenance were invisible — all because the page-reading source parsed those
	// fields from every page and the index-backed one read them only for tasks.
	role, mode, flagSetBy, deferDate, blockedBy :=
		item.Role, item.Mode, item.FlagSetBy, item.DeferDate, item.BlockedBy
	var cwd, block string
	var progressHash, progressTail, met, phase string
	// Every kind's list projection carries `running_set`: GoalItem/TopicItem since
	// earlier releases, `TaskItem` since vault-api v0.84.0. A vault-api older than
	// v0.84.0 omits the field on task rows, so a task reads RunningSet=false there.
	runningSet := item.RunningSet
	if kind == "task" {
		enriched, err := s.taskFields(ctx, item)
		if err != nil {
			return FlaggedRow{}, false, err
		}
		role, mode, flagSetBy = enriched.role, enriched.mode, enriched.flagSetBy
		cwd, deferDate, blockedBy = enriched.cwd, enriched.deferDate, enriched.blockedBy
		progressHash, progressTail = enriched.progressHash, enriched.progressTail
		met, phase, block = enriched.met, enriched.phase, enriched.block
		runningSet = enriched.runningSet
	} else {
		phase = item.Phase // same projection; heldStateReason reads it (see VaultAPIRow.Phase)
	}
	blockedBy = openBlockersOf(blockedBy, item.Vault, kind, statuses)

	task := sweepgate.Task{
		Name:      item.Title,
		Status:    item.Status,
		Role:      role,
		Mode:      mode,
		Session:   item.SessionID,
		Goals:     item.Goals,
		BlockedBy: blockedBy,
		DeferDate: deferDate,
	}
	// The index already applied this filter. Re-applying it keeps the rule in one
	// place: a predicate that changed on one side and not the other would otherwise
	// admit a row here that the goal's own criterion says is not eligible.
	//
	// `reportable` is `admissible` minus the defer check: a future-`defer_date` row
	// is reported (`reason: deferred`) rather than dropped, and `decision` holds it.
	if !reportable(task) {
		return FlaggedRow{}, false, nil
	}
	// A task's own `defer_date` is the record endpoint's; a parent goal's lives on
	// the goal's list projection. A task with no date of its own that sits under a
	// deferred goal waits on that goal's date exactly as a task with its own does,
	// so the row is held and classified `deferred` rather than reported stalled.
	// The task's own date wins when both exist: it is the more specific park.
	deferred := s.rowDeferred(kind, task, item, index)
	normalisedRole := normaliseRole(task.Role)
	live := promoteLiveNamesake(
		rowLiveness(task.Session, liveByID, verdictErr), item.Title, liveByName, verdictErr,
	)

	branch, branchRefused, ownerKind, ownerName, ownerLive := s.resolveBranch(
		kind, item, task, block, role, normalisedRole, live,
		index, liveByID, liveByName, verdictErr,
	)
	// The provenance rule refuses a row whose FLAG nobody attributed. An unflagged
	// running row carries no flag to attribute, and its eligibility comes from
	// `running` instead — so the provenance refusal is not applied to it. Every
	// flagged row still gets it (an agent-set flag is not approval), and so does
	// every unflagged row that is not running.
	var refused []string
	if item.Flag || !item.Running {
		refused = append(refused, refusalsFor(flagSetBy, item.Title)...)
	}
	refused = append(refused, branchRefused...)

	return FlaggedRow{
		Kind:         kind,
		Vault:        item.Vault,
		Name:         item.Title,
		Role:         normalisedRole,
		Mode:         task.Mode,
		SessionID:    task.Session,
		Liveness:     live,
		FlagSetBy:    flagSetBy,
		Cwd:          cwd,
		Branch:       branch,
		OwnerKind:    ownerKind,
		OwnerName:    ownerName,
		OwnerLive:    ownerLive,
		BlockedBy:    blockedBy,
		Refused:      refused,
		Provenance:   ProvenanceClass(flagSetBy),
		ProgressHash: progressHash,
		ProgressTail: progressTail,
		Met:          met,
		Phase:        phase,
		DeferDate:    deferDate,
		Deferred:     deferred,
		DeadPark:     task.DeferDate != "" && !deferred,
		Flag:         item.Flag,
		Priority:     item.Priority,
		Running:      item.Running,
		RunningSet:   runningSet,
		Stopped:      item.Stopped,
		Status:       item.Status,
		GoalLoop:     item.GoalLoop,
		Shipping:     item.Shipping,
		Target:       item.Target,
		Path:         item.Path,
		RawRole:      task.Role,
		PageCarried:  true,
	}, true, nil
}

// pageStallFields reads the page-body values the stall predicate and its
// escalation need.
//
// They come from the task page's body, which a goal or topic page does not
// serve — and the predicate excludes those kinds anyway, so an empty reading is
// harmless. ProgressTail rides along here rather than at the call site so the
// row builder does not grow a line for it. The page's phase is read off the typed
// row (`item.Phase`) instead, so this reads no frontmatter map.
func pageStallFields(page VaultAPIPage) (progressHash, progressTail, met string) {
	return sweepgate.ProgressHash(page.Body),
		sweepgate.ProgressTail(page.Body),
		sweepgate.CheckboxCount(page.Body, "")
}

// resolveBranch runs the owner ladder and the branch partition for one row.
//
// It is a method rather than inline code so rowForItem stays inside the length
// budget; the two steps are inseparable in meaning — the branch is chosen from the
// owner the ladder selected and that owner's liveness.
func (s VaultAPIFlaggedRowsSource) resolveBranch(
	kind string,
	item VaultAPIRow,
	task sweepgate.Task,
	block, rawRole, role, live string,
	index subjectIndex,
	liveByID map[string]LivenessState,
	liveByName map[string]bool,
	verdictErr error,
) (string, []string, string, string, *bool) {
	ownerCtx := OwnerContext{
		TopicOf: topicOfForVault(index, item.Vault),
		SubjectLive: func(_, name string) *bool {
			return subjectLive(name, liveByName, verdictErr)
		},
		SubjectLiveness: func(kind, name string) *bool {
			return subjectLivenessInVault(index, item.Vault, kind, name, liveByID, verdictErr)
		},
		FleetLive: fleetLive(liveByName, verdictErr),
	}
	owner := ResolveOwner(kind, item.Title, block, ownerCtx)
	ownerLive, chainLive := OwnerLiveness(owner, kind, item.Title, ownerCtx)

	branch, refused := ResolveBranch(BranchInput{
		Kind:       kind,
		Role:       role,
		SessionID:  task.Session,
		Live:       live,
		ChainLive:  chainLive,
		BlockRole:  rawRole,
		Owner:      ownerName(owner),
		OwnerLive:  ownerLive,
		RegistryOK: verdictErr == nil,
		Parked:     s.parked(task.Session),
	})
	return branch, refused, owner.Kind, owner.Name, ownerLive
}

// indexVerdicts splits the verdicts into the two indexes the projection reads:
// by session id, and the set of names a live session registered under.
//
// The name set is built with `LiveSessionNames` — the port of the Python
// classifier's `live_session_names(sessions)`, which is what `ctx["managers"]`
// holds: every live session's name raw, glyph-stripped and in its manager-name
// forms. Indexing the raw registry label alone missed both the `⚙ ` prefix and
// the ` Goal Manager` / ` Topic Manager` suffix, so `subjectLive` answered false
// for every subject whose manager was live and the namesake rule could never
// fire.
func indexVerdicts(verdicts []LivenessVerdict) (map[string]LivenessState, map[string]bool) {
	byID := make(map[string]LivenessState, len(verdicts))
	sessions := make(map[string]string, len(verdicts))
	for _, v := range verdicts {
		byID[v.SessionID] = v.Liveness
		if v.SessionID != "" && v.Liveness == LivenessLive {
			sessions[v.SessionID] = strings.TrimSpace(v.Name)
		}
	}
	return byID, LiveSessionNames(sessions)
}

// reportable reports whether a parsed page is a row the census should NAME.
//
// It is the row FILTER, not the open gate: it admits every `in_progress` page,
// including one whose `defer_date` is in the future, so a deliberately parked row
// is reported (`reason: deferred`) rather than silently dropped. Holding it is
// `decision`'s job, never this predicate's.
//
// Every other status — `completed`, `aborted`, `hold`, `backlog`, `next` — is
// excluded here, before the per-tick row budget is spent. Admitting them is the
// defect measured 2026-11-21, where 50 terminal rows filled the 50-row budget and
// no due row was reached.
func reportable(task sweepgate.Task) bool {
	return task.Status == "in_progress"
}

// unionRunning adds every `running` in-progress row from the unfiltered list that
// the eligibility query did not return.
//
// The flagged set is kept in request order first, so a row the index already
// selected is never duplicated and the union only appends. Dedupe is by `id`
// (served for every kind), falling back to vault+title.
//
// A terminal status is excluded even when `running` is still set: vault-cli
// clears `running` on a terminal status, so a leftover is a stale write, and
// reopening a completed row is the duplicate-session hazard the liveness guards
// exist to prevent.
func unionRunning(eligible, all []VaultAPIRow) []VaultAPIRow {
	out := make([]VaultAPIRow, 0, len(eligible)+8)
	seen := make(map[string]struct{}, len(eligible)+8)
	key := func(item VaultAPIRow) string {
		if item.ID != "" {
			return item.Vault + "\x00" + item.ID
		}
		return item.Vault + "\x00" + item.Title
	}
	for _, item := range eligible {
		seen[key(item)] = struct{}{}
		out = append(out, item)
	}
	for _, item := range all {
		if !item.Running || item.Status != "in_progress" {
			continue
		}
		if _, ok := seen[key(item)]; ok {
			continue
		}
		seen[key(item)] = struct{}{}
		out = append(out, item)
	}
	return out
}

// now returns the injected clock's time, or wall-clock when none is wired.
func (s VaultAPIFlaggedRowsSource) now() time.Time {
	if s.Now != nil {
		return s.Now.Now().Time()
	}
	return time.Now()
}

// rowLiveness maps a row's own session onto the predicate's vocabulary.
func rowLiveness(sessionID string, liveByID map[string]LivenessState, verdictErr error) string {
	if sessionID == "" {
		return "none"
	}
	if verdictErr != nil {
		return "UNKNOWN"
	}
	if liveByID[sessionID] == LivenessLive {
		return "LIVE"
	}
	return "ABSENT"
}

// promoteLiveNamesake applies the Python classifier's stale-id namesake rule:
// a row whose own session reads `ABSENT` or `none` is `LIVE` when a live
// session carries the row's page name (`scripts/flagged-rows.py:1232-1233`:
// `if live in ("ABSENT", "none") and ctx["managers"] is not None and name in
// ctx["managers"]: live = "LIVE"`).
//
// The `ctx["managers"] is not None` arm is `verdictErr == nil` here: a failed
// registry read must not promote a row, because an empty name set is a probe
// that did not run, not the claim "no live session carries this name". `none`
// is the sessionless row — a page with no `claude_session_id` whose name a live
// session carries is live.
func promoteLiveNamesake(live, name string, liveByName map[string]bool, verdictErr error) string {
	if verdictErr != nil {
		return live
	}
	if live != "ABSENT" && live != "none" {
		return live
	}
	if liveByName[name] {
		return "LIVE"
	}
	return live
}

// subjectLive answers "is a manager for this subject live?" by registry NAME —
// the signal that selects an owner, never the recorded session.
func subjectLive(name string, liveByName map[string]bool, verdictErr error) *bool {
	if verdictErr != nil {
		return nil
	}
	live := liveByName[name]
	return &live
}

// fleetLive answers the fleet sentinel's own liveness.
func fleetLive(liveByName map[string]bool, verdictErr error) *bool {
	if verdictErr != nil {
		return nil
	}
	live := liveByName[FleetOwner]
	return &live
}

// normaliseRole maps an unrecognised `role:` onto the fleet default, which is what
// `commands/open.md`'s window table can act on.
func normaliseRole(raw string) string {
	switch trimmed := strings.TrimSpace(raw); trimmed {
	case RoleManager, RoleHuman:
		return trimmed
	}
	return RoleAgent
}

// ownerName is the BranchInput's owner string: the subject's name, or the fleet
// sentinel.
func ownerName(owner Owner) string {
	if owner.IsFleet() {
		return FleetOwner
	}
	return owner.Name
}

// refusalsFor is the provenance refusal for a row whose flag_set_by the record
// endpoint reported.
//
// It mirrors Refusals' rule without a frontmatter block to parse, so only the
// provenance half remains. The eligibility query no longer implies the flag for
// goals: it selects `status=in_progress`, so an unflagged goal arrives here too
// and an absent `flag_set_by` refuses it — which is why the crash-restart case
// needs the separate admission pass below rather than a change to this rule. An
// absent value admits nothing, exactly as flagSetByOf's empty string does — and,
// like `unknown` and `none`, it is classed UNRECORDED rather than agent-set, so
// the tick line names the missing actor and the one command that records it.
func refusalsFor(flagSetBy, name string) []string {
	if reason := ProvenanceRefusal(flagSetBy, name); reason != "" {
		return []string{reason}
	}
	return []string{}
}

// admissionCap bounds how many absent goal managers one tick may resume.
//
// It is the ruling's written rule: the crash-restart path is separate from the
// flagged path, and it is bounded so a vault full of dead goal managers cannot
// turn one tick into a fleet-wide respawn storm. Two is deliberately small — the
// next tick admits the next two, so recovery is paced, never refused.
const admissionCap = 2

// RefusalAdmissionCapped marks an absent goal manager the admission path found
// but did not resume because the per-tick cap was already spent. The tick prints
// the reason and holds the row; the next tick re-evaluates it, so nothing is
// dropped — only paced.
const RefusalAdmissionCapped = "admission-capped"

// admitAbsentGoalManagers is the bounded crash-restart path.
//
// The provenance rule refuses every unflagged row, and that refusal is also the
// volume guard: an unflagged goal is not operator-approved work. Loosening
// `refusalsFor` to admit one would admit all of them (measured 2026-11-30: 17 of
// 53 in_progress goals carry a recorded session and read ABSENT). So the
// admission is a SEPARATE pass with its own preconditions and its own cap, and
// `refusalsFor` is untouched.
//
// A row qualifies only when every one of these holds:
//
//   - kind goal — a task is never admitted here; the flagged path owns tasks.
//   - `Flag == false` — the operator did not flag it. That is the gap: nothing
//     restarts a crashed goal manager the operator never flagged.
//   - a recorded `claude_session_id` — there is a session to resume. A goal with
//     no session is a fresh open, which the create path already owns.
//   - `ABSENT` — the tick's own per-tick liveness probe says the session is not
//     live. This IS the still-absent re-check: the verdict was read this tick, so
//     a session that came back between ticks reads LIVE and is left alone.
//   - topic-declared — a topicless goal belongs to `topicless-goal-keepalive.py`;
//     admitting it here would double-spawn it.
//   - not deferred — a future-dated goal is a close, not a crash. This is the
//     crash-vs-close distinction.
//
// Qualifying rows are ordered by priority (highest first), then by name for a
// stable, deterministic tiebreak — no ended-at is available at this layer, so
// "longest absent" degrades to a stable order rather than an invented timestamp.
// The first `admissionCap` are admitted (their provenance refusal cleared); the
// rest are marked `admission-capped` and held for the next tick. Fail closed: the
// cap is never exceeded, and the manager hard cap downstream still applies.
func (s VaultAPIFlaggedRowsSource) admitAbsentGoalManagers(
	rows []FlaggedRow, index subjectIndex,
) []FlaggedRow {
	candidates := make([]int, 0, len(rows))
	for i, row := range rows {
		if !isUnflaggedAbsentGoal(row, index) {
			continue
		}
		// Only the provenance refusal may be cleared. A row refused for another
		// reason (a branch-derived refusal) is not this pass's subject.
		if len(row.Refused) > 0 && !isProvenanceRefusal(row) {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) == 0 {
		return rows
	}
	sort.SliceStable(candidates, func(a, b int) bool {
		ra, rb := rows[candidates[a]], rows[candidates[b]]
		if ra.Priority != rb.Priority {
			return ra.Priority > rb.Priority
		}
		return ra.Name < rb.Name
	})
	for rank, i := range candidates {
		if rank < admissionCap {
			// Clearing the provenance refusal is what admits the row. It was the
			// only refusal it carried, so nothing else is being overridden.
			rows[i].Refused = []string{}
			continue
		}
		rows[i].Refused = []string{RefusalAdmissionCapped}
	}
	return rows
}

// isUnflaggedAbsentGoal reports whether a row is a crashed, unflagged goal
// manager this path may consider — the preconditions that do not depend on which
// refusal the row carries. See admitAbsentGoalManagers for why each is there.
func isUnflaggedAbsentGoal(row FlaggedRow, index subjectIndex) bool {
	if row.Kind != "goal" || row.Flag {
		return false
	}
	if row.SessionID == "" || row.Liveness != "ABSENT" {
		return false
	}
	if row.Stopped || row.Deferred {
		return false
	}
	return index.TopicOf[vaultSubjectKey(row.Vault, "goal", row.Name)] != ""
}

// isProvenanceRefusal reports whether the row's sole refusal is the provenance
// refusal — the one the admission path is allowed to clear.
func isProvenanceRefusal(row FlaggedRow) bool {
	return len(row.Refused) == 1 && row.Provenance == ProvenanceUnrecorded
}

// ownerBlock renders the two frontmatter fields ResolveOwner's task branch reads,
// in the YAML shape its line regexes expect.
//
// Passing an empty block dropped both rungs, so a task whose goal manager was live
// resolved to the fleet instead and could be opened a second time.
func ownerBlock(managedBy string, goals []string) string {
	var builder strings.Builder
	if strings.TrimSpace(managedBy) != "" {
		builder.WriteString("managed_by: ")
		builder.WriteString(managedBy)
		builder.WriteString("\n")
	}
	if len(goals) > 0 {
		builder.WriteString("goals:\n")
		for _, goal := range goals {
			builder.WriteString("  - ")
			builder.WriteString(goal)
			builder.WriteString("\n")
		}
	}
	return builder.String()
}

// parked reports the declared wait on the row's own last closer.
func (s VaultAPIFlaggedRowsSource) parked(sessionID string) bool {
	if s.Parked == nil || sessionID == "" {
		return false
	}
	return s.Parked(sessionID)
}

// blockerName reduces a blocker entry to the task name it refers to: wikilink
// brackets, an alias or an anchor dropped, and case folded.
func blockerName(raw string) string {
	return strings.ToLower(wikilinkTitle(raw))
}

// wikilinkTitle reduces a wikilink entry to the page title it names, PRESERVING
// case.
//
// It is the shape a map keyed by subject name must use: `blockerName` folds case
// because a blocker lookup is a case-insensitive file match, but a goal→topic key
// is read back with the page's own Title-Case title. Lowercasing the key while the
// reader looks up the raw title made the declaring-topic rung unreachable for every
// Title-Case page, so the owner silently fell through to the fleet.
func wikilinkTitle(raw string) string {
	name := strings.TrimSpace(raw)
	if links := wikilinkNameRe.FindStringSubmatch(name); links != nil {
		name = links[1]
	}
	return strings.Trim(name, `'"`)
}
