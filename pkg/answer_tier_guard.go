// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// PermissionTierGuard classifies a parked prompt's permission tier through
// `pkg/permissiontier` — the Go port of claude-supervisor's one classifier.
//
// ⚠️ THIS IS THE ANSWER PATH. Before this guard, `answer_permission` settled any
// park a manager sent it, whatever its tier, and `closeSettledCard` recorded the
// answer as `answered_by: supervisor`. A manager could therefore settle an
// operator-tier gate and the card read as answered — the SC3 safety-control
// breach. `212be5e` gated only the attention-watch arm; this is the
// claude-wrapper arm.
//
// ⚠️ It CALLS the classifier; it does not re-derive the verdict. The tier, the
// form and the allowlist are `pkg/permissiontier`'s facts. A second implementation
// here would be the two-counters defect this repo refuses everywhere else: the
// day the classifier changes, the two disagree with no error on either.
//
// ⚠️ It is the ONE guard behind every answer surface: `answer_permission` (the
// roster MCP tool), `answer_pending` (the MCP tool `MCPToolServer` serves) and
// the REST `answer` route. It is a plain value rather than a method so the two
// surfaces that hold no *Question of their own — `answer_pending` and the REST
// route — can reach the same classification instead of re-deriving it or
// skipping it.
//
// Every branch refuses: a prompt that names no tool, and every `operator` or
// unknown verdict. A guard that failed open would let exactly the operator-tier
// gate it exists to protect be answered by a lower tier.
type PermissionTierGuard struct {
	// Entries is the manager allowlist the classifier matches. Empty is the
	// fail-closed reading — nothing is `allowlist`, so every call is `manager` or
	// `operator` — and the classifier's own `operator` verdicts still refuse.
	Entries []permissiontier.AllowlistEntry
	// Recorder persists an operator-tier refusal against the park it refused, so the
	// timeout denial can name its cause. Nil records nothing — the refusal text is
	// still returned, so a guard without a recorder behaves exactly as before.
	Recorder RefusalRecorder
}

// RefuseSettledAnswer returns a non-empty refusal when the answer a caller is
// about to post must not settle the park it names, or "" when the answer is
// safe to post.
//
// It is the shared settle every answer surface funnels through, so the three
// cannot drift in what they gate:
//
//   - no park at all passes: there is no gate to classify, and the answer path
//     decides (it fails on a missing request). Refusing there would strand a
//     legitimate answer to a park this process no longer holds;
//   - a park whose request id is not the one being answered refuses — a caller
//     that sends one park's id with another's request id would have a
//     manager-tier Question classified while an operator-tier park was answered;
//   - a non-permission park (an AskUserQuestion) passes: the tier guard
//     classifies permission gates, and gating a selection here would refuse an
//     answer no arm has ever been tier-checked for;
//   - a permission park is classified by guard, and an operator-tier verdict
//     refuses.
func RefuseSettledAnswer(
	ctx context.Context,
	guard PermissionTierGuard,
	question *Question,
	requestID string,
	sessionID string,
) string {
	if question == nil {
		// No park to classify: there is no operator-tier gate here, and the answer
		// path decides (it fails on a missing request). Refusing would strand a
		// legitimate answer to a park this process no longer holds.
		return ""
	}
	if question.RequestID != requestID {
		return fmt.Sprintf(
			"request_id %q does not match the parked prompt on session %q, so its tier cannot be verified",
			requestID, sessionID,
		)
	}
	kind := question.Kind
	if kind == "" {
		// An empty kind is a pre-`kind` registration, which only ever carried
		// permission parks — `answerKindFor` defaults to permission for the same
		// reason.
		kind = AnswerKindPermission
	}
	if kind != AnswerKindPermission {
		return ""
	}
	return guard.Refusal(ctx, question, sessionID)
}

// Refusal runs the probe for a parked permission prompt and returns its refusal
// text, or "" when the prompt is safe for a manager to answer.
func (g PermissionTierGuard) Refusal(
	ctx context.Context,
	question *Question,
	sessionID string,
) string {
	if question == nil {
		// No park to classify: there is no operator-tier gate here, and the answer
		// path decides (it fails on a missing question). Refusing would strand a
		// legitimate answer to a park this process no longer holds.
		return ""
	}
	tool := strings.TrimSpace(question.ToolName)
	if tool == "" {
		return "the parked prompt names no tool, so its tier cannot be classified"
	}
	verdict := permissiontier.TierFor(tool, question.Input, g.Entries, permissiontier.Context{})
	switch verdict.Tier {
	case "manager", "allowlist":
		return ""
	default:
		// `operator`, and any unknown value, refuse: the allowlist is explicit, so a
		// tier this guard does not recognise is treated as the operator's.
		reason := strings.TrimSpace(verdict.Reason)
		if reason == "" {
			reason = "tier " + verdict.Tier
		}
		form := ""
		if verdict.Form != nil {
			form = *verdict.Form
		}
		// The refusal is written against the park before it is returned: the caller
		// only ever hands the text back to a manager, so without this the refusal
		// leaves no record and the timeout denial cannot tell a refused park from
		// one that reached nobody.
		if g.Recorder != nil {
			_ = g.Recorder.RecordRefusal(ctx, RefusalRecord{
				TS:        time.Now(),
				GateID:    question.RequestID,
				SessionID: sessionID,
				Tool:      tool,
				Tier:      verdict.Tier,
				Form:      form,
				Reason:    reason,
			})
		}
		return fmt.Sprintf(
			"operator-tier gate (%s) — a manager must not settle it; it stays on the attention board for the operator",
			reason,
		)
	}
}

// tierGuard is the guard this server's answer_permission path applies.
//
// It exists so the roster server keeps ONE source for its classifier inputs
// (Entries) while the classification itself lives in PermissionTierGuard, which
// the surfaces that hold no *RosterToolServer can also reach.
func (s *RosterToolServer) tierGuard() PermissionTierGuard {
	return PermissionTierGuard{
		Entries:  s.PermissionTierEntries,
		Recorder: s.TierRefusalRecorder,
	}
}

// permissionTierRefusal is the answer_permission call site's entry point.
func (s *RosterToolServer) permissionTierRefusal(
	ctx context.Context,
	question *Question,
) string {
	// No session id on this path: the wrapper is not reached from an answer call.
	// The refusal record still carries the gate id, tier and form.
	return s.tierGuard().Refusal(ctx, question, "")
}
