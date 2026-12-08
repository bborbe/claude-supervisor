// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// DefaultDriveLine is the line a drive types when the daemon configures none.
const DefaultDriveLine = "/unblock"

// DefaultDriveSendTimeout bounds one send and its ledger write when the Driver
// configures no bound: longer than a send's own composer and confirm deadlines,
// short enough that one hung terminal command does not hold the drive for good.
const DefaultDriveSendTimeout = 45 * time.Second

// DefaultDriveTimeout bounds everything a drive does BEFORE the send, with the
// slot held: the census, the pid lookup, the pane join and the screen read. Each
// is a file walk or a terminal command, and without a bound of its own a hung one
// holds the slot for as long as the request lives — and a request with no deadline
// lives for good. A census is seconds; 90 s is far past a healthy pass and well
// short of "until the daemon restarts". The send has its own bound and is not cut
// by this one.
const DefaultDriveTimeout = 90 * time.Second

// The results a drive can answer with, beside a pane-guard verdict, which is
// returned verbatim (`skip:spinner`, `skip:operator-ask`, `error:unreadable`, …).
const (
	// DriveDelivered is a line typed into the manager's pane and verified.
	DriveDelivered = "delivered"
	// DriveSkipNotWaitBucket is a manager that is WORKING or READY-CLOSE.
	DriveSkipNotWaitBucket = "skip:not-wait-bucket"
	// DriveSkipAlreadyDriven is a manager already driven in its current state.
	DriveSkipAlreadyDriven = "skip:already-driven"
	// DriveSkipNoPane is a live manager with no terminal pane to type into.
	DriveSkipNoPane = "skip:no-pane"
	// DriveRefusedUnknownSession is a session the census has no row for.
	DriveRefusedUnknownSession = "refused:unknown-session"
	// DriveRefusedUnresolved is a manager the census could not read.
	DriveRefusedUnresolved = "refused:unresolved"
	// DriveRefusedOtherFamily is a manager of a vault family this daemon does not
	// serve.
	DriveRefusedOtherFamily = "refused:other-family"
	// DriveRefusedLedgerUnreadable is a drive ledger that exists and cannot be
	// read: whether the state was already driven is unknown, so nothing is typed.
	DriveRefusedLedgerUnreadable = "refused:drive-ledger-unreadable"
	// DriveRefusedPaneUnreadable is a failed pid → pane join.
	DriveRefusedPaneUnreadable = "refused:pane-join-failed"
	// DriveRefusedSubjectStateUnreadable is a subject whose sleep marker could not
	// be read: whether it is date-gated asleep is unknown, so nothing is typed.
	DriveRefusedSubjectStateUnreadable = "refused:subject-state-unreadable"
	// DriveRefusedUnverifiedSend is a send whose submit was never confirmed. No
	// ledger record is written, so the next call tries again.
	DriveRefusedUnverifiedSend = "refused:unverified-send"
)

// Pane is the drive's view of a manager's terminal pane: find it, read it, and
// type one verified line into it.
type Pane interface {
	// PaneFor returns the pane a process runs in, "" when it has none.
	PaneFor(ctx context.Context, pid int) (string, error)
	// Text returns the pane's screen, escapes included.
	Text(ctx context.Context, paneID string) (string, error)
	// Send types line and submits it. It returns nil only when the submit was
	// verified on the screen.
	Send(ctx context.Context, paneID string, line string) error
}

// NewPane builds the Pane over the daemon's own pane plumbing: the pid → pane
// join, and SendWhenReadyWith with the slash-command path's rules — a long-idle
// composer is ready with its dim suggestion in it (PaneIsReady) and the submit is
// confirmed by the echoed line (SubmissionConfirmedVisible).
func NewPane(joiner pkg.PaneJoiner, tabs pkg.TabClient, now libtime.CurrentDateTimeGetter) Pane {
	return &tabPane{joiner: joiner, tabs: tabs, now: now}
}

type tabPane struct {
	joiner pkg.PaneJoiner
	tabs   pkg.TabClient
	now    libtime.CurrentDateTimeGetter
}

func (p *tabPane) PaneFor(ctx context.Context, pid int) (string, error) {
	panes, err := p.joiner.PanesForPIDs(ctx, []int{pid})
	if err != nil {
		return "", errors.Wrapf(ctx, err, "join pid %d to its pane", pid)
	}
	return panes[pid], nil
}

