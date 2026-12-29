// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"slices"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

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
// not be running: it is at `status: hold`, deferred beyond DeferredAutoCloseFloor,
// stopped, or finished. It is the input to the tick's auto-close pass.
type ClosableRow struct {
	Kind      string
	Vault     string
	Name      string
	SessionID string
	// Reason is `hold`, `deferred`, `stopped` or `finished` — why the row is closable.
	Reason string
	// Detail is the status or the defer_date, for the log line.
	Detail string
}

// closableFinished is the reason of a completed or aborted row. Such a session
// normally ends itself; this is the close for one that did not.
const closableFinished = "finished"

// NotAskedDetached is the log detail of a finished session closed without being asked
// to run its own close first: with no terminal there is nothing to type into.
const NotAskedDetached = "not asked: no terminal shows the session"

// DetachedSessionReader reports which sessions run with no terminal attached.
type DetachedSessionReader interface {
	// Detached returns the session ids held by a dtach server that no terminal
	// shows. An error means the question could not be answered.
	Detached(ctx context.Context) (map[string]bool, error)
}

// DtachDetachedSessions answers DetachedSessionReader from the session registry and
// one process snapshot.
type DtachDetachedSessions struct {
	Registry interface {
		Entries(ctx context.Context) ([]RegistryEntry, error)
	}
	// Processes reads the process table. Nil means ReadDtachSnapshot.
	Processes func(ctx context.Context) (DtachSnapshot, error)
}

// Detached implements DetachedSessionReader.
func (d DtachDetachedSessions) Detached(ctx context.Context) (map[string]bool, error) {
	entries, err := d.Registry.Entries(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read session registry failed")
	}
	read := d.Processes
	if read == nil {
		read = ReadDtachSnapshot
	}
	procs, err := read(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read process table failed")
	}
	detached := map[string]bool{}
	for _, entry := range entries {
		socket := procs.OwnSocketForPID(entry.PID)
		if socket != "" && len(procs.ClientTTYs(socket)) == 0 {
			detached[entry.SessionID] = true
		}
	}
	return detached, nil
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

// The refusal tokens of a `running: false` close the fresh page did not confirm.
const (
	autoCloseRefusedPageChanged    = "refused:page-changed"
	autoCloseRefusedPageUnreadable = "refused:page-unreadable"
)

// StoppedRowConfirmer re-reads one `running: false` row's page right before the
// tick closes its session.
//
// The candidate set comes from vault-api's cached list, so a row the operator
// flagged or started after that read still looks stopped in it. Closing on that
// stale row would end a session the operator just asked for.
type StoppedRowConfirmer interface {
	// ConfirmStopped reports whether the page still asks for this row's session to
	// close. An error means the page could not be read.
	ConfirmStopped(ctx context.Context, row ClosableRow) (bool, error)
}

// WantedRowConfirmer re-reads one admitted row's page right before the tick opens
// its session.
//
// The admitted set comes from vault-api's cached list, so a row the operator just
// unflagged and stopped still looks wanted in it. Opening that stale row would
// write `running: true` over the operator's stop.
type WantedRowConfirmer interface {
	// ConfirmWanted reports whether the page still asks for a session. An error
	// means the page could not be read.
	ConfirmWanted(ctx context.Context, row FlaggedRow) (bool, error)
}

// WantedModeConfirmer re-reads one row's page right before the tick switches
// its session's mode, because the decision that chose the switch came from
// vault-api's cached list row.
//
// The cached row can still carry the old `mode`: a board click the operator just
// made has not reached the list yet, and switching on that stale row would undo
// the operator's switch. A page that already matches the session — or that
// stopped asking for a session — is not switched.
type WantedModeConfirmer interface {
	// ConfirmWantedMode reports whether the fresh page still asks for a mode
	// switch, given the live session's actual mode, and the mode it wants. An
	// error means the page could not be read.
	ConfirmWantedMode(ctx context.Context, row FlaggedRow, actualMode RowMode) (RowMode, bool, error)
}

// VaultCLIStoppedRowConfirmer confirms a stopped or a wanted row from the page
// file itself, through the page read and the decision the reconcile endpoint uses.
type VaultCLIStoppedRowConfirmer struct {
	VaultCLI CommandRunner
	// Now supplies the clock the defer check reads. Nil means wall clock.
	Now libtime.CurrentDateTimeGetter
}

// ConfirmStopped implements StoppedRowConfirmer.
func (c VaultCLIStoppedRowConfirmer) ConfirmStopped(
	ctx context.Context, row ClosableRow,
) (bool, error) {
	page, err := readReconcilePageKeys(ctx, c.VaultCLI, row.Vault, row.Kind, row.Name, reconcileConfirmStoppedKeys)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "confirm stopped %s %q", row.Kind, row.Name)
	}
	if page.SessionID != row.SessionID {
		return false, nil
	}
	return DecideReconcile(ReconcileFacts{
		Running:         page.Running,
		RunningSet:      page.RunningSet,
		OperatorFlagged: page.operatorFlagged(),
		Terminal:        terminalTaskStatus(page.Status),
		Actual:          RowActualLive,
		HoldOrDeferred:  pageHoldOrDeferred(page, c.Now),
	}) == ReconcileClose, nil
}

