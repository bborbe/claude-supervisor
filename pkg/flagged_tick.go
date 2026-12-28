// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
)

// capsCheckFunc answers CheckWorker for one row. A tick or one openable pass
// builds one capsCheckMemo so the census is read once per (mode, operatorNamed)
// instead of once per row.
type capsCheckFunc func(ctx context.Context, mode string, operatorNamed bool) error

// capsCheckMemo memoizes CheckWorker per (mode, operatorNamed) for one tick or
// one openable pass: gateRow asked once per eligible row and every call ran the
// full census (registry, ledger, heartbeats, children) — measured 2026-12-21:
// 0.25 s of a 0.43 s FlaggedTick.Run over 240 s.
type capsCheckMemo struct {
	caps SpawnCaps
	errs map[string]error
	// snap is the pass's shared census, built on the first key when the caps
	// value supports it (the real spawnCaps does; test fakes need not).
	snap *workerCapsSnapshot
}

// workerCapsSnapshotter is the optional half of SpawnCaps that builds a shared
// worker-axes snapshot for a pass: the census does not depend on mode or
// operatorNamed, so two keys of one tick pay for it once.
type workerCapsSnapshotter interface {
	workerCapsSnapshotFor(ctx context.Context, excludeSessionID string) *workerCapsSnapshot
}

func newCapsCheckMemo(caps SpawnCaps) *capsCheckMemo {
	return &capsCheckMemo{caps: caps, errs: map[string]error{}}
}

// check answers CheckWorker for one row, reusing the answer for the same
// (mode, operatorNamed) inside this memo's pass. When the caps value exposes a
// snapshot, every key of the pass shares one census instead of one per key.
func (m *capsCheckMemo) check(ctx context.Context, mode string, operatorNamed bool) error {
	if m == nil || m.caps == nil {
		return nil
	}
	key := mode + "\x00" + strconv.FormatBool(operatorNamed)
	if err, seen := m.errs[key]; seen {
		return err
	}
	var err error
	if snapshotter, ok := m.caps.(workerCapsSnapshotter); ok {
		if m.snap == nil {
			m.snap = snapshotter.workerCapsSnapshotFor(ctx, "")
		}
		err = m.snap.check(ctx, mode, operatorNamed)
	} else {
		err = m.caps.CheckWorker(ctx, mode, operatorNamed)
	}
	m.errs[key] = err
	return err
}

const (
	// DefaultFlaggedTickInterval is how often the reopen tick runs.
	//
	// 15 minutes is the bound the fleet's liveness expectation is written in: a
	// flagged row that goes dark must be back inside one tick, not inside one
	// model round. The fleet round's model leg was measured at 54 of 100 rounds
	// never running (2026-11-11), so the interval has to hold without a model.
	DefaultFlaggedTickInterval = 15 * time.Minute

	// maxRowsPerTick is the operator's 2026-11-07 ruling (open item e6576cc2):
	// flagged rows open to a hard cap of 50, Direct (`role: human`) rows first.
	//
	// ⚠️ This is NOT `spawn.maxHeadless: 50`. On a tab spawn the resolved mode is
	// `interactive`, so the mode axis that binds through SpawnCaps is
	// `spawn.maxInteractive` — a tick relying on maxHeadless to enforce the
	// ruling would never reach 50. It is a per-tick ROW budget, a different axis
	// from SpawnCaps, which bounds what is live and how fast sessions may start.
	maxRowsPerTick = 50

	// recentlySpawnedWindow is how long a row is left alone after its session
	// was spawned.
	//
	// Without it a row whose session has not yet registered reads ABSENT and is
	// opened a second time. The window is far longer than registration takes,
	// which is the point: it is a safety margin, not a measurement.
	//
	// ⚠️ AC2's mutation check edits THIS value to `0` and expects the
	// `recently-spawned` case to flip to opened, failing the run. It must stay a
	// package-level constant for that mutation to be a code change rather than
	// test input.
	//
	// The window governs ONE class of row only, and since a terminal ledger
	// status became an exemption in `recentlySpawned` the two classes have
	// different worst-case decision ages:
	//
	//   - STARTING row (ledger status non-terminal, or no ledger entry at all):
	//     90 minutes, not 60, because the row cache a tick decides on can be up
	//     to 2 × predicateTimeout + one interval old (a read that started just
	//     before a spawn, then a full read and an interval after it) —
	//     2 × 25 + 15 = 65 minutes today. A window shorter than that lets a
	//     stale `none` row be opened a second time. The cost of the extra 30
	//     minutes over the old 60: such a row is resumed that much later.
	//   - FINISHED row (ledger status `done` or `error`): no window at all. Its
	//     worst-case decision age is the next tick — at most one interval
	//     (15 minutes) after the ledger records the end, plus that tick's own
	//     read. Nothing is gained by holding it longer: the duplicate-open
	//     hazard this constant covers exists only while a session may still be
	//     registering.
	recentlySpawnedWindow = 90 * time.Minute

	// spawnNotLandedWindow is how long after a spawn the tick waits before
	// declaring that the spawn never landed. A child that exits without writing
	// the row's `claude_session_id` inside this window is `spawn-not-landed` and
	// is retried once, rather than held for the full 90-min recently-spawned
	// window. Measured 2026-11-17: a spawn that never landed was held silently
	// for 2 h 20 min because nothing reported the failed first spawn.
	spawnNotLandedWindow = 10 * time.Minute

	// idleNudgeWindow is how long a nudged session is left alone before it may be
	// nudged again. A worker that closes its turn at once — nothing left it can do
	// — would otherwise be prodded on every tick, spending a turn each time.
	idleNudgeWindow = 30 * time.Minute

	// predicateTimeout bounds one predicate read.
	//
	// ⚠️ Twice raised from measurement, not estimate. At 2 minutes the first live
	// tick was killed (`run python3 failed: signal: killed`); at 10 minutes a tick
	// was killed again on 2026-11-12 10:15. The predicate walks every configured
	// vault's task pages, so its cost tracks fleet size and keeps growing.
	//
	// 25 minutes is deliberately larger than the tick interval: the loop is
	// sequential, so an overrun delays the NEXT tick rather than overlapping it,
	// and a slow read is a liveness delay while a killed read is a tick that did
	// nothing at all. The bound exists to abandon a hung read, never a slow one.
	predicateTimeout = 25 * time.Minute

	// serveGrace is how long before a tick the refresh read is started, so the
	// set a tick serves was read shortly before it rather than at the previous
	// tick. Without it the read and the tick share one period: a row flagged just
	// after a read waits for the next read AND the tick after it — up to two
	// intervals. Measured 2026-11-24: a row flagged at 13:19:41 was absent from
	// the 13:30:46 tick because the read behind it started at ~13:15:48, and the
	// next tick that saw it was 13:46:12.
	//
	// It is a margin, not the read's budget. A read slower than the grace lands
	// after the tick, which then serves the previous set and reports its age
	// (`rows_age=`) instead of refusing to tick.
	serveGrace = 30 * time.Second
)

// servedSetMaxAge is the oldest row set a tick may serve before it says so: one
// interval plus the grace the read is started inside.
func servedSetMaxAge(interval time.Duration) time.Duration {
	return interval + serveGrace
}

// firstReadRetry is how soon a failed read is retried while this process has no
// live read yet. A full interval is the wrong wait there: the tick serves a set
// a previous process read and publishes no count until a read lands, and the
// common failure — vault-api restarting alongside this daemon — clears within a
// minute or two. Measured 2026-12-10: the seibert-brogrammers family (5 m
// interval) published nothing for 21 min across one wrapper start because every
// read fell in a vault-api restart and the next was a full interval away.
const firstReadRetry = 30 * time.Second

// nextReadStart is when the read after one that began at `started` starts.
//
// Before the first live read (`live` false) it is started + retry.
// After it, it is the first point of the tick grid — anchor + k·interval −
// serveGrace — after `started`. A read that started on the grid therefore runs
// again exactly one interval later.
//
// The read's own cost is deliberately NOT an input. A schedule derived from the
// cost drifts: subtracting the duration from the wait makes start-to-start
// `interval - lead`, so the read fires more often than the tick and slides out
// of phase. A read slower than `serveGrace` lands after its tick, which then
// serves the previous set and reports its age via `rows_age=` rather than
// being hidden.
func nextReadStart(
	anchor, started time.Time, interval, retry time.Duration, live bool,
) time.Time {
	if !live {
		return started.Add(retry)
	}
	first := anchor.Add(interval - serveGrace)
	if started.Before(first) {
		return first
	}
	// Constant time: the number of whole grid steps already at or before started,
	// plus one, lands on the first grid point strictly after it.
	k := started.Sub(first)/interval + 1
	return first.Add(k * interval)
}

// The refusal and skip reasons, named so the log line is greppable and so a
// test asserts on the same string the operator reads.
const (
	reasonBlocked   = "blocked"
	reasonNotAbsent = "not-absent"
	// reasonChainUnreadable marks a never-opened goal or topic whose manager-chain
	// probe could not read the registry. A failed read is not evidence of absence,
	// so the row is skipped rather than opened — the same rule the predicate
	// follows when it refuses to prove a chain dead.
	reasonChainUnreadable = "chain-unreadable"
	// reasonNotAbsentDead is `not-absent` for a row whose session the LEDGER
	// reports as ended. It exists because `not-absent` is a claim about the
	// session ("the predicate could not prove it absent"), and when the ledger
	// says the session already ended that claim is false. Measured 2026-11-18:
	// 19 of 39 rows skipped as `not-absent` had no entry in the wrapper's own
	// roster, so the reason was misreporting the fleet's state.
	//
	// ⚠️ It changes the LABEL only, never the decision. Treating these rows as
	// eligible was the other candidate and was declined (operator, 2026-11-18):
	// `decision`'s conservatism is deliberate — the permissive form reopens the
	// entire fleet — so a terminal ledger status alone must not make a row
	// eligible. What it must do is stop the line asserting the session is alive.
	reasonNotAbsentDead = "not-absent-dead"
	// reasonIndeterminate marks a row whose liveness source could not be read. It
	// is never auto-opened: an unreadable store is not evidence of absence.
	reasonIndeterminate   = "indeterminate"
	reasonAlreadyLive     = "already-live"
	reasonRecentlySpawned = "recently-spawned"
	// reasonModeSwitch marks a live row whose page wants a different mode than
	// the one its session runs in. The tick performs the switch through the same
	// restart primitive the reconcile nudge uses, so a switch whose nudge was
	// dropped — or refused busy-target mid-turn — lands on a later tick.
	reasonModeSwitch = "mode-switch"
	// reasonModeSwitchRefused marks a mode switch the restart primitive refused
	// (for example `busy-target` while the session is mid-turn). The next tick
	// runs the same decision and retries; nothing is retried inside one tick.
	reasonModeSwitchRefused = "mode-switch-refused"
	// reasonSpawnNotLanded marks a spawn whose child exited inside the 10-min
	// window without writing the row's claude_session_id. It is retried once.
	reasonSpawnNotLanded = "spawn-not-landed"
	// reasonTransientRetry marks an open that failed for a reason that clears on
	// its own — a terminal not up yet, the attention store unreachable. The row
	// is retried on the next tick, up to transientOpenRetryLimit attempts, and
	// only then named in the broken count.
	reasonTransientRetry = "transient-retry"
	// reasonBodyBudgetExpired marks a row the tick's own budget cut short. The
	// body runs under `BodyBudget`; a row it did not reach before the deadline is
	// named for the expiry rather than reported as a caps or daemon refusal —
	// those reasons would blame a store that was never asked.
	reasonBodyBudgetExpired = "body budget expired"
	reasonRowBudget         = "row budget"
	reasonCapsRefused       = "caps refused"
	reasonRateRefused       = "rate refused"
	// reasonUnconsidered marks a row the tick never evaluated because an earlier
	// row's caps or rate refusal ended the opening pass. It exists so such a row
	// is still accounted for: the alternative is dropping it, which makes the
	// counts under-report the fleet and leaves a row with no trace at all.
	reasonUnconsidered = "unconsidered"
	// reasonPageChanged marks a row the list admitted but whose fresh page no
	// longer asks for a session.
	reasonPageChanged = "page-changed"
	// reasonForeignVault marks a row from a vault family this daemon does not
	// serve. It is a SELECTION-level skip, not the open endpoint's
	// `vault-mismatch` refusal: the row is never admitted to the open batch, so
	// it costs no open attempt and leaves no trace in the shared ledger.
	//
	// ⚠️ The distinction is load-bearing, not cosmetic. Measured 2026-11-24: the
	// private-family daemon (2-min cadence) re-attempted a `seibert-brogrammers`
	// row six times while the owning daemon (15-min cadence) ticked, and each
	// attempt was refused `vault-mismatch` at open time — the foreign daemon won
	// the race to every tick and the row was never opened by the daemon that
	// could serve it.
	reasonForeignVault = ReasonForeignVault
	// reasonStopped names a deliberate stand-down. `decision` no longer produces it:
	// a stopped row is either refused (its flag is not the operator's) or reopened
	// (the tick re-marks it running), and the holds are `status: hold` and a future
	// `defer_date`. The token stays because `flagged_row_state.go` maps it for a
	// reason that arrives from a source other than this tick.
	reasonStopped = "stopped"
	// reasonSleeping marks a row whose sweep-gate `<branch>--<slug>.sleeping`
	// marker names a FUTURE instant. The by-name open has always honoured that
	// marker (`OpenParkSleeping`); the tick did not, so a slept goal read `open`
	// from `/openable` while every open refused it `parked` — the same
	// tick-versus-open disagreement the `.stopped` marker once had.
	reasonSleeping = "sleeping"
	// reasonSleepingUnreadable marks a row whose `.sleeping` marker could not be
	// read. The row is HELD (the open path fails closed on the same read) but it is
	// not waiting: nothing clears an unreadable marker, so it classifies broken.
	reasonSleepingUnreadable = "sleeping-unreadable"
	// reasonProgressStalled marks a row whose `# Progress` section has not moved
	// for progressStallThreshold while it still has open boxes and its session is
	// not live. It is the class the frontmatter and closer guards cannot see: the
	// boxes wait on something no field declares, so the row would otherwise be
	// revived every interval and produce nothing.
	//
	// It is a SKIP, not a refusal: the row is not defective, it is waiting, and a
	// `# Progress` write clears it on the next tick.
	reasonProgressStalled = "progress-stalled"
	// reasonStallResume names the one stall-free resume a row gets when its
	// session ended without an exit record. It is a log token, never a hold: the
	// row is opened, not skipped, so the clock it inherited across a restart
	// cannot suppress the resume the restart made necessary.
	reasonStallResume = "stall-resume"
	// reasonResumeChurn marks a row the tick has resumed resumeChurnLimit times in
	// a row with no change to its progress fingerprint. The resumes themselves
	// produced nothing: the worker ended its turn within minutes each time and the
	// next tick resumed it again, so the row spent tokens and never moved.
	//
	// It is a SKIP, not a refusal: the row is not defective, it is churning, and a
	// `# Progress` write clears it on the next tick.
	reasonResumeChurn = "resume-churn"
)

