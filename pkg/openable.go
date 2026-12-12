// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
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

// openableCacheTTL bounds how stale the openable route's row set may be.
//
// It is deliberately short: the route reports what the tick WOULD do this cycle,
// and a manager reads it to decide whether to open a row itself. Five seconds is
// shorter than any caller's poll interval, so a manager polling in a loop still
// sees each tick's fresh verdict, while five requests inside one second cost one
// download instead of five.
const openableCacheTTL = 5 * time.Second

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

// openableRowsCached serves the openable route's row set from a short-lived cache.
//
// The route runs the tick's whole read per request, so a manager polling it once a
// minute used to download the entire vault once a minute — the same allocation the
// per-tick snapshot removes, arriving on a request path instead. The TTL is
// openableCacheTTL (5 s) and the staleness bound it carries is exactly that: the
// route may report a verdict up to five seconds old, which is shorter than any
// caller's poll interval and far shorter than the tick interval whose verdict it
// echoes.
//
// The mutex is held across the read on purpose. Concurrent requests then share one
// download rather than racing several; the alternative — read outside the lock and
// store after — lets N simultaneous callers each pay for a full read, which is the
// cost this exists to remove.
//
// A FAILED read is not cached: the error is returned to this caller and the next
// request retries immediately, because an outage is exactly when a stale "nothing
// to do" answer would be most misleading.
func (t *FlaggedTick) openableRowsCached(ctx context.Context) ([]FlaggedRow, error) {
	t.openableMu.Lock()
	defer t.openableMu.Unlock()
	now := t.now()
	if !t.openableAt.IsZero() && now.Sub(t.openableAt) < openableCacheTTL {
		return t.openableRows, nil
	}
	rows, err := t.Source.Rows(ctx)
	if err != nil {
		// A failed read is NOT cached: the next request retries immediately, because
		// an outage is exactly when a stale "nothing to do" answer would mislead.
		t.openableRows, t.openableAt = nil, time.Time{}
		return nil, err
	}
	t.openableRows, t.openableAt = rows, now
	return rows, nil
}
