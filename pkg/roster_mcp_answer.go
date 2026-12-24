// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/bborbe/errors"
)

// answerArgs is the decoded body of an answer_permission call.
type answerArgs struct {
	AgentID   string            `json:"agent_id"`
	RequestID string            `json:"request_id"`
	Behavior  string            `json:"behavior"`
	Answers   map[string]string `json:"answers"`
	// Message is the text a deny delivers to the child. On a question-kind park it
	// is the only field that reaches the worker: a deny takes `verdictForMessage`,
	// so `answers` is dropped there and an empty message becomes the fixed
	// `denied by claude-wrapper`.
	Message string `json:"message"`
}

// answerPermission settles a parked permission request.
func (s *RosterToolServer) answerPermission(
	ctx context.Context,
	args json.RawMessage,
	sessionID string,
) (string, error) {
	// The reach is recorded on ENTRY, before the arguments are decoded. The fact
	// it records is "this session's answer command reached the route", and a call
	// refused for a missing field still proves that — which matters because the
	// coverage sentinel names no agent and would otherwise be rejected before
	// anything was written.
	s.recordAnswerReach(ctx, sessionID)

	body, err := decodeAnswerArgs(ctx, args)
	if err != nil {
		return "", err
	}
	if s.Supervisor == nil {
		return "", errors.Errorf(ctx, "answer_permission is not wired")
	}
	session, err := s.Supervisor.Get(ctx, body.AgentID)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read agent %s", body.AgentID)
	}
	kind := answerKindFor(session.Question)
	if refusal := QuestionSelectionRefusal(kind, body.Behavior, body.Answers, body.Message); refusal != "" {
		return "", errors.Errorf(ctx, "answer_permission refused: %s", refusal)
	}
	// The tier gate sits on the ANSWER, before Supervisor.Answer settles the park.
	// closeSettledCard is downstream of the answer, so gating the card close alone
	// would be too late: the answer has already settled the gate.
	//
	// ⚠️ The classification must be the park this answer settles. agent_id selects
	// the session whose Question is classified, but Supervisor.Answer targets
	// body.RequestID; a caller that sends one agent's id with another park's
	// request_id would have a manager-tier Question checked while an operator-tier
	// park was answered. RefuseSettledAnswer refuses on any mismatch so the
	// classified park IS the answered park — the same settle answer_pending and the
	// REST answer route apply, so the three surfaces cannot drift.
	if kind == AnswerKindPermission {
		if refusal := RefuseSettledAnswer(
			ctx, s.tierGuard(), session.Question, body.RequestID, body.AgentID,
		); refusal != "" {
			return "", errors.Errorf(ctx, "answer_permission refused: %s", refusal)
		}
	}
	// The card's current target is authoritative for who may answer NOW. A card
	// whose current target is the operator is never answerable by a manager tier.
	cardTarget, cardTargetFound, cardFailure := "", false, ""
	if kind == AnswerKindPermission {
		cardTarget, cardTargetFound, cardFailure = s.parkCardTarget(ctx, session)
	}
	if cardFailure != "" {
		// The target could not be read or is ambiguous: refusing is the fail-closed
		// direction, because an unreadable target cannot prove the card is not the
		// operator's.
		reason := fmt.Sprintf(
			"the card's current target could not be read (%s), so a manager tier cannot be confirmed as answerable",
			cardFailure,
		)
		s.logAnswerRefusal(session.ID, sessionID, "", reason)
		return "", errors.Errorf(ctx, "answer_permission refused: %s", reason)
	}
	if cardTargetFound && isOperatorTarget(cardTarget) {
		reason := fmt.Sprintf(
			"the card for worker %q is currently targeted at the operator, so no manager tier may answer it",
			session.ID,
		)
		s.logAnswerRefusal(session.ID, sessionID, "", reason)
		return "", errors.Errorf(ctx, "answer_permission refused: %s", reason)
	}
	// Resolve the manager tier that MUST answer this worker's park, and REFUSE a
	// caller that is not that tier. A spawner that answers is exactly the behaviour
	// this task exists to end, and an observation-only record let it continue
	// (measured 2026-12-01: three orphaned workers looping with
	// `answer_tier.allowed:false` beside `behavior:allow`). The expected tier is
	// woken by the attention store's manager-wake and answers on this same daemon,
	// which is what delivers it through the child's stdin — so refusing the
	// non-tier caller strands nothing.
	//
	// Option A: the escalated tier the card's current target names may answer once
	// the card is re-targeted (fleet, or the topic rung), and the resolver's
	// expected tier still may too. A card re-targeted to the operator was refused
	// above. A second answer is still refused by the pending registry, so one park
	// settles once.
	//
	// An unreadable owner is cannot-tell, never fleet: the answer is recorded only
	// from a live, registered manager session (goal, topic or fleet) read from local
	// state that does not need the vault index, never from the parked worker, and
	// refused when that local read fails.
	tier, tierReadFailure := s.answerTier(ctx, session.ID, sessionID)
	unconfirmed := tierReadFailure != "" ||
		tier.Tier == AnswerTierCannotTell ||
		tier.Expected == ""
	// acceptedVia names how the answer was accepted (for the audit log written
	// only AFTER the park is settled, so a second answer that fails to settle is
	// not logged as accepted a second time).
	acceptedVia, acceptedDetail := "", ""
	if unconfirmed {
		if tierReadFailure != "" {
			logTierProbeFailure(session.ID, tierReadFailure)
		}
		reason := tierReadFailure
		if reason == "" {
			reason = tier.Reason
		}
		if reason == "" {
			reason = "the owner tier could not be read"
		}
		if refusal := s.refuseUnconfirmedAnswer(ctx, session, sessionID, reason); refusal != "" {
			s.logAnswerRefusal(session.ID, sessionID, tier.Expected, refusal)
			return "", errors.Errorf(ctx, "answer_permission refused: %s", refusal)
		}
		acceptedVia, acceptedDetail = "cannot-tell", reason
	} else if tier.Mismatch() {
		if cardTargetFound && s.callerAnswersTarget(ctx, cardTarget, sessionID) {
			acceptedVia, acceptedDetail = "escalated", cardTarget
		} else {
			reason := fmt.Sprintf(
				"the expected tier for %q is %q (%s), not the caller %q — that tier is routed the park, and a spawner answer is the behaviour this task ends",
				session.ID, tier.Expected, tier.Tier, sessionID,
			)
			s.logAnswerRefusal(session.ID, sessionID, tier.Expected, reason)
			return "", errors.Errorf(ctx, "answer_permission refused: %s", reason)
		}
	}
	if err := s.Supervisor.Answer(ctx, body.AgentID, body.RequestID, Answer{
		Kind:     kind,
		Behavior: body.Behavior,
		// The selection is the answer for a question-kind park. Without it the
		// child-side `questionVerdict` marshals `{"answers": null}`, the child's
		// own schema check rejects it, and the worker stays parked while this call
		// reports success — the defect this field exists to remove.
		Answers: body.Answers,
		// The message is what a DENY delivers, and on a question park it is the
		// only channel that reaches the worker. `verdictForAnswer` routes every
		// deny to `verdictForMessage`, so `Answers` is dropped there; leaving this
		// empty is what made a manager's answer arrive as the bare literal
		// `denied by claude-wrapper`, with no option and no provenance prefix.
		Message: QuestionDenyMessage(kind, body.Behavior, body.Answers, body.Message),
	}); err != nil {
		return "", errors.Wrapf(ctx, err, "answer permission failed")
	}
	// The audit line is written only after the park settled: a second answer to
	// the same park fails above and must not be logged as accepted again.
	switch acceptedVia {
	case "cannot-tell":
		s.logAcceptedUnconfirmedAnswer(session.ID, sessionID, acceptedDetail)
	case "escalated":
		s.logAcceptedEscalatedAnswer(session.ID, sessionID, acceptedDetail)
	}
	// The settle instant, captured before the bookkeeping below so `latency_ms`
	// measures park-to-settle and excludes the post-settle work. ⚠️ It DOES include
	// the tier probe above, which must precede the refusal decision — enforcement
	// moves that latency onto the answer path by design.
	settledAt := s.currentDateTime().Now()
	// Record WHO answered, for the child's own hook to stamp on the close it
	// writes. The close line's `answerer_kind` has no other source: by the time
	// the hook runs, the answering keystroke is gone from the payload.
	s.recordQuestionAnswerer(ctx, session.ID, sessionID, kind)
	// The park is settled; close its attention card too, or the store keeps the
	// gate open and every manager keeps waking on it. Only a permission park has a
	// permission card.
	if kind == AnswerKindPermission {
		s.closeSettledCardAsync(ctx, session, body.Behavior, sessionID)
	}
	if s.Decider != nil && session.Question != nil {
		// The manager's answer carries the same `latency_ms` the timeout path writes.
		// `Question.RequestedAt` is stamped when this process registered the park, so the
		// park-to-answer interval is already in hand here; passing nil recorded the verdict
		// but dropped the only number the answer-speed reading is built from.
		// Measured 2026-11-19: 0 of 2,024 manager rows carried the field over 7 days while
		// 877 of 877 timeout rows did, so the goal's p90 clause had no producer at all.
		latency := int(settledAt.Time().Sub(session.Question.RequestedAt).Milliseconds())
		s.Decider.RecordSettled(
			ctx, body.AgentID, PolicyContext{Cwd: session.Cwd}, *session.Question,
			body.Behavior, DecidedByManager, "", &latency,
		)
	}
	// Deliberately no per-argument log line: the caller-supplied strings are
	// attacker-controlled and the decided_by record already carries the verdict.
	reply := map[string]any{
		"agent_id":   body.AgentID,
		"request_id": body.RequestID,
		"behavior":   body.Behavior,
	}
	// Additive: a probe that could not resolve the tier contributes no field, so
	// the reply keeps its old shape for a daemon started without the script.
	if tierReadFailure == "" {
		reply["answer_tier"] = tier
	}
	return marshalJSON(ctx, reply)
}

