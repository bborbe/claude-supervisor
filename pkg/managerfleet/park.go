// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	// MinParkWait is the shortest wait worth closing a manager for. A wake nearer
	// than this is cheaper to sit out than to close and reopen across.
	MinParkWait = 60 * time.Minute
	// UndatedParkWait is how long a park lasts when the waits name no date.
	UndatedParkWait = 4 * time.Hour
	// MaxParkWait is the longest a park may defer a subject. A request naming a
	// later wake is malformed; a wake computed from the waits is cut to it. A
	// manager closed for longer than a week on the strength of one census is not
	// a wait any more — it is a decision nobody made.
	MaxParkWait = 7 * 24 * time.Hour
	// ParkCardCount is the consecutive park on one unchanged state that posts the
	// operator card: the manager was reopened twice and found the same wait.
	ParkCardCount = 3
)

// The results a park can answer with, beside a pane-guard verdict, which is
// returned verbatim (`skip:spinner`, `skip:operator-ask`, `skip:sleeping`, …), and
// a refused close, which is `refused:` plus close-worker.py's own token.
const (
	// ParkParked is a subject deferred to its wake and its manager session closed.
	ParkParked = "parked"
	// ParkSkipNotWaitBucket is a manager that is WORKING or READY-CLOSE.
	ParkSkipNotWaitBucket = "skip:not-wait-bucket"
	// ParkSkipDeliberateStop is the stood-down row: a stand-down over runnable
	// work, which only the operator releases and nobody parks.
	ParkSkipDeliberateStop = "skip:deliberate-stop"
	// ParkSkipNotDriven is a manager not yet driven in its current state: it has
	// not been asked whether the wait still holds.
	ParkSkipNotDriven = "skip:not-driven"
	// ParkSkipLiveWorkers is a manager with a worker still live or parked.
	ParkSkipLiveWorkers = "skip:live-workers"
	// ParkSkipShortWait is a wake less than MinParkWait away.
	ParkSkipShortWait = "skip:short-wait"
	// ParkSkipNoPane is a live manager with no pane to read as idle.
	ParkSkipNoPane = "skip:no-pane"
	// ParkRefusedUnknownSession is a session the census has no row for.
	ParkRefusedUnknownSession = "refused:unknown-session"
	// ParkRefusedUnresolved is a manager the census could not read.
	ParkRefusedUnresolved = "refused:unresolved"
	// ParkRefusedOtherFamily is a manager of a vault family this daemon does not
	// serve.
	ParkRefusedOtherFamily = "refused:other-family"
	// ParkRefusedLedgerUnreadable is a drive or park ledger that exists and cannot
	// be read.
	ParkRefusedLedgerUnreadable = "refused:ledger-unreadable"
	// ParkRefusedPaneUnreadable is a failed pid → pane join.
	ParkRefusedPaneUnreadable = "refused:pane-join-failed"
	// ParkRefusedDeferFailed is a subject whose defer_date could not be written.
	// Nothing was closed.
	ParkRefusedDeferFailed = "refused:defer-failed"
	// ParkRefusedPendingFailed is a pending park record that could not be written.
	// Nothing was deferred and nothing was closed: without the record, a crash
	// between the two could not be undone.
	ParkRefusedPendingFailed = "refused:pending-record-failed"
	// ParkRefusedCloseUnrunnable is a close-worker.py that could not be run or did
	// not finish. The defer is restored.
	ParkRefusedCloseUnrunnable = "refused:close-worker-unrunnable"
	// ParkRestoreFailedSuffix is appended to a refusal whose restore of the
	// previous defer_date ALSO failed: the subject is deferred and its manager is
	// still open.
	ParkRestoreFailedSuffix = "; restore-failed"

	// ReopenPathFlagged is what reopens a parked manager of a flagged subject.
	ReopenPathFlagged = "flagged tick, once the defer date passes"
	// ReopenPathNone is a parked manager nothing reopens: the subject carries no
	// operator flag, so no tick selects it.
	ReopenPathNone = "none (unflagged)"
)

