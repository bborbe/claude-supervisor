// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import "fmt"

// The stuck verdicts.
const (
	// StuckDenied means the worker declared a denial it could not get past.
	StuckDenied = "denied"
	// StuckPermissionChannel means the session's permission channel is aborting.
	StuckPermissionChannel = "permission-channel"
	// StuckFrozen means neither the task file nor the transcript has moved for the
	// park threshold while the owner is live.
	StuckFrozen = "frozen"
	// StuckNone means every carrier was examined and none fired.
	StuckNone = "none"
	// StuckUnread means the row carried no task-file mtime, so the frozen carrier
	// could not be measured at all.
	StuckUnread = "unread"
)

// FrozenThreshold returns the frozen verdict's threshold in seconds: the round's park
// threshold, 2 x the clamped tick interval.
//
// ⚠️ The frozen verdict and the park cell are the SAME threshold, deliberately. The
// sweep reader's `parked-on-unregistered-gate` working (file) branch and the sweep's
// `stuck` bucket both use 2 x the interval, `pkg/sweepgate.ParkThreshold` returns
// `2 * interval` from an armed cadence (fixed 1800 s without one), and this document
// records the same number as `park_threshold_seconds`. At 1 x the readings flagged a
// live row `stuck: frozen` at half the threshold the drive leg uses, so the sweep
// showed `⚠️ problem` on a row that was working (measured 2026-11-02, round 18: a row
// classified `stuck` at 22 min against a 30-min park threshold).
func FrozenThreshold(interval float64) float64 {
	return 2 * interval
}

// StuckInput is everything the stuck ladder reads. It is a struct rather than a
// long argument list because the ladder composes five carriers and a positional
// call that wide is how two of them get swapped silently.
type StuckInput struct {
	// Row needs `mtime`; a row without one reads `unread`.
	Row map[string]interface{}
	// SessionIDs are every id the task ever ran under.
	SessionIDs []string
	// Live is the Liveness verdict: only `LIVE` is examined at all.
	Live string
	// Feed is the row's gate verdict; `gated` short-circuits after the channel read.
	Feed string
	// Interval is one round's length, in seconds.
	Interval float64
	// Now is the reading's clock, in epoch seconds.
	Now float64
	// AttentionDir holds the denial markers and the events logs.
	AttentionDir string
	// ProjectsDir holds the session transcripts.
	ProjectsDir string
	// InFlightVerdict is the drive leg's verdict; `parked` vetoes the frozen claim.
	InFlightVerdict string
	// TranscriptAge is the same callable InFlight reads — there is no second
	// definition of transcript age.
	TranscriptAge func(string) float64
}

// StuckVerdict returns the verdict and the reason that produced it.
//
// Three carriers, all of which would otherwise render `progressing`:
//
//   - **denied** — the worker declared a denial it could not get past. The feed
//     cannot carry this class at all, so without this carrier a denied worker is
//     invisible for as long as it keeps retrying.
//   - **permission-channel** — the session's permission channel is aborting. The
//     registry reads such a worker busy or waiting and the feed calls it
//     progressing, while every write it exists to make fails.
//   - **frozen** — neither the task file nor the transcript has moved for the park
//     threshold (2 x the interval) while its owner is live.
//
// ⚠️ `permission-channel` is read BEFORE the `gated` short-circuit, and that
// ordering is the point: a park on a session whose channel is dead is a park no
// answer can reach — the operator answers, the delivery aborts, and the row goes
// back to looking parked. The channel death is the more specific fact.
//
// ⚠️ `frozen` is derived from the NEWER of two files, never the task file alone. A
// live session that spends a whole interval reasoning or writing to its transcript
// without touching its task file would otherwise read frozen — a claim about the
// session's working state derived from the wrong file. The threshold is compared
// against min(task-file age, transcript age); an absent transcript (`+Inf`) leaves
// the task-file reading untouched.
//
// ⚠️ One veto, not a fourth carrier: `parked`. Transcript staleness is exactly what
// a suspended tool call produces, so a row the ladder just called parked must not
// also be stamped frozen.
//
// `none` is only returned when every carrier was actually examined.
func StuckVerdict(in StuckInput) (string, string) {
	if in.Live != LivenessLive {
		return StuckNone, ""
	}

	attentionDir := in.AttentionDir
	if attentionDir == "" {
		attentionDir = StateDir("")
	}
	// The `denied` carrier is a LIVE claim, so it is read through DenialStillBlocks
	// rather than taken at face value. A stale marker falls through to the frozen
	// carrier instead of short-circuiting to `none`, because a live worker with a
	// frozen task file is still frozen.
	for _, marker := range DenialMarkers(in.SessionIDs, attentionDir) {
		if !DenialStillBlocks(marker.SessionID, marker.Record, attentionDir,
			in.Now, in.ProjectsDir) {
			continue
		}
		tool := asString(marker.Record["tool"])
		if tool == "" {
			tool = "a tool"
		}
		reason := asString(marker.Record["reason"])
		if reason == "" {
			reason = "no reason recorded"
		}
		return StuckDenied, fmt.Sprintf("%s denied — %s", tool, reason)
	}

	if dead, found := PermissionChannelSid(in.SessionIDs, in.ProjectsDir, in.Now); found {
		return StuckPermissionChannel, shortID(dead) +
			" — permission channel aborting (Stream closed)"
	}

	if in.Feed == VerdictGated {
		// A genuinely gated worker is reported by the park cell, never double-reported.
		return StuckNone, ""
	}
	if in.InFlightVerdict == FlightParked {
		// The registry says this worker is blocked on input. A parked worker's tool
		// call is suspended and writes nothing to the transcript, so the frozen check
		// cannot tell a park from a death — and it is the park.
		return StuckNone, ""
	}

	mtime, ok := asNumber(in.Row["mtime"])
	if !ok {
		return StuckUnread, "no task-file mtime"
	}
	age := in.Now - mtime
	basis := "task file"
	if transcript, found := FreshestTranscriptAge(in.SessionIDs, in.TranscriptAge); found &&
		transcript < age {
		// The transcript is the newer of the two files: a session writing there is
		// working, however still its task file is.
		age = transcript
		basis = "task file and transcript"
	}
	threshold := FrozenThreshold(in.Interval)
	if age >= threshold {
		return StuckFrozen, fmt.Sprintf("%s frozen %dm (>= %dm) while live",
			basis, int(age/60), int(threshold/60))
	}
	return StuckNone, ""
}

// shortID renders the first eight characters of a session id, or the whole id when
// it is shorter — the same rendering the Python's slice produced.
func shortID(sessionID string) string {
	if len(sessionID) <= 8 {
		return sessionID
	}
	return sessionID[:8]
}
