// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// ParkReconcileTimeout bounds the reconcile a daemon runs once at start.
const ParkReconcileTimeout = 60 * time.Second

// parkPendingSuffix is the file-name suffix of a pending park record.
const parkPendingSuffix = ".park-pending.json"

// ParkPending is the record of a park in flight: written BEFORE the subject's
// defer_date is, and removed once the park is settled — the session closed, or the
// previous date put back.
//
// It exists for the window between the two writes of a park. A daemon that dies
// after the defer and before the close leaves a subject deferred with its manager
// still open, which hides the row from every tick until the date passes. The
// record is what lets the next park of that subject, or the next daemon start,
// see that and undo it.
type ParkPending struct {
	// SessionID is the manager session the park was closing.
	SessionID string `json:"session_id"`
	// PreviousDeferDate is the subject's defer_date before the park, as written.
	PreviousDeferDate string `json:"previous_defer_date"`
	// Wake is the instant the park was deferring the subject to, RFC3339.
	Wake string `json:"wake"`
	// StartedAt is when the park wrote this record, RFC3339.
	StartedAt string `json:"started_at"`
	// Kind, Subject and Vault name the page, so a reconcile at daemon start — which
	// has no census row — can put the date back.
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Vault   string `json:"vault"`
}

// ParkPendingPath is `<stateDir>/<kind>--<slug>.park-pending.json`.
func ParkPendingPath(ctx context.Context, stateDir, kind, subject string) (string, error) {
	slug, err := sweepgate.Slug(ctx, subject)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "slug subject %q", subject)
	}
	return filepath.Join(stateDir, kind+"--"+slug+parkPendingSuffix), nil
}

// removePending removes a pending record; a record already gone is not an error.
func removePending(ctx context.Context, path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(ctx, err, "remove pending park record %s", path)
	}
	return nil
}

// removePendingTwice removes a pending record, trying once more when the first
// attempt fails.
func removePendingTwice(ctx context.Context, path string) error {
	if err := removePending(ctx, path); err == nil {
		return nil
	}
	return removePending(ctx, path)
}

// restoreValue is the defer_date a restore writes back.
//
// Only a previous date still in the FUTURE is re-written. A previous date that
// has passed is restored by clearing the field: vault-cli refuses to defer to a
// past date, so re-writing an expired one — exactly what a previously parked
// subject carries — would fail every time, and an expired date and no date mean
// the same thing to every reader. An empty or unreadable previous value clears
// too.
func restoreValue(previous string, now time.Time) string {
	if instant, ok := deferInstant(previous); ok && instant.After(now) {
		return previous
	}
	return ""
}

// restore puts the subject's defer_date back to what a refused park found.
func (p *Parker) restore(ctx context.Context, row Row, previous string, now time.Time) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ParkRestoreTimeout)
	defer cancel()
	if err := p.Defer.Restore(restoreCtx, row, restoreValue(previous, now)); err != nil {
		return errors.Wrapf(ctx, err, "restore defer_date of %s %q", row.Kind, row.Subject)
	}
	return nil
}

// pendingOutcome is what one reconcile did.
type pendingOutcome struct {
	// action is one line for a log: what was done with the record, and why.
	action string
	// note is the sentence a park call adds to its detail. Set only when the
	// subject's defer_date was put back.
	note string
	// restored reports that the subject's defer_date was put back — to restoredTo,
	// "" meaning cleared — so a caller holding a row read before the reconcile
	// knows that row's date is stale and what it is now.
	restored   bool
	restoredTo string
}