// ConfirmWanted implements WantedRowConfirmer.
func (c VaultCLIStoppedRowConfirmer) ConfirmWanted(
	ctx context.Context, row FlaggedRow,
) (bool, error) {
	page, err := readReconcilePageKeys(ctx, c.VaultCLI, row.Vault, row.Kind, row.Name, reconcileConfirmWantedKeys)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "confirm wanted %s %q", row.Kind, row.Name)
	}
	return DecideReconcile(ReconcileFacts{
		Running:         page.Running,
		RunningSet:      page.RunningSet,
		OperatorFlagged: page.operatorFlagged(),
		Terminal:        terminalTaskStatus(page.Status),
		Actual:          RowActualAbsent,
		HoldOrDeferred:  pageHoldOrDeferred(page, c.Now),
	}) == ReconcileOpen, nil
}

// ConfirmWantedMode implements WantedModeConfirmer.
func (c VaultCLIStoppedRowConfirmer) ConfirmWantedMode(
	ctx context.Context, row FlaggedRow, actualMode RowMode,
) (RowMode, bool, error) {
	page, err := readReconcilePageKeys(
		ctx, c.VaultCLI, row.Vault, row.Kind, row.Name, reconcileConfirmWantedModeKeys,
	)
	if err != nil {
		return RowModeUnknown, false, errors.Wrapf(ctx, err, "confirm wanted mode %s %q", row.Kind, row.Name)
	}
	action := DecideReconcile(ReconcileFacts{
		Running:         page.Running,
		RunningSet:      page.RunningSet,
		OperatorFlagged: page.operatorFlagged(),
		Terminal:        terminalTaskStatus(page.Status),
		Actual:          RowActualLive,
		HoldOrDeferred:  pageHoldOrDeferred(page, c.Now),
		Mode:            page.Mode,
		ActualMode:      actualMode,
	})
	return RowMode(page.Mode), action == ReconcileSwitch, nil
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
	rows = t.withoutAttachedFinished(ctx, rows)
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return
		}
		if RefuseForeignVault(ctx, t.OwnVault, row.Vault, "") != nil {
			continue
		}
		result, detail := t.closeClosableRow(ctx, row)
		if row.Reason == closableFinished && detail == "" {
			detail = NotAskedDetached
		}
		t.logf(
			"flagged-tick auto-close vault=%s kind=%s name=%s session=%s reason=%s result=%s detail=%q",
			row.Vault, row.Kind, strconvQuote(row.Name), row.SessionID, row.Reason,
			result, truncateRunes(detail, maxAutoCloseLogDetail),
		)
	}
}

// withoutAttachedFinished drops every finished row whose session a terminal shows:
// someone may still be reading it, and closing it is theirs. An unanswerable
// question keeps every finished session.
func (t *FlaggedTick) withoutAttachedFinished(ctx context.Context, rows []ClosableRow) []ClosableRow {
	isFinished := func(row ClosableRow) bool { return row.Reason == closableFinished }
	if t.DetachedSessions == nil || !slices.ContainsFunc(rows, isFinished) {
		return slices.DeleteFunc(slices.Clone(rows), isFinished)
	}
	detached, err := t.DetachedSessions.Detached(ctx)
	if err != nil {
		t.logf("flagged-tick auto-close kept finished sessions: %v", err)
	}
	return slices.DeleteFunc(slices.Clone(rows), func(row ClosableRow) bool {
		return isFinished(row) && !detached[row.SessionID]
	})
}

// closeClosableRow closes one closable row's session through the guards its
// reason calls for: a `running: false` row uses the Stop click's closer (the
// page is still in progress), a held or deferred row uses the plain one. A
// `running: false` row is closed only when its fresh page still says so.
func (t *FlaggedTick) closeClosableRow(ctx context.Context, row ClosableRow) (string, string) {
	if row.Reason != "stopped" {
		return t.AutoClose.CloseGuarded(ctx, row.Kind, row.SessionID)
	}
	if refusal, detail := t.confirmStopped(ctx, row); refusal != "" {
		return refusal, detail
	}
	if stopCloser, ok := t.AutoClose.(StopAutoCloser); ok {
		return stopCloser.CloseStopGuarded(ctx, row.Kind, row.SessionID)
	}
	return t.AutoClose.CloseGuarded(ctx, row.Kind, row.SessionID)
}

// confirmStopped re-reads a `running: false` row's page and answers the refusal
// that keeps its session open, or an empty token when the close may go ahead.
func (t *FlaggedTick) confirmStopped(ctx context.Context, row ClosableRow) (string, string) {
	if t.StoppedRows == nil {
		return autoCloseRefusedPageUnreadable, "no page confirmer is configured"
	}
	confirmed, err := t.StoppedRows.ConfirmStopped(ctx, row)
	if err != nil {
		return autoCloseRefusedPageUnreadable, err.Error()
	}
	if !confirmed {
		return autoCloseRefusedPageChanged, "the page no longer asks this session to stop"
	}
	return "", ""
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