// FlaggedTickResult is one tick's outcome, and the whole of what it logs.
type FlaggedTickResult struct {
	// Opened holds the key of every row this tick opened.
	Opened []string
	// Binds holds `key=<action>:<sid>` for every row this tick opened whose
	// endpoint bind wrote a page. It is the tick-path artifact for the endpoint's
	// own write, and the only one that NAMES the session: without it a
	// tick-driven open leaves nothing a reader can check, so a bind criterion
	// could only be satisfied by a hand-run POST /api/1.0/open.
	Binds []string
	// Nudged holds the key of every row whose idle, already-held child this tick
	// sent a new turn to. It is not Opened: no process was spawned.
	Nudged []string
	// Refused holds `key: reason` for every row the tick would not open.
	Refused []string
	// Skipped holds `key: reason` for every row that was eligible but not due.
	Skipped []string
	// Considered is how many rows the tick was handed. It is the number the
	// three buckets must add up to; without it a dropped row is invisible.
	Considered int
	// ResumeDelays holds `key=<delay>` for every row this tick opened, where the
	// delay is measured from the ledger's own `ended_at` — the instant the turn
	// that produced the stop closed. It is the per-resume measurement: the row's
	// dead time between becoming able to continue and being resumed.
	//
	// A row with no `ended_at` is ABSENT rather than zero. An absent entry means
	// the delay was not measurable; a zero would read as an instant resume, which
	// is the one reading this measurement exists to distinguish.
	ResumeDelays []string
	// ResumeDelaysWaited holds `key=<delay>` for rows this tick opened that it
	// had held back at least once after their stop — the "nothing to do" class.
	// Their delay is measured from the last skip, not from `ended_at`, so it
	// bounds the real wait to one tick instead of counting idle time.
	//
	// It is a SEPARATE field, never folded into ResumeDelays: the population the bar applies to is
	// the could-continue rows, and a p90 over a population that mixes the two
	// cannot be compared to the two-minute bar the criterion names.
	ResumeDelaysWaited []string
	// ResumeDelaysRestart holds `key=<delay>` for rows this tick opened whose
	// stop predates this process's start. Their delay is measured from
	// `ended_at` like ResumeDelays, but the wait includes the restart itself:
	// a restart empties the in-process skip map, so without this field such a
	// row lands in the could-continue population with its whole idle time
	// attached.
	//
	// It is a SEPARATE field for the same reason ResumeDelaysWaited is: a p90
	// over a population that mixes the two cannot be compared to the two-minute
	// bar, and a reader must be able to compute the graded p90 without these
	// rows while still seeing them.
	ResumeDelaysRestart []string
	// LiveCountSource names the channel the spawn caps counted from this tick
	// (`ledger`, `registry`, `heartbeat` or `none`). Empty when the caps cannot
	// report one.
	//
	// It exists because a `caps refused` row is only diagnosable if the line says
	// WHICH channel was asked: measured 2026-11-17, 46 rows refused across 12
	// controller outages, every one reading "the live-worker count could not be
	// taken" with no way to tell whether a fallback was even attempted.
	LiveCountSource string
	// RowsSource names where this tick's eligible rows came from — `vault-api`
	// since the source swap. A tick that scans pages cannot emit it.
	RowsSource string
	// Family names the vault family this tick serves — `private`, `seibert`.
	//
	// A consolidated daemon runs one tick per family, and every tick writes into
	// ONE log with the same line shape, so without this field two ticks are
	// indistinguishable: measured 2026-12-13, a `foreign-vault:174` line was read
	// as the private tick's own count when it belonged to the seibert tick, whose
	// 174 foreign rows are the private vault's — and the private tick's correct
	// 15 sat in a line that looked identical. It is empty on a single-family
	// daemon (no vault named), which keeps the pre-family line unchanged.
	Family string
	// ProvenanceCounts counts this tick's considered rows by provenance class —
	// `operator`, `agent`, `unrecorded`. It is what makes the three states
	// distinguishable in ONE line: a refusal token marks only the refused rows, and
	// an operator-set row is opened with no provenance marker of its own. Rows whose
	// source computed no class (the exec source, a fixture) are not counted.
	ProvenanceCounts map[Provenance]int
	// RowsStale names why this tick's row set is a cached one —
	// `vault-api-unavailable` or `read-error`; empty means the read succeeded.
	RowsStale string
	// RowStates is one entry per counted row: the answer to "is this row running",
	// which the three action buckets above cannot give. It is what the card names
	// and what the read endpoint serves.
	RowStates []RowStateEntry
	// RowStateCounts is the per-state tally over RowStates, published on the tick
	// line so the broken count needs no detail-line parsing.
	RowStateCounts RowStateCounts
}

// liveCountSourceReporter is the narrow half of SpawnCaps the tick logs.
//
// Optional on purpose: a test fake that only enforces caps must not have to
// implement a reporting method it does not care about, and a caps value that does
// not report one simply leaves the field off the line.
type liveCountSourceReporter interface {
	LiveCountSource(ctx context.Context) string
}

// liveCountSourceWithLedgerReporter is the reporter that reuses the tick's own
// ledger read instead of paying a second one inside the census.
type liveCountSourceWithLedgerReporter interface {
	LiveCountSourceWithLedger(ctx context.Context, ledgerOK bool) string
}

// Line renders the summary line a tick writes.
//
// `rows=` is the field the liveness measurement pairs against a reaper close: a
// count alone cannot be matched to a session, so the keys are part of the line.
//
// `refused_by_reason=` / `skipped_by_reason=` exist because counts alone are
// undiagnosable, and because a single truncated list is worse than a count: the
// five-entry `reasons=` field this replaces measured 2026-11-16 on a tick with
// `refused=9 skipped=31` printed five `agent-set-flag` entries, so the skip
// reasons — and four refusals — were truncated out of existence. A per-class
// count cannot be truncated: every class that has a member is printed.
//
// `considered=` is the number of rows the tick was handed, so
// `opened + refused + skipped == considered` is checkable. Without it a row the
// loop dropped reads exactly like a row that was never in the set.
//
// Detail() carries the per-row names. The two lines together are the whole of
// what a tick logs.
func (r FlaggedTickResult) Line() string {
	line := fmt.Sprintf(
		"flagged-tick opened=%d refused=%d skipped=%d considered=%d",
		len(r.Opened), len(r.Refused), len(r.Skipped), r.Considered,
	)
	// `family=` sits between the counts and `rows=` rather than at the head: the
	// `flagged-tick opened=` prefix is the documented evidence shape other tools
	// and task criteria grep for, so the label must not displace it — and a
	// reader scanning the first few fields must still see which tick this is.
	if r.Family != "" {
		line += " family=" + r.Family
	}
	line += " rows=" + strings.Join(r.Opened, ",")
	if len(r.Nudged) > 0 {
		line += fmt.Sprintf(" nudged=%d nudged_rows=%s", len(r.Nudged), strings.Join(r.Nudged, ","))
	}
	// `binds_rows=` carries the endpoint's own page write, per opened row, and
	// names the session it bound. A tick that opened a manager but wrote no page
	// has no entry here, so a missing bind is visible rather than inferred from
	// the absence of a line.
	if len(r.Binds) > 0 {
		line += fmt.Sprintf(" binds=%d binds_rows=%s", len(r.Binds), strings.Join(r.Binds, ","))
	}
	if counts := formatCounts(r.Refused); counts != "" {
		line += " refused_by_reason=" + counts
	}
	if counts := formatCounts(r.Skipped); counts != "" {
		line += " skipped_by_reason=" + counts
	}
	if r.LiveCountSource != "" {
		line += " live_count_source=" + r.LiveCountSource
	}
	// `rows_source=` names where this tick's eligible rows came from. It is the
	// provenance marker for the source swap: a tick that still scans pages cannot
	// emit it, so a no-op build is distinguishable from a real one in the log.
	if r.RowsSource != "" {
		line += " rows_source=" + r.RowsSource
	}
	// `rows_stale=` names a cached run on the line the tick is known by.
	line += r.rowsStaleField()
	// `provenance=` names all three states in one line. The refusal tokens below it
	// mark only the refused rows; without this field an operator-set row is visible
	// only as an `opened=` entry with no provenance of its own, so a reader cannot
	// tell "the operator set this" from "nothing checked".
	if counts := formatProvenance(r.ProvenanceCounts); counts != "" {
		line += " provenance=" + counts
	}
	// `resume_delay=` is the per-resume measurement, and it sits on the summary
	// line for the same reason `rows=` does: a row's dead time has to be readable
	// next to the tick that ended it, or the delay cannot be attributed to a tick.
	if len(r.ResumeDelays) > 0 {
		line += " resume_delay=" + strings.Join(r.ResumeDelays, ",")
	}
	// Emitted separately so a reader can compute the could-continue p90 without
	// the idle rows: the two-minute bar applies to `resume_delay=` alone.
	if len(r.ResumeDelaysWaited) > 0 {
		line += " resume_delay_waited=" + strings.Join(r.ResumeDelaysWaited, ",")
	}
	// Emitted separately so a reader can compute the graded p90 without the
	// restart-spanning rows: a restart empties the skip map, so those rows would
	// otherwise be counted as could-continue with the whole idle time attached.
	if len(r.ResumeDelaysRestart) > 0 {
		line += " resume_delay_restart=" + strings.Join(r.ResumeDelaysRestart, ",")
	}
	line += r.rowStatesField()
	return line
}

// Detail renders the untruncated per-row reasons, or "" when there are none.
//
// It is a second line rather than another field on Line() because it is bounded
// by the row count, not by a constant: a 50-row fleet names 50 rows. Splitting
// the two keeps the summary greppable and short while every row stays
// recoverable — the property the capped `reasons=` field could not provide.
func (r FlaggedTickResult) Detail() string {
	if len(r.Refused) == 0 && len(r.Skipped) == 0 {
		return ""
	}
	head := "flagged-tick detail"
	// `family=` goes on the detail line too, because this is the line that names
	// rows: a row reading `foreign-vault` here means "not this family's" only if
	// the family is on the same line. Measured 2026-12-13 — a private-personal
	// fixture's `foreign-vault` entry was read as the private tick's own verdict
	// when the line was the seibert tick's, and nothing on it said so.
	if r.Family != "" {
		head += " family=" + r.Family
	}
	return fmt.Sprintf(
		"%s refused=%s skipped=%s",
		head, strings.Join(r.Refused, "; "), strings.Join(r.Skipped, "; "),
	)
}

// formatCounts renders `reason:count` pairs, sorted so the line is stable across
// runs of the same tick.
func formatCounts(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	counts := make(map[string]int, len(entries))
	for _, entry := range entries {
		counts[reasonClass(entry)]++
	}
	classes := make([]string, 0, len(counts))
	for class := range counts {
		classes = append(classes, class)
	}
	sort.Strings(classes)
	parts := make([]string, 0, len(classes))
	for _, class := range classes {
		parts = append(parts, fmt.Sprintf("%s:%d", class, counts[class]))
	}
	return strings.Join(parts, "; ")
}

// formatProvenance renders the three provenance classes in a fixed order so the
// line is stable across runs of the same tick. A class with no rows is omitted.
func formatProvenance(counts map[Provenance]int) string {
	if len(counts) == 0 {
		return ""
	}
	parts := make([]string, 0, 3)
	for _, class := range AvailableProvenances {
		if count := counts[class]; count > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", class, count))
		}
	}
	return strings.Join(parts, "; ")
}

// reasonClass is the guard name an entry belongs to.
//
// An entry is `key: reason`, and a caps/rate refusal carries the cap's own error
// after its guard name (`key: caps refused: maxConcurrent reached`), so the class
// is the second field cut at the next `: `. Row keys are vault/kind/name or a
// session id and never contain `: `, which is what makes the first cut safe.
func reasonClass(entry string) string {
	_, rest, ok := strings.Cut(entry, ": ")
	if !ok {
		return entry
	}
	class, _, _ := strings.Cut(rest, ": ")
	return class
}