// SubjectDeferrer writes the subject page's defer_date, and puts back what was
// there when a park is refused.
type SubjectDeferrer interface {
	// Defer sets the subject's defer_date to wake.
	Defer(ctx context.Context, row Row, wake time.Time) error
	// Restore puts back the previous defer_date exactly as it was written, and
	// clears the field when previous is empty.
	Restore(ctx context.Context, row Row, previous string) error
	// Read returns the subject's defer_date as it stands now, "" when it has none.
	Read(ctx context.Context, row Row) (string, error)
}

// SessionCloser closes one finished session behind its own guards.
type SessionCloser interface {
	// Close returns an empty refusal when the session was closed. A refusal is the
	// closer's own reason token, verbatim, with the sentence that came with it. The
	// error is for a closer that could not run or did not finish.
	Close(ctx context.Context, sessionID string) (refusal string, detail string, err error)
}

// CardPoster posts one card to the operator's attention board.
type CardPoster interface {
	Post(ctx context.Context, card ParkCard) error
}

// ParkCard is the card a repeated park posts.
type ParkCard struct {
	// DedupKey is stable per subject and state, so a retry is one card.
	DedupKey string
	// Payload names the subject and each open task's wait.
	Payload string
	// SessionID is the manager session the card is posted for.
	SessionID string
}

// ParkResult is the answer to one park.
type ParkResult struct {
	SessionID string `json:"session_id"`
	Subject   string `json:"subject"`
	Kind      string `json:"kind"`
	Bucket    Bucket `json:"bucket"`
	StateKey  string `json:"state_key"`
	// Result is `parked`, a `skip:` token or a `refused:` token.
	Result string `json:"result"`
	// Detail says more where the token alone does not.
	Detail string `json:"detail"`
	// Wake is the instant the subject was — or would have been — deferred to,
	// RFC3339. Empty when the call ended before a wake was computed.
	Wake string `json:"wake"`
	// ParkCount is the consecutive-park count on this state after this call.
	ParkCount int `json:"park_count"`
	// CardRequested reports that this park posted the operator card.
	CardRequested bool `json:"card_requested"`
	// ReopenPath says what reopens the manager. Set only for a parked result.
	ReopenPath string `json:"reopen_path"`
}

// Parker closes ONE waiting manager until its wait can have ended.
//
// A manager in a wait bucket that was driven and still waits, with every worker
// closed, holds a session open to do nothing. The park defers its subject page to
// a wake instant and closes the session; the flagged tick reopens a flagged
// subject when the date passes. Nothing is decided here that the census has not
// already read, and the close itself is close-worker.py's, behind its own guards.
type Parker struct {
	// Driver is the daemon's drive. The park reads the manager's row through its
	// census, resolves the pane through its registry and Pane (it types nothing),
	// applies its vault-family rule and its clock — and takes its SLOT, so one
	// drive or one park runs at a time per daemon.
	Driver *Driver
	// Defer writes and restores the subject's defer_date.
	Defer SubjectDeferrer
	// Closer closes the manager session.
	Closer SessionCloser
	// Cards posts the repeated-park card. Nil skips the card and says so.
	Cards CardPoster
	// Timeout bounds one park with the slot held. Zero means DefaultParkTimeout.
	Timeout time.Duration
}

const (
	// DefaultParkTimeout bounds one whole park with the slot held. It is far
	// larger than the drive's bound because a park contains the close:
	// close-worker.py alone is allowed CloseWorkerTimeout (3 min) for its guards
	// and its wait for the pid to leave, and around it sit a census, the pane
	// read, two vault-cli writes and the card post. Five minutes covers a slow
	// healthy park; past it something is hung, and every later drive and park is
	// queued behind it.
	DefaultParkTimeout = 5 * time.Minute
	// ParkRestoreTimeout bounds the restore of the previous defer_date. It is its
	// own bound, detached from the park's: the restore is what runs when the close
	// did not happen — a timed-out close included — and it must not inherit a
	// deadline that has already passed.
	ParkRestoreTimeout = 30 * time.Second
)

func (p *Parker) timeout() time.Duration {
	if p.Timeout <= 0 {
		return DefaultParkTimeout
	}
	return p.Timeout
}

