// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "context"

// DeferredAutoCloseFloor is the smallest defer that counts as a wait the
// operator meant, rather than one about to pass.
//
// A wait of 15 minutes or less may stay resident — the rule the tick's own
// 15-minute interval is written in — so only a row deferred further out is
// auto-closed. It is the tick interval, not a measurement: open design point 8
// of the goal left the number unconfirmed, and it is settled here as the same
// bound the rest of the fleet already uses.
const DeferredAutoCloseFloor = DefaultFlaggedTickInterval

// maxAutoCloseLogDetail caps the detail an auto-close log line carries.
const maxAutoCloseLogDetail = 200

// ClosableRow is a task, goal or topic row whose page says its session should
// not be running: it is at `status: hold`, or deferred beyond
// DeferredAutoCloseFloor. It is the input to the tick's auto-close pass.
type ClosableRow struct {
	Kind      string
	Vault     string
	Name      string
	SessionID string
	// Reason is `hold` or `deferred` — why the row is closable.
	Reason string
	// Detail is the status or the defer_date, for the log line.
	Detail string
}

// ClosableRowSource answers the held and beyond-floor deferred rows.
//
// It is a separate interface from FlaggedRowSource because a held row is not in
// the reopen decision's eligible set at all (its status is not `in_progress`),
// and a deferred row is HELD there rather than opened. The close pass reads its
// own candidate set so neither decision has to carry the other's rows.
type ClosableRowSource interface {
	ClosableRows(ctx context.Context) ([]ClosableRow, error)
}

// AutoCloser closes one recorded session through the Stop endpoint's own
// guards, so the auto-close and the operator's Stop cannot disagree about what
// is safe to close.
//
// It returns the StopResult token: `closed`, `stopped`, or `refused:<token>`.
type AutoCloser interface {
	CloseGuarded(ctx context.Context, kind, sessionID string) (result, detail string)
}

// StopAutoCloser is the closer the tick uses for a row the page says should
// stop (`running: false`): the Stop click's own closer, which drops the task
// gate because the page is still in progress, and keeps every other guard.
//
// It is a separate optional interface so an AutoCloser fake that only
// implements CloseGuarded keeps compiling; the daemon's Stopper implements both.
type StopAutoCloser interface {
	CloseStopGuarded(ctx context.Context, kind, sessionID string) (result, detail string)
}

// closeHeldAndDeferred closes the live session of every held or beyond-floor
// deferred row, through the Stop endpoint's own guards.
//
// It is a separate pass from the reopen decision: a held row is not in the
// eligible set at all, and a deferred row is held rather than opened. Both can
// still carry a live session that outlived the stop, and this closes it so the
// row stops holding a fleet slot. `running` is deliberately left set — the row
// reopens when the defer passes or the hold is lifted.
//
// A refused close is not retried inside the pass: the next tick runs the same
// pass and the same guards, which is the retry. Every attempt writes one line.
//
// A session that sets its own defer during its current turn needs no extra
// grace: the busy guard refuses a mid-turn session, and a refused close is
// retried on the next tick, by which point the turn has ended or the session
// has closed itself.
func (t *FlaggedTick) closeHeldAndDeferred(ctx context.Context) {
	t.closeHeldAndDeferredWith(ctx, FlaggedRowSnapshot{})
}

// closeHeldAndDeferredWith is closeHeldAndDeferred against the tick's snapshot.
//
// A snapshot that produced the close set is used as-is, so the pass does not
// re-list every kind; one that did not (a set restored from disk, a fixture
// source) falls back to ClosableRowSource exactly as before.
func (t *FlaggedTick) closeHeldAndDeferredWith(ctx context.Context, snap FlaggedRowSnapshot) {
	if t.AutoClose == nil {
		return
	}
	rows, err := t.closableRows(ctx, snap)
	if err != nil {
		// An unreadable candidate set is not evidence that nothing is closable;
		// it is a failed read, named rather than silently treated as empty.
		t.logf("flagged-tick auto-close read failed: %v", err)
		return
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return
		}
		if RefuseForeignVault(ctx, t.OwnVault, row.Vault, "") != nil {
			continue
		}
		result, detail := t.closeClosableRow(ctx, row)
		t.logf(
			"flagged-tick auto-close vault=%s kind=%s name=%s session=%s reason=%s result=%s detail=%q",
			row.Vault, row.Kind, strconvQuote(row.Name), row.SessionID, row.Reason,
			result, truncateRunes(detail, maxAutoCloseLogDetail),
		)
	}
}

// closeClosableRow closes one closable row's session through the guards its
// reason calls for: a `running: false` row uses the Stop click's closer (the
// page is still in progress), a held or deferred row uses the plain one.
func (t *FlaggedTick) closeClosableRow(ctx context.Context, row ClosableRow) (string, string) {
	if row.Reason == "stopped" {
		if stopCloser, ok := t.AutoClose.(StopAutoCloser); ok {
			return stopCloser.CloseStopGuarded(ctx, row.Kind, row.SessionID)
		}
	}
	return t.AutoClose.CloseGuarded(ctx, row.Kind, row.SessionID)
}

// closableRows answers the close pass's candidate set from the tick's snapshot
// when that snapshot produced one, and from the source otherwise.
//
// The fallback is what a set restored from disk gets — a persisted file carries
// the eligible rows only — and what a fixture source that implements
// ClosableRowSource but no snapshotter gets.
func (t *FlaggedTick) closableRows(
	ctx context.Context, snap FlaggedRowSnapshot,
) ([]ClosableRow, error) {
	if snap.ClosableRead {
		return snap.ClosableRows, snap.ClosableErr
	}
	source, ok := t.Source.(ClosableRowSource)
	if !ok {
		return nil, nil
	}
	return source.ClosableRows(ctx)
}