func (p *tabPane) Text(ctx context.Context, paneID string) (string, error) {
	text, err := p.tabs.Text(ctx, paneID)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read pane %s", paneID)
	}
	return text, nil
}

func (p *tabPane) Send(ctx context.Context, paneID string, line string) error {
	if err := pkg.SendWhenReadyWith(
		ctx, p.tabs, paneID, line, p.now, pkg.PaneIsReady, pkg.SubmissionConfirmedVisible,
	); err != nil {
		return errors.Wrapf(ctx, err, "send to pane %s", paneID)
	}
	return nil
}

// DriveResult is the answer to one drive.
type DriveResult struct {
	SessionID string `json:"session_id"`
	Subject   string `json:"subject"`
	Kind      string `json:"kind"`
	Bucket    Bucket `json:"bucket"`
	StateKey  string `json:"state_key"`
	// Result is `delivered`, a `skip:` token or a `refused:` token.
	Result string `json:"result"`
	// Detail says more where the token alone does not: the row's reason, or the
	// error behind a refusal.
	Detail string `json:"detail"`
}

// Driver types the daemon's drive line into ONE waiting manager's pane, once per
// state.
//
// A manager in a wait bucket has nothing an agent can run. Whether that is still
// true is the manager's to find out, and the drive is the one prompt that asks it:
// it types the configured line (the unblock command), and records the state it
// did so in. The same state is never driven twice, so a manager that looked and
// found nothing to do is left alone until something changes.
//
// The line is the daemon's configuration and never the caller's: a request names
// a session and nothing else.
type Driver struct {
	// Census reads the manager's row.
	Census *Census
	// Registry resolves the manager's pid.
	Registry pkg.SessionRegistry
	// Pane finds, reads and types into the manager's pane.
	Pane Pane
	// OwnVault is the vault family this daemon serves. A manager of another
	// family is refused. The zero value disables the check, as it does for every
	// other guard that reads it.
	OwnVault pkg.DaemonVault
	// Line is the text typed. Empty means DefaultDriveLine.
	Line string
	// Now stamps the ledger record.
	Now libtime.CurrentDateTimeGetter

	// SendTimeout bounds the send and the ledger write together. Zero means
	// DefaultDriveSendTimeout.
	SendTimeout time.Duration
	// Timeout bounds the steps before the send, with the slot held. Zero means
	// DefaultDriveTimeout.
	Timeout time.Duration

	// slot is the one-at-a-time lock, held from the census read to the ledger
	// write, so two concurrent requests for one manager cannot both read "not
	// driven" and both type. It is a channel and not a mutex so a queued request
	// can give up when its own context ends.
	//
	// The park takes the SAME slot (Parker.Driver): one drive or one park runs at a
	// time per daemon, so a park never closes a manager a drive is typing into, and
	// a drive never types into one a park is closing.
	slot     chan struct{}
	slotOnce sync.Once
}

// acquire takes the slot, or gives up when ctx ends first.
func (d *Driver) acquire(ctx context.Context) error {
	d.slotOnce.Do(func() { d.slot = make(chan struct{}, 1) })
	select {
	case d.slot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errors.Wrapf(ctx, ctx.Err(), "wait for the drive or park in progress")
	}
}

func (d *Driver) release() {
	<-d.slot
}

func (d *Driver) timeout() time.Duration {
	if d.Timeout <= 0 {
		return DefaultDriveTimeout
	}
	return d.Timeout
}

func (d *Driver) sendTimeout() time.Duration {
	if d.SendTimeout <= 0 {
		return DefaultDriveSendTimeout
	}
	return d.SendTimeout
}

// Serve decodes a `{"session_id": "…"}` request, drives that manager and returns
// the result as the JSON both faces answer with. A body that is not that request
// wraps pkg.ErrInvalidManagerRequest.
func (d *Driver) Serve(ctx context.Context, body []byte) ([]byte, error) {
	var request struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest,
			"body is not a JSON drive request: %v", err)
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidManagerRequest, "session_id is required")
	}
	result, err := d.Drive(ctx, sessionID)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "drive manager %s", sessionID)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal drive result")
	}
	return encoded, nil
}