// decodeAnswerArgs decodes and validates the answer_permission body.
func decodeAnswerArgs(ctx context.Context, args json.RawMessage) (answerArgs, error) {
	var body answerArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return body, errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" || body.RequestID == "" {
		return body, errors.Errorf(ctx, "agent_id and request_id are required")
	}
	if body.Behavior != "allow" && body.Behavior != "deny" {
		return body, errors.Errorf(ctx, "behavior must be allow or deny, got %q", body.Behavior)
	}
	return body, nil
}

// recordAnswerReach records that this session's answer command reached the route.
//
// The caller's own id is the key, never the target agent: the record is about the
// session that can answer, and `answer-path-check.py` looks it up by the session
// it is gating. A write failure is logged and dropped — it must not turn an
// answer into an error the manager reads as a denied permission.
func (s *RosterToolServer) recordAnswerReach(ctx context.Context, sessionID string) {
	if err := RecordAnswerReach(ctx, sessionID, "mcp-answer-permission", s.currentDateTime().Now()); err != nil {
		// %q, not %s: the id reaches this from a request header, so a newline in it
		// would let a caller forge a log line. %q escapes every control character,
		// which is the fix; gosec's taint analysis flags the sink regardless of the
		// verb, so the finding is a false positive once the escaping is in place.
		//nolint:gosec // G706: %q escapes control characters, so no log line can be forged.
		log.Printf("WARNING: answer reach record for %q failed: %v", sessionID, err)
	}
}

