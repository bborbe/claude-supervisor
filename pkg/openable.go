// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"reflect"
	"time"

	"github.com/bborbe/errors"
)

// Openable decision values.
const (
	OpenableDecisionOpen = "open"
	OpenableDecisionHeld = "held"
)

// OpenableEntry is one candidate row's verdict from the flagged tick's own
// decision.
//
// It is the read shape of GET /api/1.0/openable: the endpoint reports what the
// tick would act on this cycle, using the tick's own reason tokens, so a manager
// reads one deterministic verdict instead of re-deriving it from the vault and
// the wrapper log.
// ReasonForeignVault is the token a tick reports for a row of a vault family it
// does not serve. A consolidated daemon runs one tick per family, so each tick
// sees the other families' rows as foreign; the merged endpoint drops them,
// because the owning tick reports the same row.
const ReasonForeignVault = "foreign-vault"

type OpenableEntry struct {
	Vault     string `json:"vault"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	// Decision is "open" when the tick would open the row this cycle, "held"
	// otherwise.
	Decision string `json:"decision"`
	// Reason is the tick's own skip/refusal token (empty for an open row).
	Reason string `json:"reason"`
	Phase  string `json:"phase"`
	// FlagSetBy is the page's raw `flag_set_by`.
	FlagSetBy string `json:"flag_set_by"`
	// WaitingOn says what a held row waits on. Omitted when the row is open or
	// when the tick knows nothing beyond the reason token.
	WaitingOn *OpenableWaitingOn `json:"waiting_on,omitempty"`
	// DeadPark marks an `in_progress` row whose `defer_date` has already passed.
	// The tick still opens it — that IS the drive action — so this is a NAME for
	// the census, not a hold; `decision` stays "open".
	DeadPark bool `json:"dead_park,omitempty"`
}

// Openable answers, for every row the tick would consider this cycle, whether it
// would open the row and — when held — the tick's own reason token.
//
// It is read-only: it assembles exactly the inputs tickFromRows does and runs the
// same gateRow the tick runs (classify → budget → caps-with-halt → park), returning
// the verdict instead of opening anything. The tick and this endpoint therefore
// share ONE decision function.
//
// Residual divergence, documented not hidden: a read never nudges, so it cannot
// predict the nudges that consume the tick's row budget. After a cycle with nudges
// the endpoint's budget counter is lower than the tick's, and it can report `open`
// for a row the tick would refuse with `row budget`. Every other gate is shared.
func (t *FlaggedTick) Openable(ctx context.Context) ([]OpenableEntry, error) {
	if cached, ok := t.cachedOpenableEntries(); ok {
		return cached, nil
	}
	out, err := t.computeOpenable(ctx)
	if err != nil {
		return nil, err
	}
	t.storeOpenableEntries(out)
	return out, nil
}

// computeOpenable runs the read-only verdict pass. It is expensive — a ledger
// read, two liveness probes and gateRow's per-row page read — so Openable serves
// the tick-refreshed cache instead of calling it per request.
func (t *FlaggedTick) computeOpenable(ctx context.Context) ([]OpenableEntry, error) {
	// The tick already decided every row this cycle; rebuilding the answer from
	// those verdicts is what makes a board poll cheap.
	if entries, ok := t.entriesFromPublishedGates(); ok {
		return entries, nil
	}
	rows, err := t.openableRowsCached(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read flagged rows failed")
	}
	// Same input assembly as tickFromRows, in the same order, so the verdict is
	// the tick's and not a second reading of the fleet.
	ledger := t.openableLedgerRows(ctx)
	recent := recentlySpawned(ledger)
	t.mergeChildSpawnTimes(ctx, recent)
	t.mergeOpened(recent)
	dead := endedSessions(ledger)
	childLive, childErr := t.childLiveness(ctx)
	taskLive := t.taskSessionLiveness(ctx)
	now := t.now()
	ordered := orderFlaggedRows(rows)
	out := make([]OpenableEntry, 0, len(ordered))
	// The row budget and the worker cap are part of the tick's per-cycle gate,
	// not of classify(). Apply them here READ-ONLY (CheckWorker, never
	// ReserveStart) so the endpoint does not report `open` for a row the tick
	// will refuse this cycle. The rate gate is stateful and can only be checked
	// at open time; a row it refuses is reported `open` here by design.
	openCount := 0
	halted := ""
	// One census per (mode, operatorNamed) for the whole pass, not one per row.
	capsCheck := newCapsCheckMemo(t.Caps).check
	for _, row := range ordered {
		// A client disconnect must stop the per-row census rather than run it to the end.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A row whose OWN page could not be read is reported BY NAME and held, not
		// dropped and not gated: gateRow would re-read the same unreadable page.
		// This is the per-row isolation that keeps one bad page from failing the
		// whole read — the readable rows below still return.
		if row.RowError != "" {
			// The foreign-vault gate runs FIRST, exactly as gateRow's classify does:
			// a row from another family is not this daemon's to report, so it is
			// tagged foreign and the merged handler drops it. Skipping this gate is
			// what would leak one family's unreadable page into every family's
			// /api/1.0/openable payload. Only an OWN-family unreadable row is held
			// as row-unreadable.
			reason := OpenReasonRowUnreadable
			if err := RefuseForeignVault(ctx, t.OwnVault, row.Vault, ""); err != nil {
				reason = ReasonForeignVault
			}
			out = append(out, OpenableEntry{
				Vault:     row.Vault,
				Kind:      row.Kind,
				Name:      row.Name,
				Decision:  OpenableDecisionHeld,
				Reason:    reason,
				FlagSetBy: row.FlagSetBy,
			})
			continue
		}
		// The same gateRow the tick runs: classify, budget, caps-with-halt, park.
		reason, action, halt, _ := t.gateRow(
			ctx, row, recent, dead, childLive, childErr, now, halted, openCount, true, taskLive,
			capsCheck,
		)
		if halt != "" {
			halted = halt
		}
		decision := OpenableDecisionOpen
		if action != rowEligible {
			decision = OpenableDecisionHeld
		} else {
			openCount++
		}
		entry := OpenableEntry{
			Vault:     row.Vault,
			Kind:      row.Kind,
			Name:      row.Name,
			SessionID: row.SessionID,
			Decision:  decision,
			Reason:    reason,
			Phase:     row.Phase,
			FlagSetBy: row.FlagSetBy,
			DeadPark:  row.DeadPark,
		}
		if decision == OpenableDecisionHeld {
			entry.WaitingOn = t.waitingOn(ctx, row, reason, recent, now)
		}
		out = append(out, entry)
	}
	return out, nil
}

// openableRowsCached serves the openable route's row set from the last tick's read.
//
// The tick already reads the whole eligible set once per interval. The route used
// to repeat that read per board request, bounded only by a 5 s TTL — shorter than
// any caller's poll interval, so every poll paid a full vault download (measured
// 2026-12-13: 5.6 s, 7.0 s, 7.2 s, 14.3 s, and one HTTP 500 after 19 s).
//
// publishOpenableRows stores each tick's row set here, so a request serves the
// verdict the tick just computed: no vault read, and never staler than one tick.
// Only a set older than twice the interval — the tick has stopped landing reads —
// falls back to a direct read. That read is slow, but a daemon whose tick is dead
// is already broken and a wrong fast answer would hide it.
//
// The mutex is held across the fallback read on purpose: concurrent requests then
// share one download rather than racing several.
//
// A FAILED fallback read is not cached, because an outage is exactly when a stale
// "nothing to do" answer would mislead.
func (t *FlaggedTick) openableRowsCached(ctx context.Context) ([]FlaggedRow, error) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	now := t.now()
	if !t.openableAt.IsZero() && now.Sub(t.openableAt) < t.openableServeBound() {
		return t.openableRows, nil
	}
	rows, err := t.Source.Rows(ctx)
	if err != nil {
		t.openableRows, t.openableAt = nil, time.Time{}
		return nil, err
	}
	t.openableRows, t.openableAt = rows, now
	return rows, nil
}

// openableServeBound is how old a published row set may be before the route stops
// trusting it: two tick intervals, so one slow or skipped tick still serves the
// last good set and a tick that stopped landing reads does not serve forever.
func (t *FlaggedTick) openableServeBound() time.Duration {
	return 2 * t.intervalOrDefault()
}

// publishOpenableRows records the row set a tick just decided on, so the
// read-only Openable endpoint serves the tick's own result instead of paying a
// full vault read per board poll.
func (t *FlaggedTick) publishOpenableRows(rows []FlaggedRow, at time.Time) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	// Invalidate the computed verdict set only when the row set actually moved.
	// Invalidating on every tick made one request per tick pay the whole gate
	// pass — measured 2026-12-14 as a single 1.97 s call in an otherwise 0.45 s
	// sample, which is what kept SC1 at 18/20 instead of 19/20. A tick that
	// publishes an identical set has decided nothing new, so its verdict stands.
	//
	// The refresh itself is NOT run here: gateRow charges the worker caps, and a
	// second pass inside the tick double-charged them (flagged_tick_test.go
	// "passes the row mode to the caps").
	if !reflect.DeepEqual(t.openableRows, rows) {
		t.openableEntries, t.openableEntriesAt = nil, time.Time{}
	}
	t.openableRows, t.openableAt = rows, at
}

// openableGate is one row's verdict as the tick itself reached it. Published with
// the row set so the route can answer without re-running gateRow.
type openableGate struct {
	Reason    string
	Action    rowAction
	Halt      string
	WaitingOn *OpenableWaitingOn
}

// publishOpenableGates records the verdicts the tick's decision pass produced and
// drops the cached entries, so the next request rebuilds them from these instead
// of re-running the gate.
func (t *FlaggedTick) publishOpenableGates(gates map[string]openableGate) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	t.openableGates, t.openableGatesAt = gates, t.now()
	t.openableEntries, t.openableEntriesAt = nil, time.Time{}
}

// entriesFromPublishedGates builds the route's answer from the tick's own verdicts.
// It reads no ledger, probes no liveness and calls no gate — that is the whole
// point, and it is why the endpoint costs microseconds when the tick has run.
func (t *FlaggedTick) entriesFromPublishedGates() ([]OpenableEntry, bool) {
	t.openableMu.Lock()
	rows := t.openableRows
	gates := t.openableGates
	at := t.openableGatesAt
	t.openableMu.Unlock()
	// Same bound the row set and the computed entries obey: a tick that stopped
	// landing reads must not leave the route answering from its last verdict
	// forever. Past the bound the caller falls back to the full pass.
	if len(gates) == 0 || at.IsZero() || t.now().Sub(at) >= t.openableServeBound() {
		return nil, false
	}
	ordered := orderFlaggedRows(rows)
	out := make([]OpenableEntry, 0, len(ordered))
	for _, row := range ordered {
		gate, ok := gates[row.Key()]
		if !ok {
			// A row the tick never gated (it appeared after the decision pass, or
			// its own page could not be read). Fall back rather than invent a verdict.
			return nil, false
		}
		decision := OpenableDecisionOpen
		if gate.Action != rowEligible {
			decision = OpenableDecisionHeld
		}
		out = append(out, OpenableEntry{
			Vault:     row.Vault,
			Kind:      row.Kind,
			Name:      row.Name,
			SessionID: row.SessionID,
			Decision:  decision,
			Reason:    gate.Reason,
			Phase:     row.Phase,
			FlagSetBy: row.FlagSetBy,
			DeadPark:  row.DeadPark,
			WaitingOn: gate.WaitingOn,
		})
	}
	return out, true
}

// cachedOpenableEntries returns the last computed verdict set when it is still
// within the serve bound. The bound is the row set's own: one slow or skipped
// tick must not empty the board.
func (t *FlaggedTick) cachedOpenableEntries() ([]OpenableEntry, bool) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	if t.openableEntries == nil || t.openableEntriesAt.IsZero() {
		return nil, false
	}
	if t.now().Sub(t.openableEntriesAt) >= t.openableServeBound() {
		return nil, false
	}
	return t.openableEntries, true
}

func (t *FlaggedTick) storeOpenableEntries(entries []OpenableEntry) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	t.openableEntries, t.openableEntriesAt = entries, t.now()
}