// Serve decodes a `{"session_id": "…", "wake": "<RFC3339, optional>"}` request,
// parks that manager and returns the result as the JSON both faces answer with.
// A body that is not that request wraps pkg.ErrInvalidManagerRequest.
func (p *Parker) Serve(ctx context.Context, body []byte) ([]byte, error) {
	var request struct {
		SessionID string `json:"session_id"`
		Wake      string `json:"wake"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest,
			"body is not a JSON park request: %v", err)
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest, "session_id is required")
	}
	var wake *time.Time
	if raw := strings.TrimSpace(request.Wake); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest,
				"wake %q is not an RFC3339 instant", raw)
		}
		if limit := p.Driver.Now.Now().Time().Add(MaxParkWait); parsed.After(limit) {
			return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest,
				"wake %q is more than %s ahead", raw, MaxParkWait)
		}
		wake = &parsed
	}
	result, err := p.Park(ctx, sessionID, wake)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "park manager %s", sessionID)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal park result")
	}
	return encoded, nil
}

// Park parks one manager and says what happened. A nil wake takes DefaultWake.
//
// The checks run in this order, and the first that answers ends the call with
// nothing written: the session has a census row; the row is of this daemon's
// vault family; the row is resolved; its bucket is a wait bucket; it is not the
// stood-down row; its current state was driven; no worker is live or parked; the
// wake is at least MinParkWait away; the pane guard reads its pane as idle.
//
// Then, in order: the subject is deferred to the wake, and the session is closed.
// A refused close puts the previous defer_date back.
//
// One drive or one park runs at a time: the park takes the drive's slot before it
// reads the census, so it acts on the row as it is when its turn comes, and a
// queued request whose context ends stops waiting. The whole park is bounded by
// Timeout once the slot is held.
//
// The error return is for a census that could not run at all, or a request that
// ended while it was queued.
func (p *Parker) Park(ctx context.Context, sessionID string, wake *time.Time) (ParkResult, error) {
	if err := p.Driver.acquire(ctx); err != nil {
		return ParkResult{}, errors.Wrapf(ctx, err, "queue park of %s", sessionID)
	}
	defer p.Driver.release()
	bounded, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	return p.park(bounded, sessionID, wake)
}

// park is Park with the slot held and the bound applied.
func (p *Parker) park(
	ctx context.Context,
	sessionID string,
	wake *time.Time,
) (result ParkResult, err error) {
	report, err := p.Driver.Census.Run(ctx)
	if err != nil {
		return ParkResult{}, errors.Wrapf(ctx, err, "run manager census")
	}
	now := p.Driver.Now.Now()
	cfg, err := p.Driver.Census.config(ctx, now)
	if err != nil {
		return ParkResult{}, errors.Wrapf(ctx, err, "configure the park")
	}
	result = ParkResult{SessionID: sessionID}
	row, found := rowOf(report, sessionID)
	if !found {
		result.Result = ParkRefusedUnknownSession
		result.Detail = "no live goal or topic manager has this session id"
		return result, nil
	}
	result.Subject, result.Kind = row.Subject, row.Kind
	result.Bucket, result.StateKey = row.Bucket, row.StateKey
	result.ParkCount = row.ParkCount
	result.Detail = row.Reason
	// The family check comes before anything that could write: a request for
	// another family's manager must not touch that family's vault, not even to
	// settle a pending record.
	if outcome, detail := p.refuseFamily(ctx, row); outcome != "" {
		result.Result, result.Detail = outcome, detail
		return result, nil
	}
	// An earlier park of this subject that never completed is settled next, and
	// whatever this call then answers says so.
	if note := p.reconcileRow(ctx, cfg.StateDir, &row, now.Time()); note != "" {
		defer func() { result.Detail += "; " + note }()
	}
	if outcome, detail := p.admit(ctx, cfg.StateDir, row); outcome != "" {
		result.Result, result.Detail = outcome, detail
		return result, nil
	}
	target, source, kept := parkWake(now.Time(), row, wake)
	result.Wake = target.Format(time.RFC3339)
	if target.Before(now.Time().Add(MinParkWait)) {
		result.Result = ParkSkipShortWait
		result.Detail = "the wake is less than " + MinParkWait.String() + " away"
		return result, nil
	}
	// The drive's own guard call: the same pane join, the same stood-down and
	// sleep-marker read, the same verdicts.
	_, outcome, detail := p.Driver.idlePane(ctx, cfg.WorkerManagerDir, cfg.StateDir, row)
	if outcome != "" {
		result.Result, result.Detail = outcome, detail
		return result, nil
	}
	// From the first write on, the request's cancellation no longer applies: a
	// client that disconnects after the subject was deferred must not stop the
	// close or the restore, or the subject stays deferred with its manager open.
	// The park's deadline still does, so a hung close cannot hold the slot.
	work := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		work, cancel = context.WithDeadline(work, deadline)
		defer cancel()
	}
	p.execute(work, cfg.StateDir, row, parkPlan{
		wake: target, now: now.Time(), kept: kept, detail: source,
	}, &result)
	return result, nil
}

// parkPlan is what the checks decided, handed to the park itself.
type parkPlan struct {
	// wake is the instant the subject is, or already was, deferred to.
	wake time.Time
	now  time.Time
	// kept reports that the subject already carries a future defer_date, which is
	// left as it is: the park writes no date and has none to restore.
	kept bool
	// detail says where the wake came from.
	detail string
}

// parkWake decides the wake of one park and says where it came from.
//
// A subject page that ALREADY carries a future defer_date keeps it: the park never
// overwrites or shortens a date somebody set, so that date is the wake, whatever
// the request or the waits say, and kept is true. Otherwise the wake is the
// request's, else DefaultWake — and a computed wake further out than MaxParkWait
// is cut to it (a request's was already refused past it).
func parkWake(now time.Time, row Row, requested *time.Time) (wake time.Time, source string, kept bool) {
	if existing, ok := deferInstant(row.SubjectDeferDate); ok && existing.After(now) {
		return existing, "kept the subject's existing defer date " + row.SubjectDeferDate, true
	}
	if requested != nil {
		return *requested, "deferred to the wake the request named", false
	}
	wake, dated := DefaultWake(now, row.Open)
	if limit := now.Add(MaxParkWait); wake.After(limit) {
		return limit, "the earliest date its waits name is more than " + MaxParkWait.String() +
			" away; deferred for " + MaxParkWait.String(), false
	}
	if dated {
		return wake, "deferred to the earliest date its waits name", false
	}
	return wake, "its waits name no date; deferred for " + UndatedParkWait.String(), false
}

// reconcileRow settles a pending park record of the row's subject, and returns
// the sentence to add to this call's detail, "" when there is none.
//
// When the reconcile put the subject's defer_date back, the row — read by the
// census before that — is corrected to match, so the checks that follow decide
// from the page as it now is.
func (p *Parker) reconcileRow(ctx context.Context, stateDir string, row *Row, now time.Time) string {
	if row.Kind == "" || row.Subject == "" {
		return ""
	}
	path, err := ParkPendingPath(ctx, stateDir, row.Kind, row.Subject)
	if err != nil {
		return ""
	}
	outcome, _, err := p.reconcilePending(ctx, path, now)
	if outcome.restored {
		row.SubjectDeferDate = outcome.restoredTo
	}
	if err != nil {
		return "a pending park record of this subject could not be settled: " + err.Error()
	}
	return outcome.note
}

// execute is the park itself, once every check has passed: read the park ledger,
// defer, close, and record. It fills result.
func (p *Parker) execute(
	ctx context.Context,
	stateDir string,
	row Row,
	plan parkPlan,
	result *ParkResult,
) {
	previous, recorded, err := p.parkRecord(ctx, stateDir, row)
	if err != nil {
		result.Result, result.Detail = ParkRefusedLedgerUnreadable, err.Error()
		return
	}
	refusal, leftover := p.deferAndClose(ctx, stateDir, row, plan)
	if refusal != "" {
		result.Result, result.Detail = refusal, leftover
		return
	}
	result.Result = ParkParked
	result.ReopenPath = ReopenPathFlagged
	if !row.SubjectFlagged {
		result.ReopenPath = ReopenPathNone
	}
	result.Detail = plan.detail
	if leftover != "" {
		result.Detail += "; " + leftover
	}
	next := NextParkRecord(previous, recorded, row.StateKey)
	next.ParkedAt = plan.now.Format(time.RFC3339)
	next.Wake = result.Wake
	next.SessionID = row.SessionID
	result.ParkCount = next.Count
	p.record(ctx, stateDir, row, next, result)
}

// refuseFamily refuses a manager of a vault family this daemon does not serve — the
// drive's rule, applied before the park reads or writes anything of the subject.
func (p *Parker) refuseFamily(ctx context.Context, row Row) (outcome string, detail string) {
	if row.Vault == "" {
		return "", ""
	}
	if err := pkg.RefuseForeignVault(ctx, p.Driver.OwnVault, row.Vault, ""); err != nil {
		return ParkRefusedOtherFamily, err.Error()
	}
	return "", ""
}

// admit ends a park the row itself rules out, or returns "" to let it through.
func (p *Parker) admit(ctx context.Context, stateDir string, row Row) (outcome string, detail string) {
	switch {
	case row.Bucket == BucketUnresolved:
		return ParkRefusedUnresolved, row.Reason
	case !isWaitBucket(row.Bucket):
		return ParkSkipNotWaitBucket, row.Reason
	case row.Stopped && row.Counts.Runnable > 0:
		return ParkSkipDeliberateStop, row.Reason
	}
	// The drive ledger is read again here rather than trusted from the row: the
	// census reads an unreadable ledger as "not driven", and the park must tell
	// "not driven" from "cannot tell".
	ledger, err := DriveLedgerPath(ctx, stateDir, row.Kind, row.Subject)
	if err != nil {
		return ParkRefusedLedgerUnreadable, err.Error()
	}
	record, recorded, err := ReadDriveRecord(ctx, ledger)
	if err != nil {
		return ParkRefusedLedgerUnreadable, err.Error()
	}
	if !recorded || record.StateKey != row.StateKey {
		return ParkSkipNotDriven, "the manager was not driven in its current state"
	}
	if workers := row.Counts.LiveWorkers + row.Counts.ParkedWorkers; workers > 0 {
		return ParkSkipLiveWorkers, fmt.Sprintf(
			"%d live and %d parked worker(s) are still open",
			row.Counts.LiveWorkers, row.Counts.ParkedWorkers)
	}
	return "", ""
}

// parkRecord reads the subject's park record.
func (p *Parker) parkRecord(
	ctx context.Context,
	stateDir string,
	row Row,
) (ParkRecord, bool, error) {
	path, err := ParkLedgerPath(ctx, stateDir, row.Kind, row.Subject)
	if err != nil {
		return ParkRecord{}, false, errors.Wrapf(ctx, err, "resolve the park ledger")
	}
	record, found, err := ReadParkRecord(ctx, path)
	if err != nil {
		return ParkRecord{}, false, errors.Wrapf(ctx, err, "read the park ledger")
	}
	return record, found, nil
}

// deferAndClose defers the subject and closes the session, restoring the previous
// defer_date when the close does not happen. It returns "" when the manager is
// parked.
//
// A subject that keeps its own future defer_date (plan.kept) is not written at
// all: there is nothing to record as pending and nothing to restore.
func (p *Parker) deferAndClose(
	ctx context.Context,
	stateDir string,
	row Row,
	plan parkPlan,
) (refusal string, detail string) {
	pending := ""
	if !plan.kept {
		var failure string
		if pending, failure, detail = p.deferSubject(ctx, stateDir, row, plan); failure != "" {
			return failure, detail
		}
	}
	token, sentence, err := p.Closer.Close(ctx, row.SessionID)
	if err != nil {
		token, sentence = strings.TrimPrefix(ParkRefusedCloseUnrunnable, "refused:"), err.Error()
	}
	if token == "" {
		// Settled: the session is closed. A record that cannot be removed is settled
		// by the next reconcile, which finds its session gone.
		if pending != "" {
			if err := removePendingTwice(ctx, pending); err != nil {
				// Parked all the same. Said out loud because the record now outlives
				// its park: the reconcile drops it once it is old enough, and until
				// then it is the one trace of a park that did complete.
				return "", "the pending park record could not be removed after two attempts: " +
					err.Error()
			}
		}
		return "", ""
	}
	refusal = "refused:" + token
	if plan.kept {
		return refusal, sentence + " (the subject's own defer date was kept, so there is nothing to restore)"
	}
	return p.undoDefer(ctx, row, plan, pending, refusal, sentence)
}

// deferSubject writes the pending record and then the subject's defer_date. It
// returns the pending record's path, or the refusal that ends the park.
//
// The defer comes before the close because close-worker.py refuses a goal or topic
// manager whose page is neither terminal nor deferred to a future date: the date
// is what makes the close legal. The pending record comes before the defer because
// it is the only trace of a park that dies between the two.
func (p *Parker) deferSubject(
	ctx context.Context,
	stateDir string,
	row Row,
	plan parkPlan,
) (pending string, refusal string, detail string) {
	pending, err := ParkPendingPath(ctx, stateDir, row.Kind, row.Subject)
	if err == nil {
		err = writeLedger(ctx, pending, ParkPending{
			SessionID:         row.SessionID,
			PreviousDeferDate: row.SubjectDeferDate,
			Wake:              plan.wake.Format(time.RFC3339),
			StartedAt:         plan.now.Format(time.RFC3339),
			Kind:              row.Kind,
			Subject:           row.Subject,
			Vault:             row.Vault,
		})
	}
	if err != nil {
		return "", ParkRefusedPendingFailed, err.Error()
	}
	if err := p.Defer.Defer(ctx, row, plan.wake); err != nil {
		refusal, detail = p.afterDeferError(ctx, row, plan, pending, err)
		return "", refusal, detail
	}
	return pending, "", ""
}

// afterDeferError settles a defer that reported failure.
//
// A failed write is not proof that nothing was written: a vault-cli killed by the
// deadline may have written the date first. So the subject's defer_date is read
// back. Unchanged, the park ends with nothing to undo. Changed — or unreadable,
// which cannot be told from changed — the previous date is restored.
func (p *Parker) afterDeferError(
	ctx context.Context,
	row Row,
	plan parkPlan,
	pending string,
	deferErr error,
) (refusal string, detail string) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ParkRestoreTimeout)
	defer cancel()
	current, readErr := p.Defer.Read(readCtx, row)
	if readErr == nil && sameDeferDate(current, row.SubjectDeferDate) {
		_ = removePending(ctx, pending)
		return ParkRefusedDeferFailed, deferErr.Error()
	}
	return p.undoDefer(ctx, row, plan, pending, ParkRefusedDeferFailed, deferErr.Error())
}

// undoDefer restores the subject's previous defer_date after a park that did not
// close, and removes the pending record once it has.
func (p *Parker) undoDefer(
	ctx context.Context,
	row Row,
	plan parkPlan,
	pending string,
	refusal string,
	sentence string,
) (string, string) {
	if err := p.restore(ctx, row, row.SubjectDeferDate, plan.now); err != nil {
		// Loud on purpose: the subject is now deferred with its manager still open,
		// which hides the row from every tick until the date passes. The pending
		// record is KEPT, so the next park of this subject, or the next daemon start,
		// tries the restore again.
		return refusal + ParkRestoreFailedSuffix, fmt.Sprintf(
			"RESTORE FAILED — %s %q is still deferred to %s and its manager was NOT closed; "+
				"previous defer_date was %q; restore error: %v; refusal: %s",
			row.Kind, row.Subject, plan.wake.Format(time.RFC3339), row.SubjectDeferDate, err, sentence)
	}
	_ = removePending(ctx, pending)
	return refusal, sentence
}

// sameDeferDate reports whether two defer_date values name the same instant, or
// are the same text when either does not parse.
func sameDeferDate(left, right string) bool {
	leftInstant, leftOK := deferInstant(left)
	rightInstant, rightOK := deferInstant(right)
	if leftOK && rightOK {
		return leftInstant.Equal(rightInstant)
	}
	return strings.Trim(strings.TrimSpace(left), `'"`) == strings.Trim(strings.TrimSpace(right), `'"`)
}

// record writes the park ledger and, on the ParkCardCount-th consecutive park,
// posts the operator card. Neither failure undoes the park: the session is closed.
func (p *Parker) record(
	ctx context.Context,
	stateDir string,
	row Row,
	next ParkRecord,
	result *ParkResult,
) {
	path, err := ParkLedgerPath(ctx, stateDir, row.Kind, row.Subject)
	if err == nil {
		err = WriteParkRecord(ctx, path, next)
	}
	if err != nil {
		result.Detail += "; the park ledger was not written: " + err.Error()
	}
	if next.Count != ParkCardCount {
		return
	}
	if p.Cards == nil {
		result.Detail += "; no card poster is wired, so the repeated-park card was not posted"
		return
	}
	key := row.StateKey
	if len(key) > 12 {
		key = key[:12]
	}
	// The ledger's own file name is the subject's stable, path-safe name; with the
	// state it makes a retry of this park one card and a later state a new one.
	card := ParkCard{
		DedupKey:  "manager-park-" + strings.TrimSuffix(filepath.Base(path), ".park.json") + "-" + key,
		Payload:   CardPayload(row, next),
		SessionID: row.SessionID,
	}
	if err := p.Cards.Post(ctx, card); err != nil {
		result.Detail += "; the repeated-park card was not posted: " + err.Error()
		return
	}
	result.CardRequested = true
}

// DefaultWake is the wake a park uses when the request names none.
//
// When EVERY open task is dated — carries a defer_date still in the future — the
// wake is the earliest of those instants, used exactly as written: no margin is
// added and none taken. A date with no clock is local midnight, the start of the
// day the task comes back on. Otherwise — one open task undated, a date already
// past, or no open task at all — nothing says when the wait ends, and the wake is
// now + UndatedParkWait.
//
// dated reports which of the two it was. It is pure.
func DefaultWake(now time.Time, open []TaskFacts) (wake time.Time, dated bool) {
	earliest := time.Time{}
	for _, task := range open {
		instant, ok := deferInstant(task.DeferDate)
		if !ok || !instant.After(now) {
			return now.Add(UndatedParkWait), false
		}
		if earliest.IsZero() || instant.Before(earliest) {
			earliest = instant
		}
	}
	if earliest.IsZero() {
		return now.Add(UndatedParkWait), false
	}
	return earliest, true
}

// deferInstant parses either stored defer_date shape: the RFC3339 instant, or the
// bare date, read as local midnight.
func deferInstant(raw string) (time.Time, bool) {
	value := strings.Trim(strings.TrimSpace(raw), `'"`)
	if value == "" {
		return time.Time{}, false
	}
	if instant, err := time.Parse(time.RFC3339, value); err == nil {
		return instant, true
	}
	if day, err := time.ParseInLocation("2006-01-02", value, time.Local); err == nil {
		return day, true
	}
	return time.Time{}, false
}

// CardPayload words the repeated-park card: the subject, how often it was parked
// unchanged, and each open task's wait.
func CardPayload(row Row, record ParkRecord) string {
	var builder strings.Builder
	fmt.Fprintf(&builder,
		"The %s manager for %q was parked %d times in a row in the same state, until %s. "+
			"Nothing it waits on has moved (%s).",
		row.Kind, row.Subject, record.Count, record.Wake, row.Reason)
	if len(row.Open) == 0 {
		builder.WriteString(" It has no open task.")
		return builder.String()
	}
	builder.WriteString(" Waits:")
	for _, task := range row.Open {
		builder.WriteString("\n- " + task.Name + ": " + waitOf(task))
	}
	return builder.String()
}

// waitOf words what one open task waits on.
func waitOf(task TaskFacts) string {
	wait := task.Key
	switch task.Key {
	case "waiting":
		wait = "your review"
	case "approval":
		wait = "your approval"
	case "yours":
		wait = "you"
	case "upstream":
		wait = "an unfinished blocker"
	case "hold":
		wait = "held"
	case "backlog":
		wait = "backlog"
	case "external":
		wait = "a machine-watched wait"
	case "declared":
		wait = "a declared wait"
	}
	if task.DeferDate != "" {
		wait += ", deferred to " + task.DeferDate
	}
	return wait
}