// FlaggedTick reopens flagged rows that have gone dark.
//
// It is model-free by construction: the eligibility predicate is a script, the
// reopen is the wrapper's own spawn paths, and nothing in the path asks a model
// to decide anything. That is the whole point — the close side (launchd
// `idle-reaper`) is deterministic, so the reopen side has to be too, or a flagged
// row stays dark whenever the model leg does not run.
type FlaggedTick struct {
	Source FlaggedRowSource
	// RowsSource names the source in the tick line (`vault-api`), so a reader can
	// tell a tick that asked the index from one that scanned pages.
	RowsSource string
	// Open is the open decision and executor. When set, every row that passes the
	// tick's gates is handed to OpenTick as one batch, so the tick and
	// POST /api/1.0/open cannot route the same row two ways. The daemon always
	// sets it.
	Open OpenExecutor
	// Reopener is the per-row fallback for callers that wire no Open executor
	// (the pre-006 unit fixtures). It never runs in the daemon, where Open is set.
	Reopener FlaggedReopener
	Caps     SpawnCaps
	// Chain answers whether a never-opened goal or topic already has a live
	// manager session. Nil disables goal/topic admission — the tick then opens
	// tasks only, which is the pre-2026-11-19 behaviour and what a test that
	// predates this field gets.
	Chain ManagerChainProbe
	// TaskSessions answers whether a live session is registered under a task
	// row's name. It is what lets the recently-spawned guard end when the spawn
	// it protects is gone, instead of holding the row for the whole window.
	// Nil disables the check — such a row is held exactly as before, which is
	// what a test that predates this field gets.
	TaskSessions TaskSessionProbe
	// Ledger supplies the spawn times the recently-spawned guard reads. A nil
	// ledger disables that half of the guard rather than refusing every row.
	//
	// The TICK reads this one, and it reads it fresh: a spawn the guard misses
	// reopens a row that is already running.
	Ledger LedgerReader
	// SnapshotLedger supplies the rows the read-only Openable endpoint serves.
	//
	// Separate from Ledger on purpose. Openable is read per board request, and
	// decoding the whole ledger per request is the cost this field removes; the
	// tick's own guard cannot take the same staleness, so it keeps the raw reader.
	// Nil falls back to Ledger, which is what a test that predates this field gets.
	SnapshotLedger LedgerReader
	// SleepMarkers reads the sweep-gate `.sleeping` marker instant, so the tick
	// holds a slept row exactly as the by-name open does. Nil disables the read,
	// which is what a test that predates this field gets.
	SleepMarkers SleepMarkerReader
	// Running sets `running: true` on an operator-flagged row that lacks it, before
	// the row opens. The flag still starts work; it does so by setting the field the
	// tick reads. Nil disables the write.
	Running RunningSetter
	// AutoClose closes the live session of a held or beyond-floor deferred row,
	// through the Stop endpoint's own guards. Nil disables the pass, which is what
	// a test that predates it gets and what a daemon with no Stop surface gets.
	AutoClose AutoCloser
	// StoppedRows re-reads a `running: false` row's page before AutoClose closes
	// it, so a stale list row never closes a session. Nil refuses that close.
	StoppedRows StoppedRowConfirmer
	// DetachedSessions names the sessions no terminal shows; only those are closed
	// for a finished row. Nil closes none of them.
	DetachedSessions DetachedSessionReader
	// WantedRows re-reads an admitted row's page before it is opened, so a stale
	// list row never undoes the operator's stop. Its optional WantedModeConfirmer
	// half re-reads the page before a mode switch, so a stale list row never
	// undoes a switch the operator just made. Nil skips the re-read.
	WantedRows WantedRowConfirmer
	// Restarter runs a mode switch through the restart primitive — the same
	// guarded kill+resume the reconcile endpoint uses — so a switch whose nudge
	// was dropped, or was refused busy-target while the session was mid-turn,
	// lands on a later tick. Nil disables the switch (no mode-switch decision).
	Restarter Restarter
	// ModeLiveness answers a live session's actual mode, so the tick can compare
	// it with the page's wanted `mode`. Nil leaves the actual mode unknown and no
	// switch is decided.
	ModeLiveness ReconcileModeLiveness
	// OwnVault is the vault family this daemon serves. A row from another family
	// is skipped at SELECTION (`foreign-vault`) and never reaches the open batch,
	// so this daemon does not spend an open attempt — or a ledger write — on a row
	// only another daemon can serve. The zero value disables the gate.
	//
	// It is the same `DaemonVault` the open executor carries, and the same rule
	// (`RefuseForeignVault`): one implementation of "which vault is mine", read at
	// the earliest point a row can be dropped.
	OwnVault DaemonVault
	// Parked is the park gate. A nil gate is inactive, which is what a test that
	// predates it gets and what the daemon gets when the state directories cannot
	// be resolved.
	Parked ParkedHold
	// Poster posts the stall escalation card. Nil disables the escalation, which is
	// what a fixture that predates it gets and what the daemon gets when the
	// attention URL is unset.
	Poster AttentionPoster
	// Cards answers "is there already a card for this dedup key". It is what makes
	// one stall episode post exactly one card across ticks AND restarts: the daemon
	// restarts on every deploy while the stall clock survives it, so a
	// tick-counting guard would re-post after each restart. Nil disables the
	// escalation for the same reason as Poster — without the lookup there is no way
	// to post only once.
	Cards CardLookup
	// Sessions is the wrapper's own durable child table — the half of the
	// recently-spawned guard that still answers while the attention-controller is
	// down. Nil resolves it from the state directory, which `Home` and `Getenv`
	// scope: a spec that leaves both zero reads the host's real `~/.local/state`,
	// so every spec sets them.
	Sessions SessionStore
	// Home overrides the home directory the state directory resolves under, and
	// Getenv overrides the environment lookup (defaulting to os.Getenv). Both exist
	// so a spec cannot silently read the host's child table.
	Home   string
	Getenv func(string) string
	// CacheDir is where the last good row set is persisted between restarts.
	// Empty resolves it from the daemon's state directory, which `Home` and
	// `Getenv` scope, exactly as the session store resolves its own.
	CacheDir string
	// ProjectsDir is the Claude Code projects dir the liveness classifier reads the
	// transcript mtime from. Empty resolves to ~/.claude/projects.
	ProjectsDir string
	// Stall is the progress clock this tick judges rows by. The daemon sets it to
	// the family's shared clock, so a resume through the open executor clears the
	// same instance the tick reads. Nil builds one lazily over CacheDir.
	Stall ProgressStallClock
	// progressStallOnce and progressStall build the stall clock lazily, so a
	// fixture that never reaches the predicate never touches a state file.
	progressStallOnce sync.Once
	progressStall     ProgressStallClock
	// stallEscalatedOnce and stallEscalated remember which stall episodes have
	// already been carded, so the board is asked once per episode rather than once
	// per tick. In-process only; the board lookup is the cross-restart guarantee.
	stallEscalatedOnce sync.Once
	stallEscalated     *stallEscalatedTracker
	// resumeChurnOnce and resumeChurn count consecutive resumes that produced no
	// progress, so a row the tick keeps reopening without moving is stopped rather
	// than resumed forever. Persisted beside the stall clock.
	resumeChurnOnce sync.Once
	resumeChurn     *resumeChurnTracker
	// rowStateChange is the per-row progress clock the state classifier reads. It is
	// a SEPARATE clock from progressStall: that one decides whether the tick HOLDS a
	// row, and stamping it here would change what the tick opens.
	rowStateChangeOnce sync.Once
	rowStateChange     *rowStateChangeTracker
	// statesMu guards lastStates, the last classification the read endpoint serves
	// from another goroutine. nil until the first tick classifies. It guards the
	// abstention too: both are read from the handler goroutine while a tick writes.
	statesMu   sync.Mutex
	lastStates *FlaggedStatesSnapshot
	// AsyncOpen moves the tick's spawns off the tick goroutine: openPending hands
	// the admitted batch to a background goroutine that runs OpenTick and records
	// the verdicts when it finishes, logging its own `flagged-tick opened=` line.
	// The tick line of the tick that admitted the rows reports opened=0. Off by
	// default so a fixture's tick stays synchronous.
	AsyncOpen bool
	// asyncOpenWG tracks background open batches; Run waits for them before
	// returning.
	asyncOpenWG sync.WaitGroup
	// stateMu serializes a background open batch's verdict recording against the
	// next tick body.
	stateMu sync.Mutex
	// closerMu guards closers, the per-session last-closer cache shared across
	// ticks (see flagged_state_cache.go).
	closerMu sync.Mutex
	closers  map[string]closerCacheEntry
	// closerMemo is the current tick's closer text by path: a row's parked
	// declaration and its state classification read the same session event file,
	// so one tick stats and reads it once. Nil outside a tick.
	closerMemo map[string]string
	// lastCloser overrides lastCloserText in cachedLastCloser; nil means
	// lastCloserText. A test counts reads through it.
	lastCloser func(path string) (string, bool)
	// parkedCloserOnce wires the park gate's session-tail reads through this
	// tick's closer cache on the first park-gate call.
	parkedCloserOnce sync.Once
	// transcriptIndexMu guards the project transcript index shared across ticks
	// (see flagged_state_cache.go).
	transcriptIndexMu            sync.Mutex
	transcriptIndexDir           string
	transcriptIndexRoot          time.Time
	transcriptIndexRootScannedAt time.Time
	transcriptIndexDirs          map[string]transcriptDirState
	transcriptIndex              projectTranscriptIndex
	// abstained names why this process published no classification, and when that
	// tick ran. It is empty on a healthy tick, so a later tick clears a restart's
	// abstention rather than leaving it to be read forever.
	abstained   string
	abstainedAt time.Time
	// openableMu guards the openable route's row set below. GET /api/1.0/openable
	// is polled per board request, and each request used to run the tick's whole
	// read — one ListAll per kind — so every poll re-downloaded the vault.
	// publishOpenableRows stores the set each tick decided on, and the route serves
	// that; only a set older than two tick intervals falls back to a read. The
	// mutex is held across that fallback, so concurrent requests share one
	// download rather than racing.
	openableMu   sync.Mutex
	openableRows []FlaggedRow
	openableAt   time.Time
	// openableEntries caches the COMPUTED verdict set, not just the rows. Serving
	// the rows cheaply was not enough: Openable() still ran the ledger read, the
	// child/task liveness probes and gateRow's per-row page read on every request,
	// which kept the endpoint at 0.5–10 s (measured 2026-12-14). The tick
	// refreshes this cache right after it publishes its rows, so a board poll
	// returns a verdict that is never older than one tick and costs no I/O.
	openableEntries   []OpenableEntry
	openableEntriesAt time.Time
	// openableGates holds the per-row verdict the tick itself reached, keyed by
	// row.Key(). It is what lets the route answer WITHOUT calling gateRow: the
	// read-only pass was the remaining cost after the rows were cached, and it is
	// the same decision the tick already made one moment earlier.
	openableGates   map[string]openableGate
	openableGatesAt time.Time
	// OpenCards and CardCloser serve the broken-rows card. OpenCards is the OPEN-only
	// lookup — unlike Cards, which reads history for the stall card — because the
	// broken card asks "is my card still open", only to close it after a restart.
	OpenCards  CardLookup
	CardCloser AttentionCloser
	brokenCard brokenCardState
	Now        libtime.CurrentDateTimeGetter
	// Interval defaults to DefaultFlaggedTickInterval.
	Interval time.Duration
	// ReadTimeout bounds one predicate read, defaulting to predicateTimeout.
	// It is a field rather than only a constant so a test can drive the
	// abandonment path without waiting the production two minutes.
	ReadTimeout time.Duration
	// FirstReadRetry is how soon a failed read is retried before this process
	// has landed a live read, defaulting to firstReadRetry. A field for the same
	// reason as ReadTimeout: a test drives the retry path in milliseconds.
	FirstReadRetry time.Duration
	// BodyBudget bounds one tick body, defaulting to half the interval. It exists because
	// the ticker coalesces missed ticks: a body that blocks for minutes stops the
	// tick entirely, and `read_duration` cannot see it (the read runs elsewhere).
	// A field, so a spec drives the bound without waiting a production interval.
	BodyBudget time.Duration
	// Logf defaults to log.Printf.
	Logf func(format string, args ...any)

	// openedMutex guards opened.
	openedMutex sync.Mutex
	// opened records, in process, when this tick opened a never-opened row, keyed
	// by labelKey(row name). ⚠️ The ledger is not enough on its own: a tab spawn
	// files its ledger row only once the session registers (an 8 s deadline), and
	// a ledger outage files nothing — either way the next tick would find no
	// record and open the same row again. Bounded by the number of distinct task
	// names this daemon ever opened fresh; expired entries are ignored by the
	// window check, not pruned.
	opened map[string]time.Time
	// spawnNotLandedRetried records, per label, that a `spawn-not-landed` retry
	// has already been issued. It makes the retry exactly once: without it every
	// tick inside the 90-min window would retry the same failed spawn again.
	// Guarded by openedMutex.
	spawnNotLandedRetried map[string]bool
	// openRetries counts, per row key, consecutive transient open failures. It
	// is what bounds the retry: a row is tried again on later ticks until the
	// count reaches transientOpenRetryLimit, then named in the broken count.
	// Guarded by openedMutex.
	openRetries map[string]int
	// OpenRetryDisabled names the row keys whose transient retry is switched off.
	// Empty is the daemon's normal state; the probe that measures the broken-count
	// path sets one key so that path fires on its first failure.
	OpenRetryDisabled map[string]bool
	// OpenFailOnce names the row keys whose open is failed once, with a transient
	// message, before the real open runs — the probe's way of summoning the
	// failure the retry exists for. Empty in normal operation.
	OpenFailOnce map[string]bool
	// openFailedOnce records, per row key, that the injected failure is spent.
	// Guarded by openedMutex.
	openFailedOnce map[string]bool
	// stallResumeOnce and stallResume build the spent-allowance store lazily, so a
	// fixture that never reaches the predicate never touches a state file.
	stallResumeOnce sync.Once
	stallResume     *stallResumeStore

	// skippedMutex guards skipped.
	skippedMutex sync.Mutex
	// skipped records, in process, when this tick last held a row back, keyed by
	// session id. It is what separates the two resume-delay classes: a row with
	// no entry here was resumable at its stop (the could-continue class), while
	// a row with one only became able somewhere between that skip and its open.
	//
	// ⚠️ In process only, and that is deliberate. A restart empties it, so the
	// first resume after a restart is measured from `ended_at` and lands in the
	// could-continue class — the honest reading, since a restart genuinely does
	// cost that row the restart's duration.
	skipped map[string]time.Time

	// ProcessStart is when this process began serving the tick. A resume whose
	// stop predates it cannot be attributed to this process's own wait: the row
	// was stopped before the process existed, so part of the delay is the
	// restart itself. Those rows go to ResumeDelaysRestart rather than
	// ResumeDelays, so the graded population can be computed without them while
	// they stay visible.
	//
	// Zero means no boundary is known, and then nothing is classified as
	// restart-spanning — which is what a fixture that predates this field gets.
	// The daemon stamps it at construction from its injected clock.
	ProcessStart time.Time

	// Idle re-drives a row whose child this process holds idle. Nil disables the
	// branch: such a row is skipped `not-absent`, as before.
	Idle FlaggedIdleNudger
	// nudgedMutex guards nudged.
	nudgedMutex sync.Mutex
	// nudged maps a session id to when this process last nudged it.
	nudged map[string]time.Time
}

