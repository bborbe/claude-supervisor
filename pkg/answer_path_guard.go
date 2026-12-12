// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/answerpath"
)

// answerPathRefusal answers whether the session issuing a headless spawn has an
// answer path, returning the refusal text when it does not and "" when it does.
//
// ⚠️ THIS IS THE LIVE SPAWN PATH, and it carried no answer-path guard until this
// function existed. The probe was enforced only by the drill server
// (`server/answer-path.mjs`) and by the open endpoint's request mode
// (`openExecutor.answerPathProbe`). Measured 2026-11-20: a session whose probe
// read LAPSED spawned four headless workers through `spawn_agent`, each one's
// first permission park left to die on the 15-minute deny.
//
// ⚠️ It CALLS the probe; it does not re-derive the verdict. The state word
// (OK / WORKING / IDLE / LAPSED / STALE / UNARMED / INVALID), the registration
// lookup and the reach window are `scripts/answer-path-check.py`'s facts. A
// second implementation here would be the two-counters defect this repo refuses
// everywhere else: the day the probe changes, the two disagree with no error on
// either.
//
// Every branch refuses — an unwired checker, a checker that names no condition,
// and any non-OK verdict. A guard that failed open would open exactly the worker
// whose every gate dies unanswered, which is the 2026-09-20 stranding the probe
// exists to prevent.
func (s *RosterToolServer) answerPathRefusal(sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return "no calling session id, so the answer-path probe has no session to check"
	}
	check := s.AnswerPathCheck
	if check == nil {
		check = AnswerPathCheck
	}
	ok, detail := check(sessionID)
	if ok {
		return ""
	}
	// A refusal that names no condition is still a refusal: it must hand back a
	// quotable line rather than an empty reason, or the spawn fails with nothing
	// to read.
	if strings.TrimSpace(detail) == "" {
		return "answer-path-check reported no answer path without naming a condition"
	}
	return detail
}

// AnswerPathChecker answers whether a session has an answer path for a headless
// worker's parked prompt. ok is false when it does not, and detail is the
// refusal text naming the condition.
type AnswerPathChecker func(sessionID string) (ok bool, detail string)

// AnswerPathCheck answers whether a session has an answer path, in process. It is
// the daemon's wiring for AnswerPathChecker: the port of
// `scripts/answer-path-check.py` in `pkg/answerpath`, so the live spawn path
// spawns no Python.
func AnswerPathCheck(sessionID string) (bool, string) {
	ok, _, _, detail := answerpath.Check(sessionID)
	return ok, detail
}

// refuseUnansweredSpawn turns a probe refusal into the error `spawn_agent`
// returns, naming the condition the probe reported and the remedy for an agent
// row.
//
// The remedy is the `agent` one (`docs/role-mode-matrix.md` § Answer-path
// remedy): arm this session's manager loop and re-run the spawn. It is never
// "open interactive" — a headless worker is an agent row, and Rule 2 forbids the
// tab that would be the cheaper-looking remedy.
func refuseUnansweredSpawn(ctx context.Context, refusal string) error {
	return errors.Errorf(
		ctx,
		"spawn_agent refused: this session has no answer path for a headless worker's "+
			"parked prompt — %s. Arm this session's manager loop and re-run the spawn; "+
			"a headless worker's prompts park with the session that spawned it, and no "+
			"other session can release them",
		refusal,
	)
}
