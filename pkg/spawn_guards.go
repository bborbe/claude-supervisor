// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
)

// enforceSpawnCaps runs the worker cap, the manager cap for a manager, then
// reserves a start slot — the order and the reasons are enforceCaps' own.
// manager is nil for a non-manager spawn; for a manager it returns the
// manager kind and the vault roots the live count classifies against, and is
// called only after the worker cap passed (one vault read, as before).
//
// It returns the admission reservation id: the caller binds it to the session it
// spawns, and releases it if the spawn fails. A refusal after the worker cap
// passed releases the reservation itself, so a refused manager spawn does not
// hold a worker slot for the length of the window.
func enforceSpawnCaps(
	ctx context.Context,
	caps SpawnCaps,
	mode string,
	manager func(ctx context.Context) (kind string, roots []string),
	operatorNamed bool,
) (string, error) {
	return enforceSpawnCapsExcluding(ctx, caps, mode, manager, operatorNamed, "")
}

// enforceSpawnCapsExcluding is enforceSpawnCaps with ONE session left out of the
// census: the restart target. It is still live at preflight time and is about to be
// killed and replaced by the resumed session, so it is the same population before
// and after — counting it against the cap refused a restart at the cap with the
// target itself occupying the last slot. An empty excludeSessionID is the plain
// census every spawn uses.
func enforceSpawnCapsExcluding(
	ctx context.Context,
	caps SpawnCaps,
	mode string,
	manager func(ctx context.Context) (kind string, roots []string),
	operatorNamed bool,
	excludeSessionID string,
) (string, error) {
	if caps == nil {
		return "", nil
	}
	// A manager answers to the manager axes, never to a WORKER mode sub-cap: the
	// headless/interactive pair bounds the worker population, and a manager counted
	// against it would be refused by a cap over a population it is not in. The
	// worker total and the session backstop still apply to it.
	workerMode := mode
	if manager != nil {
		workerMode = ""
	}
	// A manager spawn is not a worker spawn, so it takes no worker reservation: it
	// answers to the manager axes below, and reserving a worker slot for it would
	// charge the worker cap for a population the manager is not in.
	reservation := ""
	if manager == nil {
		id, err := admitWorker(ctx, caps, workerMode, workerMode, operatorNamed, excludeSessionID)
		if err != nil {
			return "", err
		}
		reservation = id
	} else if err := caps.CheckWorker(ctx, workerMode, operatorNamed); err != nil {
		return "", err
	}
	if manager != nil {
		kind, roots := manager(ctx)
		if err := caps.CheckManager(ctx, kind, roots, operatorNamed); err != nil {
			releaseReservation(caps, reservation)
			return "", err
		}
	}
	// Last, as the node has it: a spawn refused by a cap above must not spend a
	// start slot the next legitimate spawn then waits for.
	if err := caps.ReserveStart(ctx); err != nil {
		releaseReservation(caps, reservation)
		return "", err
	}
	return reservation, nil
}

// releaseReservation drops a reservation the spawn never got to use.
func releaseReservation(caps SpawnCaps, id string) {
	if releaser, ok := caps.(interface{ releaseReservation(string) }); ok {
		releaser.releaseReservation(id)
	}
}

// bindReservation ties an admission reservation to the session it spawned, so the
// census releases it once that session is live.
func bindReservation(caps SpawnCaps, id, sessionID string) {
	if binder, ok := caps.(interface{ bindReservation(string, string) }); ok {
		binder.bindReservation(id, sessionID)
	}
}

// admitWorker runs the worker axes and, when the enforcer supports it, records
// the in-flight reservation in the SAME critical section.
//
// The two halves must not be separable: a check that returns before the
// reservation is taken leaves a window in which the next check reads a count
// that excludes this spawn. An enforcer without reservations (a bare fake) falls
// back to the plain check, which is what a test measures when it wants the count
// alone.
func admitWorker(
	ctx context.Context,
	caps SpawnCaps,
	checkMode string,
	reserveMode string,
	operatorNamed bool,
	excludeSessionID string,
) (string, error) {
	if admitter, ok := caps.(interface {
		admit(context.Context, string, string, bool, string) (string, error)
	}); ok {
		return admitter.admit(ctx, checkMode, reserveMode, operatorNamed, excludeSessionID)
	}
	return "", caps.CheckWorker(ctx, checkMode, operatorNamed)
}

// refuseTerminalTask refuses a resume of session whose task ref is finished.
// nil ref, or a status terminalTaskStatus does not call terminal, is allowed.
func refuseTerminalTask(ctx context.Context, session string, ref *TaskRef) error {
	if ref == nil || !terminalTaskStatus(ref.Status) {
		return nil
	}
	return errors.Wrapf(
		ctx,
		ErrTaskTerminal,
		"resume of session %s refused: its task %q in vault %q is %s, and a finished "+
			"task must not be handed a live worker again — closing is the fleet's only "+
			"way to reclaim a spawn slot",
		session,
		ref.Title,
		ref.Vault,
		ref.Status,
	)
}
