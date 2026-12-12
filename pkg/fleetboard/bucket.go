// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

// Bucket is one of the four classes the board sorts a session into.
type Bucket string

const (
	// BucketProblem is a session stuck past the threshold. It outranks Running on
	// purpose: a `busy` session inside one tool call for >= --stuck-min IS the stuck
	// case, and reporting it as `running` would hide the very thing the bucket
	// exists to surface.
	BucketProblem Bucket = "problem"
	// BucketNeedsInput is a session with an open gate. It outranks Running for the
	// same reason — a gate is a blocker whatever the status field says.
	BucketNeedsInput Bucket = "needs-input"
	// BucketRunning is a session whose registry status is conclusive.
	BucketRunning Bucket = "running"
	// BucketIdle is everything else. `waiting` is deliberately not running: it is
	// transient and explicitly NOT blocked-on-a-human, so it falls through here and
	// the classification stays total.
	BucketIdle Bucket = "idle"
)

// RunningStatuses are the two registry statuses the board treats as conclusive.
var RunningStatuses = map[string]bool{"busy": true, "shell": true}

// BucketOrder is the render order, most urgent first.
var BucketOrder = []Bucket{BucketProblem, BucketNeedsInput, BucketRunning, BucketIdle}

// Classify returns the bucket for one registry entry.
//
// The precedence is deliberate and total: problem, then needs-input, then running,
// then idle. A session appears in exactly one bucket, and every status maps to
// something.
func Classify(status, sessionID string, stuckIDs, gateIDs map[string]bool) Bucket {
	if stuckIDs[sessionID] {
		return BucketProblem
	}
	if gateIDs[sessionID] {
		return BucketNeedsInput
	}
	if RunningStatuses[status] {
		return BucketRunning
	}
	return BucketIdle
}