// Drive drives one manager and says what happened.
//
// The checks run in this order, and the first that answers ends the call with
// nothing typed: the session has a census row; the row is of this daemon's vault
// family; the row is resolved; its bucket is a wait bucket; its state was not
// already driven; it has a pane; its sleep marker can be read; the pane guard
// reads the pane as idle. Only then is the line typed, and only a verified send is
// recorded.
//
// One drive runs at a time. The slot is taken before the census is read, so a
// request that queued behind another acts on the row as it is when its turn comes,
// not as it was when it arrived; a queued request whose context ends stops waiting.
//
// The error return is for a census that could not run at all, or a request that
// ended while it was queued.
func (d *Driver) Drive(ctx context.Context, sessionID string) (DriveResult, error) {
	if err := d.acquire(ctx); err != nil {
		return DriveResult{}, errors.Wrapf(ctx, err, "queue drive of %s", sessionID)
	}
	defer d.release()
	// The bound starts once the slot is held: it limits the work, not the wait for
	// a turn. The send detaches from it and runs under its own (see send).
	bounded, cancel := context.WithTimeout(ctx, d.timeout())
	defer cancel()
	return d.drive(bounded, sessionID)
}

// drive is Drive with the slot held.
func (d *Driver) drive(ctx context.Context, sessionID string) (DriveResult, error) {
	report, err := d.Census.Run(ctx)
	if err != nil {
		return DriveResult{}, errors.Wrapf(ctx, err, "run manager census")
	}
	result := DriveResult{SessionID: sessionID}
	row, found := rowOf(report, sessionID)
	if !found {
		result.Result = DriveRefusedUnknownSession
		result.Detail = "no live goal or topic manager has this session id"
		return result, nil
	}
	result.Subject, result.Kind = row.Subject, row.Kind
	result.Bucket, result.StateKey = row.Bucket, row.StateKey
	result.Detail = row.Reason
	if refusal, detail := d.admit(ctx, row); refusal != "" {
		result.Result, result.Detail = refusal, detail
		return result, nil
	}
	cfg, err := d.Census.config(ctx, d.Now.Now())
	if err != nil {
		return DriveResult{}, errors.Wrapf(ctx, err, "configure the drive")
	}
	ledger, err := DriveLedgerPath(ctx, cfg.StateDir, row.Kind, row.Subject)
	if err != nil {
		return DriveResult{}, errors.Wrapf(ctx, err, "resolve the drive ledger")
	}
	record, recorded, err := ReadDriveRecord(ctx, ledger)
	if err != nil {
		result.Result, result.Detail = DriveRefusedLedgerUnreadable, err.Error()
		return result, nil
	}
	if recorded && record.StateKey == row.StateKey {
		result.Result = DriveSkipAlreadyDriven
		result.Detail = "driven in this state at " + record.DrivenAt
		return result, nil
	}
	paneID, outcome, detail := d.idlePane(ctx, cfg.WorkerManagerDir, cfg.StateDir, row)
	if outcome != "" {
		result.Result, result.Detail = outcome, detail
		return result, nil
	}
	result.Result, result.Detail = d.send(ctx, paneID, ledger, row, result.Detail)
	return result, nil
}

// send types the line into an idle pane and records a verified send.
//
// From the first keystroke on, the request's cancellation no longer applies: a
// client that disconnects after the line was typed must not stop the confirm or
// the ledger write, or the next call would type the line again. The detached
// context carries its own deadline instead, because every step of a send is a
// terminal command that would otherwise be free to hang with the slot held, and
// every later drive would queue behind it until the daemon restarted.
func (d *Driver) send(
	ctx context.Context,
	paneID, ledger string,
	row Row,
	detail string,
) (string, string) {
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.sendTimeout())
	defer cancel()
	line := d.line()
	if err := d.Pane.Send(sendCtx, paneID, line); err != nil {
		// Not recorded: an unverified send — a timed-out one included — may not have
		// landed, and recording it would leave the manager undriven in a state the
		// ledger calls driven.
		return DriveRefusedUnverifiedSend, err.Error()
	}
	if err := WriteDriveRecord(sendCtx, ledger, DriveRecord{
		StateKey:  row.StateKey,
		DrivenAt:  d.Now.Now().Time().Format(time.RFC3339),
		SessionID: row.SessionID,
		Line:      line,
	}); err != nil {
		// The line was typed; say so, and say the record is missing so the caller
		// knows the next call would type it again.
		return DriveDelivered, "delivered, but the drive ledger was not written: " + err.Error()
	}
	return DriveDelivered, detail
}