// idleNudgeDue reports whether a not-absent row should be nudged now.
func (t *FlaggedTick) idleNudgeDue(ctx context.Context, row FlaggedRow, now time.Time) bool {
	if t.Idle == nil {
		return false
	}
	t.nudgedMutex.Lock()
	at, ok := t.nudged[row.SessionID]
	t.nudgedMutex.Unlock()
	if ok && now.Sub(at) < idleNudgeWindow {
		return false
	}
	return t.Idle.HoldsIdleChild(ctx, row)
}

// rememberNudged records a session this process just nudged.
func (t *FlaggedTick) rememberNudged(sessionID string, at time.Time) {
	t.nudgedMutex.Lock()
	defer t.nudgedMutex.Unlock()
	if t.nudged == nil {
		t.nudged = map[string]time.Time{}
	}
	t.nudged[sessionID] = at
}

// rememberOpened records a never-opened row this process just opened.
func (t *FlaggedTick) rememberOpened(row FlaggedRow, at time.Time) {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	if t.opened == nil {
		t.opened = map[string]time.Time{}
	}
	t.opened[labelKey(row.Name)] = at
}

// spawnNotLandedDue reports whether the row's spawn never landed: this tick
// opened it more than spawnNotLandedWindow ago, has not retried it yet, and the
// child table shows its child has exited while the row still has no session id.
//
// The exit fact is read from the child table's pid, never from the cached row —
// the row cache can be 65 minutes old, so a cached `recently-spawned` reading
// cannot tell a slow start from a dead one.
func (t *FlaggedTick) spawnNotLandedDue(ctx context.Context, row FlaggedRow) bool {
	if t.Sessions == nil || row.SessionID != "" {
		return false
	}
	key := labelKey(row.Name)
	t.openedMutex.Lock()
	at, opened := t.opened[key]
	retried := t.spawnNotLandedRetried[key]
	t.openedMutex.Unlock()
	if !opened || retried {
		return false
	}
	if t.now().Sub(at) < spawnNotLandedWindow {
		return false
	}
	records, err := t.Sessions.List(ctx)
	if err != nil {
		return false
	}
	matched := false
	for _, record := range records {
		if record.Options.Label != row.Name {
			continue
		}
		matched = true
		// Any live child is a slow start, not a failed spawn; the normal
		// recently-spawned guard covers it. Checking every matching record, not
		// the first in directory order, stops a retry beside a live child.
		if pidAlive(record.ChildPID) {
			return false
		}
	}
	return matched
}

// rememberSpawnNotLanded records that the row's single retry has been issued.
func (t *FlaggedTick) rememberSpawnNotLanded(row FlaggedRow) {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	if t.spawnNotLandedRetried == nil {
		t.spawnNotLandedRetried = map[string]bool{}
	}
	t.spawnNotLandedRetried[labelKey(row.Name)] = true
}

// rememberSkipped records that this tick held the row back, at `at`.
func (t *FlaggedTick) rememberSkipped(row FlaggedRow, at time.Time) {
	if row.SessionID == "" {
		return
	}
	t.skippedMutex.Lock()
	defer t.skippedMutex.Unlock()
	if t.skipped == nil {
		t.skipped = map[string]time.Time{}
	}
	t.skipped[row.SessionID] = at
}

// skippedAt returns when this tick last held the row back, if it did.
func (t *FlaggedTick) skippedAt(sessionID string) (time.Time, bool) {
	t.skippedMutex.Lock()
	defer t.skippedMutex.Unlock()
	at, ok := t.skipped[sessionID]
	return at, ok
}

// mergeOpened folds this process's own opens into the ledger-derived map.
func (t *FlaggedTick) mergeOpened(recent map[string]time.Time) {
	t.openedMutex.Lock()
	defer t.openedMutex.Unlock()
	for key, at := range t.opened {
		if prev, ok := recent[key]; !ok || at.After(prev) {
			recent[key] = at
		}
	}
}

// flaggedRowCache holds the most recent predicate read.
//
// It exists because the predicate measured 18.8 MINUTES wall against 75 seconds
// of CPU (2026-11-12): `flagged-rows.py` probes liveness by spawning a subprocess
// per row, and those probes time out. Reading it synchronously on the tick meant
// one slow read cost an entire tick — the loop's period became read + interval
// (~34 min) instead of the 15 minutes SC1 names.
//
// With the cache the tick always fires on schedule against the last good row set,
// and a slow read costs freshness rather than a tick.
type flaggedRowCache struct {
	mutex sync.RWMutex
	// snap is the whole read, not just the eligible rows: the close pass and the
	// deferred count are served from the same download, so one tick lists every
	// kind once instead of three times.
	snap    FlaggedRowSnapshot
	lastErr error
	// readFor is how long the most recent read attempt took, successful or not.
	// It is carried here rather than in the result because the read happens off
	// the tick's goroutine: the tick reports the cost of the read it is serving,
	// which is the number the read-cost measurement is about.
	readFor time.Duration
	set     bool
	// persistedAt is the read time of a row set loaded from disk, and fromDisk
	// marks that no read has landed yet in this process. Together they let the
	// first tick after a start say what it is serving instead of pretending the
	// set is fresh — and stop saying it the moment a real read replaces it.
	persistedAt time.Time
	fromDisk    bool
	// rowsAt is when the served rows were read (the read's start), and is what
	// `rows_age=` reports and the served-set bound is checked against. A set
	// loaded from disk carries the time it was written there.
	rowsAt time.Time
}

// store records one read.
//
// A FAILED read never discards the last good row set. That is the point of the
// cache: the read is bounded by predicateTimeout, a kill is an expected outcome of
// that bound, and one killed read must cost freshness rather than every later tick.
//
// Before this, the error was stored alongside the rows and tickAndLog returned
// early on it, so a single kill disabled EVERY subsequent tick until a read
// succeeded. On 2026-11-16 that turned one killed read into 18 consecutive dead
// ticks and four operator-flagged rows opening 2 h 01 m late.
//
// A failed FIRST read leaves set=false on purpose: there is no good row set yet, so
// the tick keeps logging `skipped` rather than fabricating an empty one.
// store records one read of the eligible rows.
//
// It is the narrow form of storeSnapshot: a caller that has only the eligible set
// (a fixture, a probe) caches exactly that, and the two derived halves stay
// unread so the tick falls back to the source for them.
func (c *flaggedRowCache) store(rows []FlaggedRow, err error, took time.Duration, at time.Time) {
	c.storeSnapshot(FlaggedRowSnapshot{Rows: rows}, err, took, at)
}

// storeSnapshot records one whole read.
func (c *flaggedRowCache) storeSnapshot(
	snap FlaggedRowSnapshot, err error, took time.Duration, at time.Time,
) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.readFor = took
	if err != nil {
		c.lastErr = err
		return
	}
	snap.ReadAt = at
	c.snap, c.lastErr, c.set, c.rowsAt = snap, nil, true, at
	c.fromDisk = false
}

// seedFromDisk primes the cache with the row set a previous process persisted.
//
// It never overwrites a row set a read has already landed: the tick may load the
// file while the first read is in flight, and a fresh read is always the better
// answer. An empty set is accepted deliberately — a predicate that legitimately
// found no eligible rows is a real answer, and skipping the first tick for it
// would cost exactly the dead tick this exists to remove.
func (c *flaggedRowCache) seedFromDisk(rows []FlaggedRow, readAt time.Time) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.set {
		return
	}
	// A persisted set carries the eligible rows only, so ClosableRead and
	// DeferredRead stay false: the first tick after a start falls back to the
	// source for those two, exactly as it did before the snapshot existed. Only
	// the steady-state tick is served from one download.
	c.snap = FlaggedRowSnapshot{Rows: rows, ReadAt: readAt}
	c.persistedAt, c.fromDisk, c.set, c.rowsAt = readAt, true, true, readAt
}

// persistedAge reports when the row set on disk was read, and whether the cache
// is still serving it. It is false as soon as a real read lands.
func (c *flaggedRowCache) persistedAge() (time.Time, bool) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.persistedAt, c.fromDisk
}

// snapshot returns the row set the tick should serve, how long the read behind it
// took, whether there is a row set at all, and the last read's error when the rows
// are stale (the error is last because ST1008 requires it).
func (c *flaggedRowCache) snapshot() (
	snap FlaggedRowSnapshot, readFor time.Duration, ok bool, stale error,
) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.snap, c.readFor, c.set, c.lastErr
}

// servedAge reports how long ago the served row set was read. ok is false only
// when no set has landed yet, so a tick that serves nothing does not report an
// age it cannot know.
func (c *flaggedRowCache) servedAge(now time.Time) (time.Duration, bool) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	if !c.set {
		return 0, false
	}
	return now.Sub(c.rowsAt), true
}

// intervalOrDefault is the tick interval this daemon runs on.
func (t *FlaggedTick) intervalOrDefault() time.Duration {
	if t.Interval <= 0 {
		return DefaultFlaggedTickInterval
	}
	return t.Interval
}

// Run ticks until the context ends.
//
// The first tick fires immediately rather than after one interval: a daemon that
// restarts after a deploy should reopen what went dark during the restart, and
// waiting a full interval to do it is a liveness gap the restart itself created.
// Until the first read returns the tick logs `skipped` rather than blocking.
func (t *FlaggedTick) Run(ctx context.Context) error {
	interval := t.intervalOrDefault()
	cache := &flaggedRowCache{}
	stateDir := t.flaggedCacheDir(ctx)
	t.seedCacheFromDisk(cache, stateDir, interval)
	// The refresh loop writes the row cache into stateDir, so Run must not return
	// while it can still write: a caller that removes stateDir after Run returns
	// (a test's TempDir cleanup, a daemon shutting down) would otherwise race a
	// late `saveFlaggedCache`. Observed as "unlinkat … directory not empty" in
	// the send-timeout spec even after that spec joined Run itself.
	refreshDone := make(chan struct{})
	// firstLive carries one signal: the first read this process landed. The tick
	// runs on it at once, so the count it withheld (`no-read-since-start`) is
	// published when the read lands rather than up to one interval later.
	firstLive := make(chan struct{}, 1)
	go func() {
		defer close(refreshDone)
		t.refreshLoop(ctx, cache, interval, stateDir, firstLive)
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		// The body runs under its own budget. `time.NewTicker` buffers one tick
		// and drops the rest, so a body that outlasts the interval coalesces every
		// tick behind it and the loop does not iterate again until the body
		// returns — the tick goes dark for as long as one body blocks.
		//
		// Measured 2026-12-12: five tick-less gaps over 5 minutes in 24 h, with
		// `read_duration=1s` throughout because the read runs on the refresh
		// goroutine and never sees the body's cost. Each gap began within 0–4 s of
		// `read failed: … vault-api unavailable`, and through the gap the daemon
		// kept writing thousands of lines a minute — the tick goroutine alone was
		// stuck, not the process. Bounding the body keeps the loop returning
		// within one interval for every ctx-aware call in it. The spawn path is
		// not one: `openBatch` hands each in-flight row `context.WithoutCancel`,
		// so a slow spawn still outlasts the budget by design.
		bodyCtx, cancelBody := context.WithTimeout(ctx, t.bodyBudget(interval))
		t.tickAndLog(bodyCtx, cache)
		cancelBody()
		select {
		case <-ctx.Done():
			<-refreshDone
			t.waitAsyncOpen()
			return ctx.Err()
		case <-ticker.C:
		case <-firstLive:
		}
	}
}

