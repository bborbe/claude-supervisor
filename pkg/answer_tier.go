// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// answerTierProbeTimeout bounds the observation on the answer path. The answer has
// already landed when this runs, so a slow probe must delay the REPLY by at most
// this much — and a timeout is a read failure (cannot-tell), never a refusal.
const answerTierProbeTimeout = 10 * time.Second

// DefaultAnswerTierScript resolves the manager tier a worker's park must be
// answered by. It lives beside permission-tier.py and answer-path-check.py — the
// same claude-supervisor scripts directory the other answer-path probes read.
//
// ⚠️ Legacy fallback only: the Python script it names was deleted when the
// resolver was ported to Go, and the live path is the in-process AnswerTier
// resolver. This constant is kept for ExecAnswerTierResolver callers that still
// wire a script path.
const DefaultAnswerTierScript = "~/.claude/plugins/marketplaces/claude-supervisor/scripts/answer-tier.py"

// AnswerTier is the answer-tier resolver's verdict: which manager session must answer a
// worker's park, and whether the caller is that session.
//
// ⚠️ **It is an OBSERVATION, not a gate.** Refusing the spawner here would strand
// the worker on the 15-minute deny until the answer path can deliver a
// non-spawner answer through the spawning daemon's stdin — the routing this
// resolver exists to make possible, not to presuppose. So `answer_permission`
// records the expected tier and a mismatch, and still settles the park.
type AnswerTier struct {
	// Allowed reports whether Answerer is the Expected tier.
	Allowed bool `json:"allowed"`
	// Expected is the session id of the manager that must answer, or "" when the
	// tier could not be resolved.
	Expected string `json:"expected"`
	// Tier is `goal`, `topic`, `spawner`, `fleet`, or `cannot-tell`.
	Tier string `json:"tier"`
	// Answerer is the session id that called answer_permission.
	Answerer string `json:"answerer"`
	// Reason is the resolver's own explanation.
	Reason string `json:"reason"`
}

// Mismatch reports whether the answerer is a DEFINITELY different session from a
// resolved expected tier. A cannot-tell verdict is not a mismatch: the caller
// must not act on a tier it could not read.
func (t AnswerTier) Mismatch() bool {
	return !t.Allowed && t.Expected != "" && t.Tier != AnswerTierCannotTell
}

// AnswerTierCannotTell is the tier value the resolver uses when it cannot read
// the chain. It is never a refusal.
const AnswerTierCannotTell = "cannot-tell"

// AnswerTierSpawner is the tier value the resolver uses for a worker with no task
// file whose spawn ledger row names a live spawner. The vault cannot name an owner
// for such a worker, but the spawn edge can, and it is the one input constant across
// every park the worker raises.
const AnswerTierSpawner = "spawner"

// AnswerTierFleet is the tier value the resolver uses when no goal or topic manager
// keeps the worker. It is a FALLBACK, not a measurement of ownership: `resolve()`
// answers it for a row no goal or topic manager keeps, when the goal/topic rung is
// not live, and for a worker with no task row whose spawn ledger row is missing,
// carries no spawner, names a dead spawner, or could not be read. It therefore never
// proves the fleet tier is the right answer — only that the chain above it produced
// none.
const AnswerTierFleet = "fleet"

// AnswerTierResolver resolves the manager tier a worker's park must be answered by.
type AnswerTierResolver interface {
	// Resolve returns the verdict and, separately, a read-failure reason. An empty
	// reason means the probe ran and produced a verdict; a non-empty one means the
	// tier could not be resolved at all, and the caller must treat that as
	// cannot-tell — never as a refusal, which would strand the worker.
	Resolve(ctx context.Context, worker, answerer string) (AnswerTier, string)
}

// ExecAnswerTierResolver runs answer-tier.py through the daemon's script runner.
type ExecAnswerTierResolver struct {
	Scripts ScriptRunner
	Script  string
}

// Resolve implements AnswerTierResolver.
func (r ExecAnswerTierResolver) Resolve(
	ctx context.Context,
	worker string,
	answerer string,
) (AnswerTier, string) {
	if r.Scripts == nil {
		return AnswerTier{}, "the answer-tier probe is not wired"
	}
	if strings.TrimSpace(r.Script) == "" {
		return AnswerTier{}, "the answer-tier probe path is not configured"
	}
	result, err := r.Scripts.RunScript(
		ctx, openPython, r.Script, "--worker", worker, "--answerer", answerer,
	)
	if err != nil {
		return AnswerTier{}, fmt.Sprintf("the answer-tier probe could not run: %v", err)
	}
	// The probe exits 0 (allowed) or 1 (not allowed), both carrying JSON. A
	// malformed call exits 2 with no JSON, which the decode below reports as
	// cannot-tell rather than as a refusal.
	var out AnswerTier
	if err := json.Unmarshal([]byte(result.Stdout), &out); err != nil {
		return AnswerTier{}, "the answer-tier probe returned unparseable output"
	}
	return out, ""
}

// answerTier resolves the expected tier for one worker. An unwired probe returns
// a read-failure reason rather than an empty verdict, so the caller degrades to
// cannot-tell instead of reading a zero AnswerTier as a real answer.
func (s *RosterToolServer) answerTier(
	ctx context.Context,
	worker string,
	answerer string,
) (AnswerTier, string) {
	if s.AnswerTier != nil {
		probeCtx, cancel := context.WithTimeout(ctx, answerTierProbeTimeout)
		defer cancel()
		return s.AnswerTier.Resolve(probeCtx, worker, answerer)
	}
	if strings.TrimSpace(s.AnswerTierScript) == "" {
		return AnswerTier{}, "the answer-tier probe path is not configured"
	}
	probeCtx, cancel := context.WithTimeout(ctx, answerTierProbeTimeout)
	defer cancel()
	return ExecAnswerTierResolver{Scripts: s.Scripts, Script: s.AnswerTierScript}.Resolve(
		probeCtx, worker, answerer,
	)
}