// admit refuses a row the drive must not act on, or returns "" to let it through.
func (d *Driver) admit(ctx context.Context, row Row) (refusal string, detail string) {
	// The family rule is the one every open and spawn applies: the registration's
	// vault name against the daemon's own vault. The path is not compared, because
	// a registration carries a name and the census folded it.
	if row.Vault != "" {
		if err := pkg.RefuseForeignVault(ctx, d.OwnVault, row.Vault, ""); err != nil {
			return DriveRefusedOtherFamily, err.Error()
		}
	}
	switch row.Bucket {
	case BucketUnresolved:
		return DriveRefusedUnresolved, row.Reason
	case BucketWaitOperator, BucketWaitExternal:
		return "", ""
	default:
		return DriveSkipNotWaitBucket, row.Reason
	}
}

// idlePane returns the manager's pane when the pane guard reads it as idle, or
// the outcome that ends the drive.
func (d *Driver) idlePane(
	ctx context.Context,
	workerManagerDir, stateDir string,
	row Row,
) (paneID string, outcome string, detail string) {
	pid, err := d.pid(ctx, row.SessionID)
	if err != nil {
		return "", DriveRefusedPaneUnreadable, err.Error()
	}
	paneID, err = d.Pane.PaneFor(ctx, pid)
	if err != nil {
		return "", DriveRefusedPaneUnreadable, err.Error()
	}
	if paneID == "" {
		return "", DriveSkipNoPane, "the manager runs headless or its pane is gone"
	}
	var screen *string
	if text, err := d.Pane.Text(ctx, paneID); err == nil {
		screen = &text
	}
	// A machine wait is this manager's resting state, so it is allowed: the drive
	// exists to prompt a manager that is waiting. An operator ask, a modal, a
	// spinner and typed text in the composer still refuse.
	state, err := d.subjectState(ctx, workerManagerDir, stateDir, row)
	if err != nil {
		return "", DriveRefusedSubjectStateUnreadable, err.Error()
	}
	verdict := pkg.PaneGuardVerdict(screen, true, state)
	if !pkg.IsWakeVerdict(verdict) {
		return "", verdict, "the pane guard refused pane " + paneID
	}
	return paneID, "", ""
}

// subjectState is the subject state handed to the pane guard.
//
// ⚠️ A stood-down subject is ADMITTED here, and only here. The guard refuses a
// stopped subject for every other wake (`skip:stopped`), because waking it costs a
// turn on a session told to stand still. The drive is the exception by design: a
// stand-down over runnable work is a WAIT-OPERATOR row, and the drive is how its
// manager gets to say what the operator has to release.
//
// Only the stand-down is set aside. The sleep marker is read for every row, a
// stood-down one included: a subject that is stopped AND date-gated asleep is
// asleep (`skip:sleeping`), and a sleep marker that cannot be read is an error, so
// the drive fails closed instead of typing into a subject it could not classify.
func (d *Driver) subjectState(
	ctx context.Context,
	workerManagerDir, stateDir string,
	row Row,
) (string, error) {
	state, resolved, err := pkg.NewSubjectSleepStateReader(workerManagerDir, stateDir, d.Now).
		State(ctx, row.SessionID)
	if err != nil {
		if resolved {
			return "", errors.Wrapf(ctx, err, "read subject state of %s", row.Subject)
		}
		// No subject resolved: the screen decides, as it does for every wake.
		return "", nil
	}
	return state, nil
}

// pid returns the running pid of a live session.
func (d *Driver) pid(ctx context.Context, sessionID string) (int, error) {
	live, err := d.Registry.Live(ctx)
	if err != nil {
		return 0, errors.Wrapf(ctx, err, "read live sessions")
	}
	for _, entry := range live {
		if entry.SessionID == sessionID {
			return entry.PID, nil
		}
	}
	return 0, errors.Errorf(ctx, "session %s is no longer live", sessionID)
}

func (d *Driver) line() string {
	if strings.TrimSpace(d.Line) == "" {
		return DefaultDriveLine
	}
	return d.Line
}

// rowOf returns the census row of one session.
func rowOf(report Report, sessionID string) (Row, bool) {
	for _, row := range report.Managers {
		if row.SessionID == sessionID {
			return row, true
		}
	}
	return Row{}, false
}