// waitAsyncOpen waits for background open batches before Run returns, bounded so
// a hung spawn cannot hold shutdown indefinitely.
func (t *FlaggedTick) waitAsyncOpen() {
	done := make(chan struct{})
	go func() {
		t.asyncOpenWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

// bodyBudget bounds one tick body, defaulting to half the interval.
//
// The body does sequential network work (ledger, child liveness, task registry,
// per-row gates, the open batch), so when a store it reads is unavailable each
// call burns its own timeout and the total outlasts the interval. Half the
// interval leaves the loop slack: a body that hits the budget returns before the
// next tick is due, instead of colliding with it.
//
// A cancelled body is not a lost one. `openBatch` stops before the next row and
// the tick's summary still runs, so the rows it never reached are reported as
// `body budget expired` rather than dropped; a row already mid-open finishes on
// its detached context and returns a real verdict. A budget that fires therefore
// costs an open attempt, never a row.
//
// A field rather than only a constant, for the same reason as ReadTimeout: a
// spec drives the path in milliseconds instead of waiting a production interval.
func (t *FlaggedTick) bodyBudget(interval time.Duration) time.Duration {
	if t.BodyBudget > 0 {
		return t.BodyBudget
	}
	return interval / 2
}

// flaggedCacheDir resolves the directory the row set is persisted in.
//
// Empty means "not persisted": a daemon whose state directory cannot be resolved
// keeps the pre-existing behaviour (one skipped tick per start) rather than
// inventing a location. It is logged once, at start, so a silent loss of the
// optimisation is visible.
func (t *FlaggedTick) flaggedCacheDir(ctx context.Context) string {
	if t.CacheDir != "" {
		return t.CacheDir
	}
	sessions, err := SessionRoot(ctx, "", t.Home, t.Getenv)
	if err != nil {
		t.logf("flagged-tick: state dir unavailable, row cache is not persisted: %v", err)
		return ""
	}
	// The sessions root, deliberately: it is the one directory the daemon already
	// owns and resolves identically in both flag and default form. A file there
	// cannot be mistaken for a session — the store lists directories only.
	return sessions
}

// cacheMaxAge bounds how old a persisted row set may be and still be served.
//
// It is the same envelope the tick's own decision age already assumes: a read
// that started just before a spawn, then a full read and an interval after it —
// 2 × predicateTimeout + one interval, which is what `recentlySpawnedWindow`
// (90 minutes) is sized against. A set older than that is refused, so a daemon
// that was down for hours cannot decide the fleet's state on a stale reading.
func (t *FlaggedTick) cacheMaxAge(interval time.Duration) time.Duration {
	timeout := t.ReadTimeout
	if timeout <= 0 {
		timeout = predicateTimeout
	}
	return 2*timeout + interval
}

// seedCacheFromDisk primes the cache with the previous process's last good read.
//
// A refused set is logged with its age and the bound, so "the cache existed but
// was too old" is distinguishable from "there was no cache" in the same log.
func (t *FlaggedTick) seedCacheFromDisk(
	cache *flaggedRowCache, stateDir string, interval time.Duration,
) {
	if stateDir == "" {
		return
	}
	rows, readAt, ok := loadFlaggedCache(stateDir)
	if !ok {
		return
	}
	age := t.now().Sub(readAt)
	if age < 0 || age > t.cacheMaxAge(interval) {
		t.logf("flagged-tick cache refused: %d rows read %s ago, older than the %s bound",
			len(rows), age.Truncate(time.Second), t.cacheMaxAge(interval))
		return
	}
	cache.seedFromDisk(rows, readAt)
	t.logf("flagged-tick cache restored: %d rows read %s ago", len(rows), age.Truncate(time.Second))
}

// refreshLoop keeps the row set warm, off the tick's critical path.
//
// The first read starts at once: until a read lands in THIS process the tick
// either skips or serves a set a previous process read and withholds its count
// (`no-read-since-start`), so there is nothing to protect by waiting. A failed
// read before the first success retries after firstReadRetry rather than a full
// interval — see nextReadStart. Once a read has landed, every read starts
// serveGrace before a tick, so the set a tick serves was read shortly before it.
func (t *FlaggedTick) refreshLoop(
	ctx context.Context, cache *flaggedRowCache, interval time.Duration, stateDir string,
	firstLive chan<- struct{},
) {
	anchor := t.now()
	next := anchor
	live := false
	retry := t.FirstReadRetry
	if retry <= 0 {
		retry = firstReadRetry
	}
	for {
		if wait := next.Sub(t.now()); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		started := t.now()
		snap, err := t.readRows(ctx)
		// Measure even a failed read: a kill at predicateTimeout is the worst case
		// the cost measurement exists to catch, so dropping it would bias the p95
		// down exactly on the slow reads.
		cache.storeSnapshot(snap, err, t.now().Sub(started), started)
		if err == nil {
			if !live {
				// Buffered with room for exactly this one send, so it never blocks.
				firstLive <- struct{}{}
			}
			live = true
			// Persist only a successful read, and treat a failed write as a lost
			// optimisation rather than a tick failure: the in-process cache still
			// serves this process, and only the next start pays for it.
			if saveErr := saveFlaggedCache(ctx, stateDir, snap.Rows, started); saveErr != nil {
				t.logf("flagged-tick cache save failed: %v", saveErr)
			}
		} else if !live {
			t.logf("flagged-tick read retry in %s: no live read since start", retry)
		}
		next = nextReadStart(anchor, started, interval, retry, live)
	}
}

// tickAndLog runs one tick against the cached row set and writes its line.
func (t *FlaggedTick) tickAndLog(ctx context.Context, cache *flaggedRowCache) {
	snap, readFor, ok, stale := cache.snapshot()
	rows := snap.Rows
	if !ok {
		// No good row set yet. Name the failure when there was one — a first read
		// that always fails would otherwise log `skipped: predicate has not
		// returned yet` forever and hide its own error.
		if stale != nil {
			t.logf("flagged-tick read failed: %v (%s, no good row set yet — skipping)",
				stale, readFor)
		}
		t.logf("flagged-tick skipped: predicate has not returned yet")
		return
	}
	at, fromDisk := cache.persistedAge()
	if fromDisk {
		// The first tick after a start. Naming the set and its age is what makes
		// the restart cheap AND visible: the tick opens on the last good rows
		// instead of dying, and a set old enough to be wrong is a number the
		// operator can read rather than a silent assumption.
		t.logf("flagged-tick served persisted rows: %d rows read %s ago (no read since start)",
			len(rows), t.now().Sub(at).Truncate(time.Second))
	}
	if stale != nil {
		// The read failed; the tick still runs on the last good row set. The
		// failure gets its own line, deliberately distinct from `flagged-tick
		// failed` (which means no tick ran): a stale tick must be visible in the
		// log without being counted as a dead one, or a 24 h measurement cannot
		// tell "served stale rows" from "opened nothing".
		t.logf("flagged-tick read failed: %v (%s, serving %d rows from the last good read)",
			stale, readFor, len(rows))
	}
	// A set served from disk was read by a previous process, so this process has
	// measured nothing: the decision pass still runs, but the classification is
	// withheld from the read endpoint. `stale == nil` and `fromDisk` cannot both be
	// false here, so the two reasons are mutually exclusive on the line.
	result := t.tickFromRowsWith(ctx, snap, !fromDisk)
	if fromDisk {
		t.recordAbstention(abstentionNoReadSinceStart, t.now())
	} else {
		t.recordAbstention("", time.Time{})
	}
	switch {
	case fromDisk && stale != nil:
		// The read failure is the more actionable reason on the summary line, but
		// the abstention must still be visible: two different things went wrong.
		result.RowsStale = staleReason(stale)
		t.logf("flagged-tick abstained: %s — the served %d rows were read %s ago, so no count is published",
			abstentionNoReadSinceStart, len(rows), t.now().Sub(at).Truncate(time.Second))
	case fromDisk:
		result.RowsStale = abstentionNoReadSinceStart
	case stale != nil:
		result.RowsStale = staleReason(stale) // say the cached set on the summary line too
	}
	// read_duration= is the read-cost measurement: the cost of the most recent read
	// ATTEMPT, including a failed one — a read killed at the bound is the slow case
	// this exists to catch, so reporting only successful reads would bias the p95
	// down exactly where it matters. It is emitted on the tick line, not the detail
	// line, so a grep for it counts ticks.
	// rows_age= is the served set's age, not the read's cost: read_duration says
	// how long the read took, rows_age says how old the data it produced is. A
	// set older than the bound gets its own line, so "served a stale set" is
	// greppable and countable rather than inferred from read_duration.
	ageField := "unknown"
	if age, aged := cache.servedAge(t.now()); aged {
		ageField = age.Round(time.Second).String()
		if maxAge := servedSetMaxAge(t.intervalOrDefault()); age > maxAge {
			t.logf("flagged-tick stale rows: served set read %s ago, over the %s bound",
				age.Truncate(time.Second), maxAge)
		}
	}
	t.logf("%s read_duration=%s rows_age=%s", result.Line(), readFor.Round(time.Second), ageField)
	// The detail line is logged separately so it carries its own timestamp: a
	// newline embedded in one Printf would leave the second line unprefixed and
	// harder to pair with the tick it belongs to.
	if detail := result.Detail(); detail != "" {
		t.logf("%s", detail)
	}
}

// familyLabel names the vault family this tick serves, for the tick lines.
//
// It reads the same OwnVault the foreign-vault gate reads, so "which vault is
// mine" has one source on both the decision and the log. Empty when the daemon
// named no vault — the single-family deployment, whose line stays as it was.
func (t *FlaggedTick) familyLabel() string {
	return strings.Join(t.OwnVault.Families(), ",")
}

func (t *FlaggedTick) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// recordAbstention sets or clears the reason this process published no
// classification. It is called on every tick, so a healthy tick clears the
// abstention a restart left behind.
func (t *FlaggedTick) recordAbstention(reason string, at time.Time) {
	t.statesMu.Lock()
	defer t.statesMu.Unlock()
	t.abstained = reason
	t.abstainedAt = at
}

// Tick runs one reopen pass and reports what it did.
//
// Every guard is a named branch with its own reason string, because the log line
// is the only evidence a 24 h measurement has: `refused=3` with no reasons would
// be indistinguishable from a tick that opened nothing because it was broken.
func (t *FlaggedTick) Tick(ctx context.Context) (FlaggedTickResult, error) {
	snap, err := t.readRows(ctx)
	if err != nil {
		return FlaggedTickResult{}, err
	}
	snap.ReadAt = t.now()
	return t.tickFromRowsWith(ctx, snap, true), nil
}

// rowAction is what the pre-cap guards decide for one row.
type rowAction int

const (
	// rowEligible means the row may proceed to the caps and the reopener.
	rowEligible rowAction = iota
	// rowSkipped means the row is eligible but not due; it is a skip, not a
	// refusal, and it spends no reservation.
	rowSkipped
	// rowRefused means the predicate's own provenance verdict refuses the row.
	rowRefused
	// rowNudge means the row reads not-absent only because this process holds its
	// child idle; it gets a new turn on that child, and spends no reservation.
	rowNudge
)

// classify applies the guards that run before any cap is consulted: the
// eligibility decision, then the park gate.
//
// The order is load-bearing. Provenance is checked before liveness so an
// agent-set flag is reported as REFUSED rather than skipped, and the park gate
// runs only for a row the decision would otherwise open. A hold is a SKIP, not
// a refusal: the row is eligible but the observable its last session parked on
// has not moved, so it must not spend a reservation, must not halt the opening
// pass, and must not count against the per-tick row budget.
func (t *FlaggedTick) classify(
	ctx context.Context,
	row FlaggedRow,
	recent map[string]time.Time,
	dead map[string]struct{},
	childLive map[string]bool,
	childErr error,
	now time.Time,
	readOnly bool,
	taskLive taskSessionLiveness,
) (string, rowAction, bool) {
	// The vault-family gate runs FIRST, before provenance, freshness, the park
	// gate and any registry probe: a row from another family is not this daemon's
	// to open at all, so every later gate would only spend work on an answer that
	// is already known. It is a SKIP rather than a refusal because the row is not
	// defective — it is simply another daemon's — and because the open endpoint's
	// own `vault-mismatch` refusal must stay reserved for a request that names a
	// foreign row explicitly.
	//
	// ⚠️ Dropping the row here is what stops the cadence race. The 2-minute
	// private daemon otherwise re-claims a `seibert-*` row on every one of the
	// owning daemon's 15-minute intervals, and the row's whole dark period is
	// spent in refused attempts.
	//
	// ⚠️ The comparison is NAME-ONLY, and that is a deliberate narrowing of what
	// the open-time guard accepts. A FlaggedRow carries the vault's name and never
	// its path, so this call passes an empty target path and `RefuseForeignVault`
	// falls back to the family compare instead of its same-path allowance. A
	// daemon whose own vault name resolves to a different family than the vault
	// names its rows carry is therefore a misconfiguration that now opens nothing
	// — which is the honest outcome, and visible as every row skipping
	// `foreign-vault`. Both production daemons resolve a real configured name
	// (`private-personal`, `seibert-brogrammers`), so the two agree.
	if err := RefuseForeignVault(ctx, t.OwnVault, row.Vault, ""); err != nil {
		return reasonForeignVault, rowSkipped, false
	}
	// A row whose own page could not be read is refused BY NAME, not opened and
	// not dropped: one unreadable page must not freeze the tick's whole row set.
	// Checked AFTER the foreign gate so another family's unreadable row is still
	// skipped as foreign — its owning daemon reports it, and refusing it here
	// would surface it in every family's read.
	if row.RowError != "" {
		return OpenReasonRowUnreadable, rowRefused, false
	}
	// Provenance and blocked_by are checked FIRST, exactly as `decision` orders
	// them: a refused or blocked row must not spend a registry probe (rowFreshness)
	// or a retry (spawnNotLandedDue) it will never use, and must report its own
	// reason rather than `chain-unreadable`.
	if len(row.Refused) > 0 {
		return row.Refused[0], rowRefused, false
	}
	if len(row.BlockedBy) > 0 {
		return reasonBlocked, rowSkipped, false
	}
	fresh, chainReason, chainSkip := t.rowFreshness(ctx, row)
	if chainSkip {
		return chainReason, rowSkipped, false
	}
	// A row whose spawn record has outlived its session is not held: neither the
	// in-process map nor the ledger can tell a spawn that is gone from one still
	// registering, and the live registry can. See taskSpawnEnded.
	admitStaleSpawn := t.taskSpawnEnded(row, recent, now, fresh, taskLive)
	// A spawn that never landed is retried once, before the recently-spawned
	// guard can hold it for the full 90-min window. The retry is REMEMBERED by
	// the caller only after Reopen actually succeeds: a row parked, or refused by
	// caps/rate, must not burn its one retry without a spawn.
	retryNotLanded := t.spawnNotLandedDue(ctx, row)
	if retryNotLanded {
		t.logf("flagged-tick: %s row=%s — retrying once", reasonSpawnNotLanded, row.Name)
	}
	verdict := t.classifyLiveness(ctx, row, dead, childLive, childErr, now)
	// The actual mode is measured only when the page names a wanted mode and the
	// session is live: any other row cannot be switched, so the read is skipped.
	actualMode := RowModeUnknown
	if verdict == livenessLive && t.ModeLiveness != nil &&
		(row.Mode == SpawnModeHeadless || row.Mode == SpawnModeInteractive) {
		measured, err := t.ModeLiveness.ActualMode(ctx, row.Kind, row.Name, row.SessionID)
		if err != nil {
			t.logf("flagged-tick: mode read failed row=%s: %v", row.Key(), err)
		} else {
			actualMode = measured
		}
	}
	// The `.sleeping` marker is the other half of the same park the by-name open
	// reads. It is handed to `decision` rather than evaluated here so the
	// precedence matches `Park` exactly: sleeping, then defer.
	var sleepUntil *time.Time
	if t.SleepMarkers != nil {
		sleep, err := t.SleepMarkers.SleepUntil(ctx, row.Kind, row.Name)
		if err != nil {
			// Fail closed for the OPEN (hold the row), but report a reason that
			// classifies as broken: an unreadable marker is not a wait.
			t.logf("flagged-tick: sleep marker read failed, holding row=%s: %v", row.Key(), err)
			return reasonSleepingUnreadable, rowSkipped, false
		}
		sleepUntil = sleep
	}
	if reason, refused, skipped := decision(row, recent, verdict, now, fresh, retryNotLanded, admitStaleSpawn, sleepUntil, actualMode); refused || skipped {
		if refused {
			return reason, rowRefused, false
		}
		if reason == reasonModeSwitch {
			if readOnly {
				// A read-only caller never switches: report the decision it would act on.
				return reason, rowSkipped, false
			}
			return t.switchModeRow(ctx, row, actualMode), rowSkipped, false
		}
		skipReason, skipAction := t.classifySkip(ctx, row, reason, now, readOnly)
		return skipReason, skipAction, false
	}
	// A read-only caller uses Evaluate (classify+probe, no write, no record) so the
	// endpoint reports the same `parked-until` verdict the tick does without
	// mutating the park store. A gate that cannot Evaluate is skipped on read.
	if reason, held := t.parkedHold(ctx, row, readOnly); held {
		return reason, rowSkipped, false
	}
	// The stall gate runs LAST, after the park gate: a declared park is the more
	// specific observable, and shadowing it would report `progress-stalled` for a
	// row whose closer already names what it waits on. A row reaches here when the
	// park gate did not hold it — no session id, no closer, no `⏰ Ends:`, or a
	// declared park whose observable has been satisfied.
	if reason, held := t.progressStalledHold(ctx, row, now, readOnly, dead); held {
		return reason, rowSkipped, false
	}
	return "", rowEligible, retryNotLanded
}

// rowFreshness decides whether a row with no session should be opened fresh.
//
// A task is fresh under neverOpened. A goal or topic is NOT: the predicate
// returns `create` for a live manager chain as well as a dead one, so the tick
// probes the live registry itself. Live → skip (a duplicate manager would start
// beside it); unreadable → skip (a failed read is not evidence of absence);
// dead → open.
func (t *FlaggedTick) rowFreshness(
	ctx context.Context,
	row FlaggedRow,
) (fresh bool, reason string, skip bool) {
	if neverOpened(row) {
		return true, "", false
	}
	if !neverOpenedManager(row) {
		return false, "", false
	}
	if t.Chain == nil {
		return false, reasonChainUnreadable, true
	}
	live, err := t.Chain.ChainLive(ctx, row)
	if err != nil {
		return false, reasonChainUnreadable, true
	}
	if live {
		return false, reasonAlreadyLive, true
	}
	return true, "", false
}

// isNotAbsentReason reports whether the reason is one of the two
// "the predicate could not prove the session gone" variants. Both must reach
// the idle-nudge - see the comment inside classifySkip.
func isNotAbsentReason(reason string) bool {
	return reason == reasonNotAbsent || reason == reasonNotAbsentDead
}

// classifySkip turns a not-absent skip into a nudge when this process holds the
// row's child idle. The park gate still applies: a parked row is not nudged.
func (t *FlaggedTick) classifySkip(
	ctx context.Context, row FlaggedRow, reason string, now time.Time, readOnly bool,
) (string, rowAction) {
	if readOnly {
		// A read-only caller never nudges: report the skip reason it would have.
		return reason, rowSkipped
	}
	// BOTH not-absent reasons must reach the idle-nudge. reasonNotAbsentDead is
	// the same condition reported truthfully - the predicate could not prove the
	// session absent, and the ledger says the session ended - and a session that
	// finished its turn but is still held idle is EXACTLY what the nudge exists
	// for. Gating on reasonNotAbsent alone silently disabled the nudge for every
	// terminal-status session, which is the whole population it was built for: a
	// finished turn writes a terminal ledger status, so those rows would skip
	// without a nudge and stay dark until a restart. Caught in review 2026-11-19.
	if !isNotAbsentReason(reason) || !t.idleNudgeDue(ctx, row, now) {
		return reason, rowSkipped
	}
	// Parked.Hold mutates the persisted park state, so a read-only caller skips it:
	// the row is reported by its classify reason, not `parked-until`.
	if !readOnly && t.Parked != nil {
		if parkReason, held := t.Parked.Hold(ctx, row); held {
			return parkReason, rowSkipped
		}
	}
	return "", rowNudge
}

// nudgeRow sends the row's work turn to its idle child and records the outcome.
func (t *FlaggedTick) nudgeRow(
	ctx context.Context, row FlaggedRow, now time.Time, result *FlaggedTickResult,
) {
	if err := t.Idle.Nudge(ctx, row); err != nil {
		result.Refused = append(result.Refused, row.Key()+": nudge failed: "+err.Error())
		return
	}
	t.rememberNudged(row.SessionID, now)
	// A nudge is also the turn a released park earned, so the gate commits the
	// movement here as it does for a reopen. Without it the old baseline stays and
	// an unchanged park reads as moved on every later tick.
	if t.Parked != nil {
		t.Parked.Opened(ctx, row)
	}
	// A nudge is the same kind of fresh turn as a resume, so it clears the clock
	// for the same reason: the row must be judged on what the nudged turn does,
	// not on the clock it carried into it.
	t.progressStallFor(ctx).Reset(row.Key())
	result.Nudged = append(result.Nudged, row.Key())
}

// countProvenance tallies the considered rows by provenance class. A row whose
// source computed no class is skipped rather than guessed at.
func countProvenance(result *FlaggedTickResult, rows []FlaggedRow) {
	for _, row := range rows {
		if row.Provenance == "" {
			continue
		}
		if result.ProvenanceCounts == nil {
			result.ProvenanceCounts = map[Provenance]int{}
		}
		result.ProvenanceCounts[row.Provenance]++
	}
}

// tickFromRows is the decision pass, separated from the read so the running loop
// can feed it a cached row set.
// gateRow is the ONE per-row decision tickFromRows and Openable both run, so the
// endpoint cannot report a verdict the tick would not act on. It returns the
// reason, the action, and the halt token a caps refusal sets for later rows.
//
// budgetUsed is the caller's running count of opens+nudges; the tick passes
// len(pending)+len(result.Nudged), the endpoint its own counter.
func (t *FlaggedTick) gateRow(
	ctx context.Context,
	row FlaggedRow,
	recent map[string]time.Time,
	dead map[string]struct{},
	childLive map[string]bool,
	childErr error,
	now time.Time,
	halted string,
	budgetUsed int,
	readOnly bool,
	taskLive taskSessionLiveness,
	capsCheck capsCheckFunc,
) (reason string, action rowAction, halt string, retryNotLanded bool) {
	if halted != "" {
		return halted, rowRefused, "", false
	}
	if budgetUsed >= maxRowsPerTick {
		return reasonRowBudget, rowRefused, "", false
	}
	r, act, retry := t.classify(ctx, row, recent, dead, childLive, childErr, now, readOnly, taskLive)
	if act != rowEligible {
		return r, act, "", retry
	}
	// The resume cap runs before the spawn caps: a churning row must not consume a
	// slot it will not use. It is a skip, not a refusal, so the row keeps its place
	// and a `# Progress` write clears it on the next tick.
	if reason, held := t.resumeChurnHold(ctx, row); held {
		return reason, rowSkipped, "", retry
	}
	if t.Caps != nil {
		if err := capsCheck(ctx, row.CapMode(), row.OperatorNamed()); err != nil {
			return reasonCapsRefused + ": " + err.Error(), rowRefused, reasonUnconsidered, retry
		}
	}
	return "", rowEligible, "", retry
}

func (t *FlaggedTick) tickFromRows(
	ctx context.Context, rows []FlaggedRow,
) FlaggedTickResult {
	return t.tickFromRowsWith(ctx, FlaggedRowSnapshot{Rows: rows}, true)
}

// tickFromRowsWith is tickFromRows with the publish decision made explicit. The
// caller that serves a set read by a PREVIOUS process passes publishStates=false:
// the decision pass still runs, but the classification is not stored for the read
// endpoint, because no read in this process produced it. A bool threaded through
// the call, rather than a field, keeps the abstention local to the one tick that
// abstains — a shared flag would leak into every concurrent caller.
func (t *FlaggedTick) tickFromRowsWith(
	ctx context.Context, snap FlaggedRowSnapshot, publishStates bool,
) FlaggedTickResult {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	// One closer read per path for the whole tick: the parked gate and the row
	// state pass both ask for the same row's session event tail.
	t.closerMu.Lock()
	t.closerMemo = map[string]string{}
	t.closerMu.Unlock()
	defer func() {
		t.closerMu.Lock()
		t.closerMemo = nil
		t.closerMu.Unlock()
	}()
	// The auto-close runs FIRST: a held or beyond-floor deferred row is not in the
	// reopen decision's set, so nothing below would ever close its live session.
	// It reads its own candidate set and writes its own lines.
	t.closeHeldAndDeferredWith(ctx, snap)
	var result FlaggedTickResult
	ordered := orderFlaggedRows(snap.Rows)
	result.Considered = len(ordered)
	// Counted before any gate: the three states are a property of the row set, and a
	// reader must be able to tell an operator-set row (opened, no marker of its own)
	// from an agent-set or unattributed one (refused) in the same line.
	countProvenance(&result, ordered)
	result.RowsSource = t.RowsSource
	result.Family = t.familyLabel()
	// One ledger read serves the recently-spawned guard, the resume-delay
	// measurement and the `live_count_source=` diagnostic: two reads of the same
	// store in one tick could disagree, the measurement would describe a fleet
	// state the decision never saw, and the census's own ledger read was the
	// expensive half of that diagnostic.
	ledger, ledgerOK := t.ledgerRowsOK(ctx)
	// Named once per tick, before any refusal: a `caps refused` row is
	// undiagnosable without it.
	if reporter, ok := t.Caps.(liveCountSourceWithLedgerReporter); ok {
		result.LiveCountSource = reporter.LiveCountSourceWithLedger(ctx, ledgerOK)
	} else if reporter, ok := t.Caps.(liveCountSourceReporter); ok {
		result.LiveCountSource = reporter.LiveCountSource(ctx)
	}
	recent := recentlySpawned(ledger)
	// The child table answers when the ledger cannot, so a controller outage does
	// not empty the double-open guard. One List serves both the spawn-time merge
	// and the liveness map below — the tick previously listed the store twice.
	childLive, childErr := t.childTable(ctx, recent)
	t.mergeOpened(recent)
	ended := endedAtBySession(ledger)
	// Which sessions the ledger says are over. A terminal status alone does not
	// admit a row — `childLive` must also prove the process gone. See decision().
	dead := endedSessions(ledger)
	// One registry read per tick, for the same reason: it decides whether a
	// no-session row's spawn is still live, which is what lets the
	// recently-spawned guard end instead of holding the row for its full window.
	taskLive := t.taskSessionLiveness(ctx)
	now := t.now()
	// The read-only Openable route serves THIS tick's row set, so a board poll
	// costs no vault read and is never staler than one tick. Publishing before
	// the decision pass is deliberate: the route reports the rows the tick was
	// handed, and its own per-row gate decides what it would do with them.
	t.publishOpenableRows(snap.Rows, now)
	// halted is the fleet-level refusal that ended this tick's opening pass. It
	// is a reason string, not a bool, because the rows it leaves behind are still
	// recorded — as unconsidered — so the buckets add up to Considered.
	halted := ""
	// pending is the batch the tick has decided to open. Every gate above has
	// already run; nothing is added after a cap or rate refusal. The batch is
	// opened in one OpenTick call so the tick cannot route a row differently from
	// POST /api/1.0/open.
	var pending []FlaggedRow
	var pendingRetry []bool
	// One census per (mode, operatorNamed) for the whole row loop, not one per
	// eligible row.
	capsCheck := newCapsCheckMemo(t.Caps).check
	// gates records what this pass decided per row, so the read-only route can
	// answer without running gateRow a second time.
	gates := make(map[string]openableGate, len(ordered))
	for _, row := range ordered {
		// A body whose budget expired must not keep deciding on a dead context:
		// the rows it did not reach are named for the expiry, never as a caps or
		// daemon refusal the expired context would fabricate.
		if ctx.Err() != nil {
			halted = reasonUnconsidered
			result.Refused = append(result.Refused, row.Key()+": "+reasonBodyBudgetExpired)
			continue
		}
		reason, action, halt, retryNotLanded := t.gateRow(
			ctx, row, recent, dead, childLive, childErr, now, halted,
			len(pending)+len(result.Nudged), false, taskLive, capsCheck,
		)
		if halt != "" {
			halted = halt
		}
		gate := openableGate{Reason: reason, Action: action, Halt: halt}
		if action != rowEligible {
			gate.WaitingOn = t.waitingOn(ctx, row, reason, recent, now)
		}
		gates[row.Key()] = gate
		switch action {
		case rowSkipped:
			result.Skipped = append(result.Skipped, row.Key()+": "+reason)
			// Remember WHEN this row was last held back, so a later open can tell
			// "it could continue at its stop" from "it only became able later".
			t.rememberSkipped(row, now)
			continue
		case rowRefused:
			result.Refused = append(result.Refused, row.Key()+": "+reason)
			continue
		case rowNudge:
			t.nudgeRow(ctx, row, now, &result)
			continue
		}
		// The start slot is reserved exactly once per row, by whichever opener runs.
		// With an executor wired, the executor reserves it; on the legacy path (no
		// executor) nothing else reserves, so the tick keeps doing it and halts on a
		// rate refusal.
		if t.Open == nil {
			if err := t.Caps.ReserveStart(ctx); err != nil {
				halted = reasonUnconsidered
				reason := reasonRateRefused
				if ctx.Err() != nil {
					reason = reasonBodyBudgetExpired
				}
				result.Refused = append(result.Refused, row.Key()+": "+reason+": "+err.Error())
				continue
			}
		}
		pending = append(pending, row)
		pendingRetry = append(pendingRetry, retryNotLanded)
	}
	if ctx.Err() != nil {
		// The budget expired before the batch could open: name the expiry on each
		// admitted row instead of handing a dead context to the executor, where it
		// would read as a daemon-unreadable refusal.
		for _, row := range pending {
			result.Refused = append(result.Refused, row.Key()+": "+reasonBodyBudgetExpired)
		}
	} else {
		// The carried page is used only while the served row set is within the
		// served-set bound: a persisted set or a stale read after predicate failures
		// is older than that, and its page must be read fresh so a page change since
		// the read still reaches the open refusals.
		pageFresh := !snap.ReadAt.IsZero() &&
			now.Sub(snap.ReadAt) <= servedSetMaxAge(t.intervalOrDefault())
		// Before the verdicts are published: a row dropped here is neither eligible
		// nor in flight.
		pending, pendingRetry = t.confirmWanted(ctx, pending, pendingRetry, gates, &result)
		t.openPending(ctx, pending, pendingRetry, ended, now, pageFresh, &result)
	}
	// Publish the per-row verdicts now that the whole pass has run, so the
	// read-only route answers from them instead of re-running the gate.
	t.publishOpenableGates(gates)
	// LAST, on the finished result, so the state pass cannot report a verdict the
	// tick did not act on. See flagged_row_state.go.
	inFlight := map[string]bool{}
	if ctx.Err() == nil && t.AsyncOpen && t.Open != nil {
		for _, row := range pending {
			inFlight[row.Key()] = true
		}
	}
	t.attachRowStatesWith(ctx, ordered, snap, &result, now, publishStates, inFlight)
	return result
}

// openPending opens the batch the tick admitted, once through OpenTick when an
// executor is wired.
func (t *FlaggedTick) openPending(
	ctx context.Context,
	pending []FlaggedRow,
	retry []bool,
	ended map[string]time.Time,
	now time.Time,
	pageFresh bool,
	result *FlaggedTickResult,
) {
	if len(pending) == 0 {
		return
	}
	// A flagged row that does not carry `running` has it set before it opens, so the
	// flag still starts work and the page says what is true afterwards. The write is
	// best-effort: a failure is logged and the open proceeds.
	for _, row := range pending {
		t.ensureRunning(ctx, row)
	}
	if t.Open == nil {
		t.reopenPending(ctx, pending, retry, ended, now, result)
		return
	}
	// A row the probe names fails its open once WITHOUT reaching the executor: the
	// injected failure replaces the open, so the row is not opened and then
	// reported as failed — it is simply not opened on this attempt. The rest of the
	// batch goes through OpenTick as one call, as before.
	var batch []OpenRow
	var batchIdx []int
	for i, row := range pending {
		if t.openFailOnceDue(row) {
			t.rememberOpenFailedOnce(row.Key())
			t.recordOpenFailure(row, "spawn failed", openFailOnceMessage, result)
			continue
		}
		batch = append(batch, openRowFor(row, pageFresh))
		batchIdx = append(batchIdx, i)
	}
	if len(batch) == 0 {
		return
	}
	if t.AsyncOpen {
		t.asyncOpenWG.Add(1)
		go t.runAsyncOpen(ctx, batch, batchIdx, pending, retry, ended, now)
		return
	}
	verdicts := t.Open.OpenTick(ctx, batch)
	for j, i := range batchIdx {
		row := pending[i]
		if j >= len(verdicts) {
			// The executor stopped early (a cancelled context). The row was
			// admitted but never opened, so it is accounted for, not dropped.
			result.Refused = append(result.Refused, row.Key()+": "+reasonUnconsidered)
			continue
		}
		t.recordOpenVerdict(ctx, row, retry[i], verdicts[j], ended, now, result)
	}
}

// confirmWanted drops every admitted row whose page no longer asks for a session:
// the admitting list is cached, and the operator may have stopped the row since.
// A page that cannot be read is logged and kept, as before the re-read existed.
func (t *FlaggedTick) confirmWanted(
	ctx context.Context,
	pending []FlaggedRow,
	retry []bool,
	gates map[string]openableGate,
	result *FlaggedTickResult,
) ([]FlaggedRow, []bool) {
	if t.WantedRows == nil {
		return pending, retry
	}
	rows := make([]FlaggedRow, 0, len(pending))
	kept := make([]bool, 0, len(pending))
	dropped := make([]bool, len(pending))
	for i, row := range pending {
		if ctx.Err() != nil {
			break
		}
		wanted, err := t.WantedRows.ConfirmWanted(ctx, row)
		if err != nil {
			t.logf("flagged-tick: confirm wanted failed row=%s: %v", row.Key(), err)
		} else if !wanted {
			result.Skipped = append(result.Skipped, row.Key()+": "+reasonPageChanged)
			gates[row.Key()] = openableGate{Reason: reasonPageChanged, Action: rowSkipped}
			dropped[i] = true
			continue
		}
		rows = append(rows, row)
		kept = append(kept, retry[i])
	}
	if ctx.Err() != nil {
		// The budget expired during the re-reads: name it on each row still admitted
		// and open none on a page nobody re-read.
		for i, row := range pending {
			if !dropped[i] {
				result.Refused = append(result.Refused, row.Key()+": "+reasonBodyBudgetExpired)
			}
		}
		return nil, nil
	}
	return rows, kept
}

// ensureRunning sets `running: true` on an operator-flagged row that lacks it.
//
// Only an operator-named row is written: an agent-set or unrecorded flag is
// refused before the open batch, and an unflagged row is never here unless it
// already carries `running`. Best-effort — a failure is logged and the open
// proceeds.
//
// ⚠️ An explicit `running: false` is NOT skipped. Both stand-down writers set
// that value (`scripts/task-standdown.py`, `scripts/goal-standdown.py`), so
// reading it as "leave alone" made a stopped flagged row permanently
// unreopenable: the one form Stop writes was the one form this reader ignored.
// The operator's flag is the durable statement of intent, and it outlives the
// stop click — the holds that outlast a Stop are `status: hold` and a future
// `defer_date`, both applied by `decision`'s later rungs.
// runAsyncOpen runs the admitted open batch on a background goroutine and
// records its verdicts when it finishes.
//
// The spawn runs on context.WithoutCancel with a bound of two tick intervals, so
// a cancelled tick body does not abort a spawn already handed to the executor;
// the tick that admitted the rows does not wait for it. Recording is serialized
// with the tick body through stateMu, and the outcome is logged on its own
// `flagged-tick opened=` line.
func (t *FlaggedTick) runAsyncOpen(
	ctx context.Context,
	batch []OpenRow,
	batchIdx []int,
	pending []FlaggedRow,
	retry []bool,
	ended map[string]time.Time,
	now time.Time,
) {
	defer t.asyncOpenWG.Done()
	defer func() {
		if rec := recover(); rec != nil {
			t.logf("flagged-tick async-open panic: %v", rec)
		}
	}()
	timeout := 2 * t.intervalOrDefault()
	if timeout < time.Minute {
		timeout = time.Minute
	}
	asyncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	verdicts := t.Open.OpenTick(asyncCtx, batch)
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	var asyncResult FlaggedTickResult
	asyncResult.Family = t.familyLabel()
	asyncResult.Considered = len(pending)
	for j, i := range batchIdx {
		if j >= len(verdicts) {
			asyncResult.Refused = append(
				asyncResult.Refused, pending[i].Key()+": "+reasonUnconsidered,
			)
			continue
		}
		t.recordOpenVerdict(asyncCtx, pending[i], retry[i], verdicts[j], ended, now, &asyncResult)
	}
	t.logf("%s", asyncResult.Line())
	if detail := asyncResult.Detail(); detail != "" {
		t.logf("%s", detail)
	}
}

func (t *FlaggedTick) ensureRunning(ctx context.Context, row FlaggedRow) {
	if row.Running || t.Running == nil || !row.OperatorNamed() {
		return
	}
	if err := t.Running.SetRunning(ctx, row.Kind, row.Vault, row.Name); err != nil {
		t.logf("flagged-tick: set running failed row=%s: %v", row.Key(), err)
	}
}

// recordOpenVerdict folds one open verdict into the tick's three buckets.
//
// A jump or live verdict is the decision's "already reachable" answer; on the
// tick path the executor never activates a pane, so it is a skip under the
// existing already-live reason. A refusal keeps its reason token so the summary
// line's refused_by_reason= counts it under the same token the open log names.
func (t *FlaggedTick) recordOpenVerdict(
	ctx context.Context,
	row FlaggedRow,
	retryNotLanded bool,
	verdict OpenVerdict,
	ended map[string]time.Time,
	now time.Time,
	result *FlaggedTickResult,
) {
	// A tab that opened but whose start command never landed is NOT opened: its
	// first turn did not run, so the row is a failure the tick records (broken),
	// never "opened". This is the live tick path — `reopenThroughDecision` is the
	// no-executor fallback and carries the same guard.
	if verdict.StartFailed {
		t.recordOpenFailure(row, verdict.Reason, verdict.Message, result)
		return
	}
	switch verdict.Branch {
	case OpenBranchResume, OpenBranchCreate:
		t.commitOpened(ctx, row, retryNotLanded, now)
		result.Opened = append(result.Opened, row.Key())
		if verdict.Bind != nil {
			result.Binds = append(result.Binds, fmt.Sprintf(
				"%s=%s:%s", row.Key(), verdict.Bind.Action, verdict.Bind.SessionID,
			))
		}
		t.recordResumeDelay(result, row, ended, now)
	case OpenBranchJump, OpenBranchLive, OpenBranchYours:
		result.Skipped = append(result.Skipped, row.Key()+": "+reasonAlreadyLive)
		t.rememberSkipped(row, now)
	case OpenBranchRefused:
		t.recordOpenFailure(row, verdict.Reason, verdict.Message, result)
	default:
		t.recordOpenFailure(row, "spawn failed", "open returned branch "+verdict.Branch, result)
	}
}

// reopenPending is the per-row fallback for a tick with no Open executor.
func (t *FlaggedTick) reopenPending(
	ctx context.Context,
	pending []FlaggedRow,
	retry []bool,
	ended map[string]time.Time,
	now time.Time,
	result *FlaggedTickResult,
) {
	for i, row := range pending {
		if t.openFailOnceDue(row) {
			t.rememberOpenFailedOnce(row.Key())
			t.recordOpenFailure(row, "spawn failed", openFailOnceMessage, result)
			continue
		}
		if err := t.Reopener.Reopen(ctx, row); err != nil {
			t.recordOpenFailure(row, "spawn failed", err.Error(), result)
			continue
		}
		t.commitOpened(ctx, row, retry[i], now)
		result.Opened = append(result.Opened, row.Key())
		t.recordResumeDelay(result, row, ended, now)
	}
}

// commitOpened records a successful open: the retry (only now that the spawn
// succeeded), the in-process open time, and the park baseline. Extracted from
// tickFromRows so its branch count stays under the cognitive-complexity gate.
func (t *FlaggedTick) commitOpened(
	ctx context.Context,
	row FlaggedRow,
	retryNotLanded bool,
	now time.Time,
) {
	if retryNotLanded {
		t.rememberSpawnNotLanded(row)
	}
	// The open succeeded, so any transient-failure count this row carried is
	// spent: the next failure starts a fresh episode instead of inheriting an
	// old count and landing in the broken count early.
	t.clearOpenRetry(row.Key())
	if neverOpened(row) || neverOpenedManager(row) {
		t.rememberOpened(row, now)
	}
	// The reopen succeeded, so the park gate may commit the baseline a movement
	// produced. Only here and in nudgeRow is it committed — a row refused by caps or
	// rate above never reaches here and keeps its old fingerprint, so it retries.
	if t.Parked != nil {
		t.Parked.Opened(ctx, row)
	}
	// A resume gives the row a fresh turn, so it also gets a fresh stall window.
	// Without this the clock the row inherited across the resume keeps running and
	// fires the moment the new session stops being live — the re-stall the resume
	// was meant to cure. Clearing here (and not in the gate) keeps the two facts
	// together: the tick only clears what the tick itself opened.
	t.progressStallFor(ctx).Reset(row.Key())
	// Count this resume against the churn cap. The fingerprint is read from the row
	// as the tick sees it, so a `# Progress` write that landed since the last resume
	// restarts the count here rather than at the next gate.
	t.recordResume(ctx, row, now)
}

// recordResumeDelay records one row this tick just opened into exactly one of
// the two delay populations.
//
// A row the tick never held back is measured from the ledger's own `ended_at` —
// the instant the turn that produced the stop closed — and goes to
// ResumeDelays. A row it DID hold back goes to ResumeDelaysWaited instead,
// measured from that last skip; see the branch below for why the two differ.
//
// A row with no ended_at — never stopped, or a spawn row whose turn never closed
// — is omitted rather than recorded as zero: a zero would read as an instant
// resume, which is the one reading this measurement exists to distinguish. A
// future ended_at is skipped for the same reason, since clock skew would
// otherwise print a negative delay.
func (t *FlaggedTick) recordResumeDelay(
	result *FlaggedTickResult,
	row FlaggedRow,
	ended map[string]time.Time,
	now time.Time,
) {
	at, ok := ended[row.SessionID]
	if !ok || at.After(now) {
		return
	}
	// The tick held this row back at least once after its stop, so it did NOT
	// become able at the stop — it became able somewhere between that last skip
	// and this open. Measuring from `ended_at` would count the whole idle wait as
	// resume latency, which is what made the p90 unreadable against the two-minute bar: measured
	// 2026-11-18, the all-rows p90 was 16.1 min against a could-continue p90 of
	// 16.2 min, with single rows reaching 21 h. Reporting it from the skip bounds
	// the real delay to one tick and keeps it out of the could-continue population.
	if skipped, had := t.skippedAt(row.SessionID); had && skipped.After(at) && !skipped.After(now) {
		result.ResumeDelaysWaited = append(result.ResumeDelaysWaited,
			row.Key()+"="+now.Sub(skipped).Round(time.Second).String())
		return
	}
	// The row stopped before this process existed, so the wait includes the
	// restart. Reporting it as could-continue would count the restart's own
	// duration — and, on a long outage, the whole idle time — as resume latency.
	if !t.ProcessStart.IsZero() && at.Before(t.ProcessStart) {
		result.ResumeDelaysRestart = append(result.ResumeDelaysRestart,
			row.Key()+"="+now.Sub(at).Round(time.Second).String())
		return
	}
	result.ResumeDelays = append(result.ResumeDelays,
		row.Key()+"="+now.Sub(at).Round(time.Second).String())
}

func (t *FlaggedTick) now() time.Time {
	if t.Now == nil {
		return time.Now()
	}
	return t.Now.Now().Time()
}

// decision answers whether a row is opened this tick.
//
// Order matters. Provenance is checked before liveness so an agent-set flag is
// reported as REFUSED rather than skipped — the two are different operator
// questions, and collapsing them would hide a provenance defect behind a
// perfectly healthy LIVE row.
func decision(
	row FlaggedRow,
	recent map[string]time.Time,
	verdict livenessVerdict,
	now time.Time,
	fresh bool,
	retryNotLanded bool,
	admitStaleSpawn bool,
	sleepUntil *time.Time,
	actualMode RowMode,
) (reason string, refused bool, skipped bool) {
	if len(row.Refused) > 0 {
		return row.Refused[0], true, false
	}
	if len(row.BlockedBy) > 0 {
		return reasonBlocked, false, true
	}
	// There is deliberately NO `running: false` rung. A Stop is not a hold on this
	// path: both stop writers set `running: false` and leave the flag alone, so the
	// flag still says the row should be alive and `ensureRunning` re-marks it before
	// the open. The holds that outrank the flag are `status: hold` (excluded by
	// `reportable` before this function) and a future `defer_date` (the `held` rung
	// below).
	//
	// The rung that used to sit here returned `reasonStopped` for every
	// `RunningSet && !Running` row, which could only ever be an operator-flagged
	// row: an unflagged or agent-set-flagged row carrying `running: false` is
	// already refused at the rung above, because the source applies `refusalsFor`
	// whenever the row is not running. So the rung held exactly the rows it was
	// meant to reopen — measured 2026-12-13, a stopped flagged row never came back.
	// A future `.sleeping` instant is the next rung, exactly as `Park` orders it:
	// sleeping, then defer. A past instant falls through and the row is opened,
	// which is what "a wait whose date has passed is not a wait" means.
	if sleepUntil != nil && now.Before(*sleepUntil) {
		return reasonSleeping, false, true
	}
	// The approval and defer states outrank liveness: a `todo` row is carded, never
	// opened, and a future-`defer_date` row is deliberately parked. Both are reported
	// by `reportable` so the census can name them.
	if reason := heldStateReason(row); reason != "" {
		return reason, false, true
	}
	// Eligible: ABSENT (a session that died — resume it) or never opened (no
	// session at all — open it fresh, see neverOpened). Operator ruling
	// 2026-11-15: flagged rows open automatically; before this, a flagged row that
	// had never had a session was skipped on every tick, because only ABSENT was
	// admitted and such a row reads `none`.
	//
	// The wanted-state half is `DecideReconcile`, the same function the reconcile
	// endpoint runs for the row the operator toggled. An operator-flagged row
	// wants running (the tick re-marks `running: true` before the open), so the
	// tick's eligibility is the page's wanted state plus the flag.
	//
	// ⚠️ This used to skip only LIVE, which made `none` and `UNKNOWN` eligible
	// too — a row the predicate could not classify would have been opened, and a
	// row already running would have been opened a second time. The spec says
	// "for each ABSENT row"; anything the predicate could not prove absent is
	// left alone. `none` is what `--no-liveness` reports for every row, so the
	// permissive form would have reopened the entire fleet.
	switch DecideReconcile(reconcileFactsForDecision(row, verdict, fresh, actualMode)) {
	case ReconcileOpen:
		// eligible below
	case ReconcileSwitch:
		// A live session whose actual mode differs from the page's wanted mode:
		// the tick performs the switch through the same restart guards the
		// reconcile nudge uses, so a dropped or busy-refused nudge lands here.
		return reasonModeSwitch, false, true
	default:
		if reason, skip := skipNotAbsent(verdict); skip {
			return reason, false, true
		}
		return reasonStopped, false, true
	}
	if row.Branch == "jump" {
		return reasonAlreadyLive, false, true
	}
	key := row.SessionID
	if fresh {
		key = labelKey(row.Name)
	}
	if !retryNotLanded && !admitStaleSpawn {
		if at, ok := recent[key]; ok && now.Sub(at) < recentlySpawnedWindow {
			return reasonRecentlySpawned, false, true
		}
		// A row RE-CREATED for a missing transcript still carries its old session
		// id, so `key` misses it; the fresh spawn filed its ledger row under the
		// label. Check the label too, or such a row whose worker never re-stamps
		// the page is re-created again on every tick.
		if at, ok := recent[labelKey(row.Name)]; ok && now.Sub(at) < recentlySpawnedWindow {
			return reasonRecentlySpawned, false, true
		}
	}
	return "", false, false
}

// switchModeRow performs one mode switch through the restart primitive — the
// same guarded kill+resume the reconcile nudge uses — so a switch whose nudge
// was dropped, or was refused busy-target while the session was mid-turn, lands
// on a later tick. A refusal is logged and retried on the next tick by the same
// decision; nothing is retried inside one tick.
//
// The page is re-read before the switch when WantedRows carries the optional
// WantedModeConfirmer half, because the decision that chose the switch came
// from vault-api's cached list row: a mode the operator just changed from the
// board still reads as the old mode in the list, and switching on it would undo
// the operator's switch. The page's wanted mode is what the switch targets, and
// a page that no longer wants a switch is skipped as page-changed.
func (t *FlaggedTick) switchModeRow(ctx context.Context, row FlaggedRow, actualMode RowMode) string {
	wantedMode := row.Mode
	if confirmer, ok := t.WantedRows.(WantedModeConfirmer); ok {
		pageMode, switchWanted, err := confirmer.ConfirmWantedMode(ctx, row, actualMode)
		if err != nil {
			t.logModeSwitch(row, row.Mode, actualMode, "refused:page-unreadable", err.Error())
			return reasonModeSwitchRefused + ":page-unreadable"
		}
		if !switchWanted {
			t.logModeSwitch(row, string(pageMode), actualMode, "skipped:"+reasonPageChanged, "")
			return reasonPageChanged
		}
		wantedMode = string(pageMode)
	}
	result, detail := switchSessionMode(ctx, t.Restarter, row.Kind, row.Name, row.SessionID, wantedMode)
	t.logModeSwitch(row, wantedMode, actualMode, result, detail)
	if strings.HasPrefix(result, "refused:") {
		return reasonModeSwitchRefused + ":" + strings.TrimPrefix(result, "refused:")
	}
	return reasonModeSwitch
}

// logModeSwitch writes the one mode-switch line for a row: the wanted mode, the
// session's measured actual mode and the result — switched, refused or skipped —
// so a switch-back is visible in the daemon log rather than silent.
func (t *FlaggedTick) logModeSwitch(
	row FlaggedRow, wantedMode string, actualMode RowMode, result, detail string,
) {
	t.logf(
		"flagged-tick mode-switch vault=%s kind=%s name=%s session=%s mode=%s actual_mode=%s result=%s detail=%q",
		row.Vault, row.Kind, strconvQuote(row.Name), row.SessionID, wantedMode, actualMode,
		result, truncateRunes(detail, maxAutoCloseLogDetail),
	)
}

// reconcileFactsForDecision projects one tick row onto the shared reconcile
// decision's facts.
//
// Every row reaching this point is in the tick's eligible set, which IS the
// wanted state: a flagged row wants running (the tick re-marks `running: true`
// before the open), and a row the `running` union carried says `running: true`.
// The decision's liveness half then decides open vs leave alone. `fresh` (a
// never-opened row proven to have no session) is an absent actual state.
func reconcileFactsForDecision(
	row FlaggedRow, verdict livenessVerdict, fresh bool, actualMode RowMode,
) ReconcileFacts {
	actual := RowActualUnknown
	switch {
	case fresh || row.Liveness == "ABSENT" || verdict == livenessAbsent:
		// `row.Liveness == "ABSENT"` is the source's own proof of absence and
		// outranks the tick's local classification, exactly as it did before the
		// decision moved into DecideReconcile.
		actual = RowActualAbsent
	case verdict == livenessLive:
		actual = RowActualLive
	}
	return ReconcileFacts{
		Running:        true,
		RunningSet:     true,
		Actual:         actual,
		HoldOrDeferred: row.Deferred,
		Mode:           row.Mode,
		ActualMode:     actualMode,
	}
}

// orderFlaggedRows puts Direct (`role: human`) rows first.
//
// The operator ruling of 2026-11-07 is explicit about the order, and it is not
// cosmetic: under the row budget the ordering decides which rows are opened at
// all, so an agent row that sorted first would displace a Direct one every tick.
//
// ⚠️ This re-sort is required, not incidental. The predicate already sorts by
// `kind` with topics and goals ahead of tasks, so preserving its order would let
// a manager row jump ahead of a human one. The sort is stable so rows within a
// role keep the predicate's own order.
func orderFlaggedRows(rows []FlaggedRow) []FlaggedRow {
	out := make([]FlaggedRow, len(rows))
	copy(out, rows)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Role == "human" && out[j].Role != "human"
	})
	return out
}
