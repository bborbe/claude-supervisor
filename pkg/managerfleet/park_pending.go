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

	"github.com/bborbe/claude-wrapper/pkg/sweepgate"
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

// reconcilePending settles one pending record and says what it did, "" when there
// was nothing to say.
//
// A record whose manager session is STILL LIVE is a park that never completed:
// the subject was deferred and the session was not closed. The previous date is
// put back and the record removed. A record whose session is gone is a park whose
// close succeeded and whose record was not removed: only the record goes.
//
// restored reports that the subject's defer_date was put back — to restoredTo, ""
// meaning cleared — so a caller holding a row read before the reconcile knows that
// row's date is stale and what it is now.
func (p *Parker) reconcilePending(
	ctx context.Context,
	path string,
	now time.Time,
) (note string, restored bool, restoredTo string, err error) {
	pending, found, err := readLedger[ParkPending](ctx, path)
	if err != nil {
		return "", false, "", errors.Wrapf(ctx, err, "read pending park record")
	}
	if !found {
		return "", false, "", nil
	}
	live, err := p.Driver.Registry.Live(ctx)
	if err != nil {
		return "", false, "", errors.Wrapf(ctx, err, "read live sessions")
	}
	stillOpen := false
	for _, entry := range live {
		if entry.SessionID == pending.SessionID {
			stillOpen = true
			break
		}
	}
	if !stillOpen {
		if err := removePending(ctx, path); err != nil {
			return "", false, "", err
		}
		return "", false, "", nil
	}
	row := Row{
		SessionID: pending.SessionID, Kind: pending.Kind,
		Subject: pending.Subject, Vault: pending.Vault,
	}
	if err := p.restore(ctx, row, pending.PreviousDeferDate, now); err != nil {
		return "", false, "", err
	}
	restoredTo = restoreValue(pending.PreviousDeferDate, now)
	if err := removePending(ctx, path); err != nil {
		return "", true, restoredTo, err
	}
	return "an earlier park of this subject, started " + pending.StartedAt +
			", never closed session " + pending.SessionID + "; its defer_date was put back",
		true, restoredTo, nil
}

// ReconcilePending settles every pending park record in the state directory. A
// daemon calls it once at start: a park cut short by the previous daemon's death
// is undone before anything else reads the subject.
//
// It only logs. A record it cannot settle is left for the next park of that
// subject, which reconciles it again. It takes the slot, so it never runs beside a
// drive or a park, and it is bounded by ParkReconcileTimeout.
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
		note, _, _, err := p.reconcilePending(ctx, path, now.Time())
		switch {
		case err != nil:
			logf("manager park reconcile of %s failed, record kept: %v", entry.Name(), err)
		case note != "":
			logf("manager park reconcile of %s: %s", entry.Name(), note)
		default:
			logf("manager park reconcile of %s: its session is gone, record removed", entry.Name())
		}
	}
}
