// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

// The three liveness answers a reading can carry.
const (
	// LivenessLive means at least one id in the set is alive.
	LivenessLive = "LIVE"
	// LivenessAbsent means every id was read and none is alive.
	LivenessAbsent = "ABSENT"
	// LivenessUnknown means the question could not be answered.
	LivenessUnknown = "UNKNOWN"
)

// livenessByExit maps the probe's EXIT CODE to a verdict.
//
// ⚠️ The probe returns an exit code, not a verdict word. Measured 2026-10-21: a
// version compared its return against `"LIVE"`/`"ABSENT"` and every row silently
// read `UNKNOWN` against a store that was answering `ABSENT` correctly — the
// failure direction that hides a dead owner. `2`/`3`/`4` are verdicts about the
// ARGUMENT (unknown, ambiguous, malformed), so none of them may become `live` or
// `absent`; the table is `agents/goal-drive.md`'s own.
var livenessByExit = map[int]string{
	0: LivenessLive,
	1: LivenessAbsent,
	2: LivenessUnknown,
	3: LivenessUnknown,
	4: LivenessUnknown,
}

// LivenessProbe answers one session's liveness as an exit code. A probe that
// errors is treated as exit 2 (UNKNOWN) by the caller — an exception escaping the
// probe is never ABSENT.
type LivenessProbe func(sessionID string) (int, error)

// Liveness answers LIVE if ANY id in the set is alive, ABSENT only when every id
// was read and none is, and UNKNOWN otherwise.
func Liveness(sessionIDs []string, probe LivenessProbe) string {
	if len(sessionIDs) == 0 {
		return LivenessUnknown
	}

	verdicts := make([]string, 0, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		code, err := probe(sessionID)
		if err != nil {
			// An error escaping the probe is UNKNOWN, never ABSENT.
			code = 2
		}
		verdict, known := livenessByExit[code]
		if !known {
			verdict = LivenessUnknown
		}
		verdicts = append(verdicts, verdict)
	}

	for _, verdict := range verdicts {
		if verdict == LivenessLive {
			return LivenessLive
		}
	}
	allAbsent := true
	for _, verdict := range verdicts {
		if verdict != LivenessAbsent {
			allAbsent = false
			break
		}
	}
	if allAbsent {
		return LivenessAbsent
	}
	return LivenessUnknown
}
