// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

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
