// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"path/filepath"
	"time"

	"github.com/bborbe/errors"
)

// parkReleaseWindow is how long a release waits for a tick to honour it. A row the
// caps refuse for longer is held by its closer again.
const parkReleaseWindow = time.Hour

// parkReleaseSkew is how far ahead of this clock a release may be stamped. A stamp
// further ahead is a wrong clock or a corrupt file and frees nothing.
const parkReleaseSkew = time.Minute

// ReleasePark frees a row once from the park its session's last closer declares.
//
// The closer outlives the park: clearing the page's defer_date is not enough, since
// the gate would read the same closer, hold the row and write the date back. The
// release is bound to that closer's hash, so a session that closes on other words
// is held normally, and the open that follows consumes it (see Opened).
//
// A session without a readable closer is not held by one, and a parked-on-card row
// is released by its card alone; for both there is nothing to write.
//
// Release first, then clear the page's defer_date: a tick already past its release
// check can still write the date once, so a caller reads the page again afterwards.
//
// sessionsDir and parkedDir are the daemon's own, as StateDirs resolves them.
func ReleasePark(
	ctx context.Context,
	sessionsDir string,
	parkedDir string,
	sessionID string,
	now time.Time,
) error {
	if !uuidPattern.MatchString(sessionID) {
		return nil
	}
	closer := LastCloser(filepath.Join(sessionsDir, sessionID, sessionEventsName))
	if closer == "" {
		return nil
	}
	declaration, _ := ClassifyParked(closer)
	if declaration.Class == ParkedOnCard {
		return nil
	}
	return errors.Wrapf(ctx, NewParkedStore(parkedDir).Save(ctx, releaseKey(sessionID), ParkedBaseline{
		Class: declaration.Class, FirstSeen: now, SessionID: sessionID, CloserHash: sha256hex(closer), Released: now,
	}), "release park of session %s", sessionID)
}

// releaseKey names a session's release record. It is a record of its own, beside the
// row's baseline: the tick replaces the baseline from its own process, and a release
// written between the tick's read and its write would be lost with it.
func releaseKey(sessionID string) string {
	return "release:" + sessionID
}

// released reports whether the row's current closer was released and the release
// still stands. It reads the store on every call, so a release another process
// wrote counts from the next decision on.
func (g *parkedGate) released(
	ctx context.Context,
	row FlaggedRow,
	closer string,
	declaration ParkedDeclaration,
) bool {
	if declaration.Class == ParkedOnCard {
		return false
	}
	baseline := g.Store.Load(ctx, releaseKey(row.SessionID))
	if baseline == nil || baseline.Released.IsZero() || baseline.SessionID != row.SessionID ||
		baseline.CloserHash != sha256hex(closer) {
		return false
	}
	age := g.now().Sub(baseline.Released)
	return age >= -parkReleaseSkew && age < parkReleaseWindow
}
