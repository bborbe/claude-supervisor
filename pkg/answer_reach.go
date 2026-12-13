// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/answerreach"
)

// The reach store lives in the leaf package `pkg/answerreach`. It cannot live here:
// `pkg` imports `pkg/fleetkeeper`, which imports `pkg/managerliveness`, and the reach
// recorder is called from `pkg/managerliveness` — so an implementation in `pkg` is an
// import cycle. These wrappers keep the API every existing caller and test uses.

// AnswerReachLegMCP is the reach leg written by the server.
const AnswerReachLegMCP = answerreach.LegMCP

// AnswerReachLegWrapper is the leg a manager's own answer command writes. It used to
// be written by `scripts/answer-reach.py`; that script is deleted (2026-12-13) and
// `pkg/managerliveness/effects.go` records it in-process instead.
const AnswerReachLegWrapper = answerreach.LegWrapper

// AnswerReach is one record that a session's answering command reached its route.
type AnswerReach = answerreach.Record

// answerReachDirEnv is the override every writer and reader shares.
const answerReachDirEnv = answerreach.DirEnv

// answerReachDir resolves the store: the env override, else the XDG default every
// other writer uses.
func answerReachDir() string { return answerreach.Dir(nil) }

// RecordAnswerReach writes the server's `mcp` leg.
//
// ⚠️ **Called on ENTRY to the answer tool, before its arguments are validated.** The
// fact being recorded is "this call reached the server", and a call rejected for a
// missing field still proves that.
//
// ⚠️ **One file per (session, leg), never one file per session.** The two legs are
// written by two different processes, so a single file is a lost-update race.
//
// ⚠️ **Threat model: a reach is evidence, not proof.** These are plain files under the
// user's own state directory with no signature and no ownership check. That is the
// correct bar for what this answers — "did this manager's answer command reach the
// route?" — and deliberately not a security boundary.
//
// A failure is returned for the caller to log and then ignored: a state-write error
// must never turn an answer into an error the manager reads as a denied permission.
func RecordAnswerReach(
	ctx context.Context,
	sessionID string,
	outcome string,
	now libtime.DateTime,
) error {
	return answerreach.RecordMCP(ctx, sessionID, outcome, now)
}

// RecordWrapperReach writes the `wrapper` leg — the record a manager's own answer
// command produces when its curl reached the wrapper's answer route.
//
// Only 404 and 409 write; every other status writes nothing and is not an error. See
// `answerreach.RecordWrapper` for the full contract, which is the deleted
// `scripts/answer-reach.py`'s.
func RecordWrapperReach(
	ctx context.Context,
	sessionID string,
	status int,
	now libtime.DateTime,
) (bool, string) {
	return answerreach.RecordWrapper(ctx, sessionID, status, now, nil)
}

// isBareAnswerReachID reports whether the id is safe to join into a path — one
// filename, no traversal.
func isBareAnswerReachID(sessionID string) bool { return answerreach.IsBareID(sessionID) }