// logTierProbeFailure records a tier probe that could not run. A probe that
// cannot run is cannot-tell: the answer is accepted only from a live registered
// manager session (refuseUnconfirmedAnswer), never from the parked worker.
func logTierProbeFailure(sessionID string, failure string) {
	// %q on both operands: the failure text can carry caller-derived detail, so
	// escaping it is what stops a forged log line. gosec's taint analysis flags
	// the sink regardless of the verb, so the directive records the escaping
	// rather than narrowing the rule.
	//nolint:gosec // G706: %q escapes control characters, so no log line can be forged.
	log.Printf("WARNING: answer-tier probe for %q unavailable: %q", sessionID, failure)
}

// parkCardTarget returns the attention card's current target for the park this
// answer settles. A missing board or no matching card yields ("", false, ""): the
// caller then falls back to the resolver's verdict. An unreadable board or more
// than one matching card yields a non-empty failure, which the caller refuses on
// (fail closed: an unreadable target cannot prove the card is not the operator's).
func (s *RosterToolServer) parkCardTarget(
	ctx context.Context,
	session *Session,
) (string, bool, string) {
	if s.Board == nil || session == nil || session.Question == nil {
		return "", false, ""
	}
	items, err := s.Board.Open(ctx)
	if err != nil {
		return "", false, fmt.Sprintf("the attention board could not be read: %v", err)
	}
	cards := settledCards(items, session.ID, session.Question)
	switch {
	case len(cards) == 0:
		return "", false, ""
	case len(cards) > 1:
		return "", false, fmt.Sprintf(
			"the park matches %d open permission cards, so the current target is ambiguous", len(cards))
	}
	return strings.TrimSpace(cards[0].Target), true, ""
}