// reconcilePending settles one pending record. found is false when there is none.
//
// The state directory is global to the machine while the slot is one daemon's, and
// a record says very little by itself, so a record is only ever ACTED on when
// every one of these holds; anything less leaves the page alone:
//
//   - the record's vault is of this daemon's family. A foreign record is another
//     daemon's, which may be between its defer and its close right now: untouched.
//   - the record is older than one park can run (started_at + the park's bound).
//     A younger one is a park in flight: untouched.
//   - the record's manager session is still live. A session that is gone is a
//     park whose close succeeded and whose record was not removed: dropped.
//   - the page's defer_date, read NOW, is exactly the wake the record wrote, and
//     that wake is still in the future. Then the park deferred the subject and
//     never closed its manager, and the previous date is put back.
//
// A live session over any other page is NOT that case. The tick resumes a parked
// manager under the same session id, so a correctly parked-and-resumed subject
// whose record removal failed looks live too — its wake has passed. And a date
// that differs from the wake is one somebody set since. Both: the record is
// dropped and nothing is written.
func (p *Parker) reconcilePending(
	ctx context.Context,
	path string,
	now time.Time,
) (outcome pendingOutcome, found bool, err error) {
	pending, found, err := readLedger[ParkPending](ctx, path)
	if err != nil {
		return pendingOutcome{}, false, errors.Wrapf(ctx, err, "read pending park record")
	}
	if !found {
		return pendingOutcome{}, false, nil
	}
	if err := pkg.RefuseForeignVault(ctx, p.Driver.OwnVault, pending.Vault, ""); err != nil {
		return pendingOutcome{
			action: "left untouched: vault " + pending.Vault + " is another daemon's family",
		}, true, nil
	}
	if started, parseErr := time.Parse(time.RFC3339, pending.StartedAt); parseErr == nil &&
		started.Add(p.timeout()).After(now) {
		return pendingOutcome{
			action: "left untouched: started " + pending.StartedAt + ", a park may still be in flight",
		}, true, nil
	}
	live, err := p.sessionLive(ctx, pending.SessionID)
	if err != nil {
		return pendingOutcome{}, true, err
	}
	if !live {
		return p.dropPending(ctx, path, "its session is gone, so the close succeeded")
	}
	row := Row{
		SessionID: pending.SessionID, Kind: pending.Kind,
		Subject: pending.Subject, Vault: pending.Vault,
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ParkRestoreTimeout)
	defer cancel()
	page, err := p.Defer.Read(readCtx, row)
	if err != nil {
		return pendingOutcome{}, true, errors.Wrapf(ctx, err,
			"read defer_date of %s %q", row.Kind, row.Subject)
	}
	wake, wakeOK := deferInstant(pending.Wake)
	if !wakeOK || !wake.After(now) {
		return p.dropPending(ctx, path,
			"its wake "+pending.Wake+" has passed, so nothing is left to undo")
	}
	if !sameDeferDate(page, pending.Wake) {
		return p.dropPending(ctx, path,
			"the page's defer_date is "+quoteOrNone(page)+", not the wake "+pending.Wake+
				" this park wrote, so it is not this park's to undo")
	}
	if err := p.restore(ctx, row, pending.PreviousDeferDate, now); err != nil {
		return pendingOutcome{}, true, err
	}
	outcome = pendingOutcome{
		note: "an earlier park of this subject, started " + pending.StartedAt +
			", never closed session " + pending.SessionID + "; its defer_date was put back",
		restored:   true,
		restoredTo: restoreValue(pending.PreviousDeferDate, now),
	}
	outcome.action = outcome.note
	if err := removePending(ctx, path); err != nil {
		return outcome, true, err
	}
	return outcome, true, nil
}

// dropPending removes a record that calls for no write, and says why.
func (p *Parker) dropPending(
	ctx context.Context,
	path string,
	why string,
) (pendingOutcome, bool, error) {
	if err := removePending(ctx, path); err != nil {
		return pendingOutcome{}, true, err
	}
	return pendingOutcome{action: "record dropped, page untouched: " + why}, true, nil
}

// sessionLive reports whether a session id is in the registry with a running pid.
func (p *Parker) sessionLive(ctx context.Context, sessionID string) (bool, error) {
	live, err := p.Driver.Registry.Live(ctx)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "read live sessions")
	}
	for _, entry := range live {
		if entry.SessionID == sessionID {
			return true, nil
		}
	}
	return false, nil
}

// quoteOrNone renders a defer_date for a log line.
func quoteOrNone(value string) string {
	if strings.TrimSpace(value) == "" {
		return "empty"
	}
	return value
}

// ReconcilePending settles every pending park record in the state directory. A
// daemon calls it once at start: a park cut short by the previous daemon's death
// is undone before anything else reads the subject.
//
// It only logs. A record it cannot settle is left for the next park of that
// subject, which reconciles it again. It takes the slot, so it never runs beside a
// drive or a park of THIS daemon, and it is bounded by ParkReconcileTimeout.
func (p *Parker) ReconcilePending(ctx context.Context, logf func(format string, args ...any)) {
	if err := p.Driver.acquire(ctx); err != nil {
		logf("manager park reconcile skipped: %v", err)
		return
	}
	defer p.Driver.release()
	ctx, cancel := context.WithTimeout(ctx, ParkReconcileTimeout)
	defer cancel()
	now := p.Driver.Now.Now()
	cfg, err := p.Driver.Census.config(ctx, now)
	if err != nil {
		logf("manager park reconcile skipped: %v", err)
		return
	}
	entries, err := os.ReadDir(cfg.StateDir)
	if err != nil {
		// No state directory is a daemon that never parked anything.
		if !os.IsNotExist(err) {
			logf("manager park reconcile skipped: read %s: %v", cfg.StateDir, err)
		}
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), parkPendingSuffix) {
			continue
		}
		path := filepath.Join(cfg.StateDir, entry.Name())
		outcome, found, err := p.reconcilePending(ctx, path, now.Time())
		switch {
		case err != nil:
			logf("manager park reconcile of %s failed, record kept: %v", entry.Name(), err)
		case found:
			logf("manager park reconcile of %s: %s", entry.Name(), outcome.action)
		}
	}
}
