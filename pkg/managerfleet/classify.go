// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// CloseClassification is `restart-precheck.py`'s cause-of-death branch.
type CloseClassification string

const (
	// CloseUndetermined means the transcript is absent, so nothing can be said.
	// Checked FIRST and on its own signal: "the file is not there" must never be
	// read as "the file says nothing".
	CloseUndetermined CloseClassification = "undetermined"
	// CloseMidWork means the session carries no open gate — no closer, a `nothing`
	// closer, or a parked `later (on …)` wait. It closes.
	CloseMidWork CloseClassification = "mid-work"
	// CloseGateUnanswerable means the session holds a gate no channel can release.
	// A pane-less target in this state is closed, because holding it would keep the
	// slot until the process dies.
	CloseGateUnanswerable CloseClassification = "gate-unanswerable"
	// CloseGateHeld means the session holds a gate something can still answer.
	// Closing it would discard a question the operator never answered.
	CloseGateHeld CloseClassification = "gate-held"
)

// Classify is `classify()`: the cause-of-death branch, derived from the
// transcript tail.
//
// The order is the rule, and each step refuses rather than guesses:
//
//  1. an ABSENT transcript is `undetermined` — checked first, on its own signal,
//     so "the file is not there" is never read as "the file says nothing";
//  2. no closer, a `nothing` closer, or a parked `later (on …)` wait is `mid-work`
//     — a parked wait names the event that resumes it, so there is nothing for the
//     operator to answer;
//  3. a gate nothing can release is `gate-unanswerable`;
//  4. otherwise the gate is still held.
//
// `transcriptPath` is the caller's resolution (see TranscriptAge's doc for why a
// re-derived path grades the wrong file). An empty path is the absent case.
func Classify(
	transcriptPath, entrypoint, sessionID string,
	get StoreGetter,
) (CloseClassification, string) {
	if transcriptPath == "" {
		return CloseUndetermined, "(no transcript)"
	}
	closer := pkg.CloserFromTranscript(transcriptPath)
	// `not closer or closer.startswith("nothing")`: the prefix test is on the RAW
	// closer, exactly as the Python does it. `IsParkedVerb` normalizes internally.
	if closer == "" {
		return CloseMidWork, "(none)"
	}
	if strings.HasPrefix(closer, "nothing") || IsParkedVerb(closer) {
		return CloseMidWork, closer
	}
	if !GateIsAnswerable(entrypoint, sessionID, closer, get) {
		return CloseGateUnanswerable, closer
	}
	return CloseGateHeld, closer
}