// isOperatorTarget reports whether the target is the operator's own board. An
// empty target reads as the operator, the store's own fail-open direction.
func isOperatorTarget(target string) bool {
	return target == "" || target == "operator"
}

// logAnswerRefusal records a refused answer with the worker, caller, expected
// tier and reason. Refusals return before the answer is written, so this log line
// is the only record they leave.
func (s *RosterToolServer) logAnswerRefusal(worker, caller, expectedTier, reason string) {
	//nolint:gosec // G706: %q escapes control characters, so no log line can be forged.
	s.answerLogf(
		"WARNING: answer_permission refused: worker=%q caller=%q expected_tier=%q reason=%q",
		worker, caller, expectedTier, reason,
	)
}

// logAcceptedUnconfirmedAnswer records an answer accepted while the owner tier
// could not be read (cannot-tell): caller, worker and reason.
func (s *RosterToolServer) logAcceptedUnconfirmedAnswer(worker, caller, reason string) {
	//nolint:gosec // G706: %q escapes control characters, so no log line can be forged.
	s.answerLogf(
		"answer_permission accepted on cannot-tell: worker=%q caller=%q reason=%q",
		worker, caller, reason,
	)
}

// logAcceptedEscalatedAnswer records an answer accepted because the caller is the
// manager the card's current target names.
func (s *RosterToolServer) logAcceptedEscalatedAnswer(worker, caller, target string) {
	//nolint:gosec // G706: %q escapes control characters, so no log line can be forged.
	s.answerLogf(
		"answer_permission accepted on escalated card target: worker=%q caller=%q target=%q",
		worker, caller, target,
	)
}

// answerLogf writes an answer-path audit line through the injected logger, or
// log.Printf when none is wired.
func (s *RosterToolServer) answerLogf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// closeSettledCardAsync closes the attention card of a settled permission park.
//
// Best-effort and off the critical path: the answer has landed, so a slow or down
// store must never delay or fail the reply. The close is detached from the
// request context so a returned call does not cancel it mid-flight.
func (s *RosterToolServer) closeSettledCardAsync(
	ctx context.Context,
	session *Session,
	behavior string,
	sessionID string,
) {
	// The answered park, copied out before the goroutine runs: the close matches
	// the card on this request id, so it must be the park the answer settled and
	// not whatever the session reports once the answer has landed.
	var settled *Question
	if session.Question != nil {
		copied := *session.Question
		settled = &copied
	}
	go func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeSettledCardTimeout)
		defer cancel()
		s.closeSettledCard(closeCtx, session.ID, settled, behavior, sessionID)
	}()
}
