// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"math"
	"strconv"
	"time"
)

// StoppedMarker is `stopped_marker()`: the state-dir record that stands this
// subject down, or "" when no record exists.
//
// Existence is the load-bearing fact, never the content. A later stop rewrites
// the file, so `--arm --resume` and `--clear-standdown` are the only verbs that
// clear it, and a plain `--arm` never does.
//
// The RESOLVED path is returned, never a re-composed `<branch>--<slug>`: a
// legacy pre-split record (`<base>.stopped`, no branch prefix) counts too,
// through resolve(), and a caller that re-derived the name would report a file
// that does not exist.
func (r *Runner) StoppedMarker(subject, branch string) string {
	marker, _ := r.resolve(slug(subject, branch), "stopped")
	if !exists(marker) {
		return ""
	}
	return marker
}

// IsSubjectStopped is `is_subject_stopped()`: the boolean form every consumer
// reads. It is the port of `manager-liveness.py`'s one marker read, which
// `open-queue.py`, `adopt-orphans.py` and the close path all call rather than
// re-deriving the path — a second copy would drift from stop()'s writer, and the
// drift is silent in the worst direction: the fleet round would keep reopening a
// subject the operator had deliberately ended.
func (r *Runner) IsSubjectStopped(subject, branch string) bool {
	return r.StoppedMarker(subject, branch) != ""
}

// WriteStanddownMarker is `write_standdown_marker()`: the deliberate-end marker
// (`.stopped` plus `.reset`) for a subject; it returns the slug.
//
// The WRITER half of stop(), without the caller-liveness guard. stop() runs that
// guard because it is a manager standing ITSELF down, so it must refuse while it
// still has live spawned workers. A caller that has already established the
// TARGET's liveness — close-worker closing a finished session — must not run it:
// the guard reads the CALLER's spawned workers, not the target's, so it would
// refuse on an unrelated count.
//
// The legacy-record migration is migrateLegacy, which already exists in this
// package and is shared with the arm path — reusing it is what keeps the path
// and shape from drifting between the two writers.
func (r *Runner) WriteStanddownMarker(ctx context.Context, subject, branch string) (string, error) {
	s := slug(subject, branch)
	now := r.Now.Now().Time()
	// `%Y-%m-%dT%H:%M:%S%z` — LOCAL time, offset without a colon.
	stamp := now.In(time.Local).Format("2006-01-02T15:04:05-0700") + "\n"
	if err := r.writeAtomic(ctx, r.path(s, "stopped"), stamp); err != nil {
		return "", err
	}
	// `f"{time.time():.0f}"` — epoch seconds, ROUNDED. Unix() truncates, so the
	// round is load-bearing for parity at a half second.
	epoch := strconv.FormatInt(int64(math.Round(float64(now.UnixNano())/1e9)), 10) + "\n"
	if err := r.writeAtomic(ctx, r.path(s, "reset"), epoch); err != nil {
		return "", err
	}
	r.migrateLegacy(subject, s)
	return s, nil
}
