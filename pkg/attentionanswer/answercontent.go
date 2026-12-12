// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"fmt"
	"io"
)

// GateAnswererArm is the arm name `agents/gate-answerer.md` answers under. It must never answer
// a card in the operator's voice, so `--answer-text` is refused outright when it is the caller.
const GateAnswererArm = "supervisor:gate-answerer"

// AnswerTextRefusal explains why `--answer-text` must not run, or "" when it may.
//
// The answerer is posted as `answer.answerer`, and every carrier voices a `manager` answer as
// `Manager answer, via supervisor: …` and an `operator` one as the operator's. So the answerer
// must be stated, and the gate answerer — a manager's sub-agent — may only ever answer as
// `manager`: an `operator` answer from it would be a forged provenance claim.
func AnswerTextRefusal(answeredBy, answerer string, enabled bool) string {
	if !enabled {
		return "--answer-text is disabled while PICK_ANSWERING_ENABLED is false"
	}
	if answerer != "operator" && answerer != "manager" {
		return "--answer-text needs an explicit --answerer operator|manager"
	}
	if answeredBy == GateAnswererArm && answerer != "manager" {
		return "the gate answerer answers only as --answerer manager — it is never the operator"
	}
	return ""
}

// CmdAnswerContent answers a message item WITH its content, and reports whether a carrier
// delivered it.
//
// ⚠️ **No TARGET, on the permission branch's reasoning.** The store now holds what was said,
// and the attention-controller carries an answered card's content itself — typed into the
// asker's pane, or written as a resumed turn into a headless one. A TARGET line would invite a
// SendMessage on top, and the asker would receive the answer twice.
//
// ⚠️ **`answerer` is the party, not the arm.** A manager answering in its own voice writes
// `manager` onto the asker's marker, so the board's operator count is not inflated by answers
// the operator never gave.
func CmdAnswerContent(
	ctx context.Context,
	cfg Config,
	item Item,
	answeredBy, resolvedBy, answerText, answerer string,
	out io.Writer,
) int {
	itemID := item.ItemID
	if refusal := AnswerTextRefusal(answeredBy, answerer, cfg.PicksEnabled); refusal != "" {
		_, _ = fmt.Fprintf(out, "REFUSED: %s: %s\n", itemID, refusal)
		return 2
	}
	if resolvedBy == "" {
		resolvedBy = ResolvedSessionID()
	}
	answered, err := PostAnswer(ctx, cfg, itemID, answeredBy, resolvedBy, "",
		map[string]any{"kind": "text", "value": answerText, "answerer": answerer})
	if err != nil {
		return answerFailed(ctx, cfg, out, itemID, err, "deliver", answeredBy)
	}
	markerSession := ""
	if answerer == "manager" {
		markerSession = resolvedBy
	}
	_ = WriteAnswerMarker(cfg.StateDir, item.ProducerID, markerSession, answerer)

	status, carrier, reason := WaitForDelivery(
		ctx, cfg, itemID, answered.AnsweredAt, DeliveryWaitSeconds(),
	)
	stamp := fmt.Sprintf("%s at %s by %s", itemID, answered.AnsweredAt, answered.AnsweredBy)
	if status == "delivered" {
		_, _ = fmt.Fprintf(out, "ANSWERED: %s\n", stamp)
	} else {
		_, _ = fmt.Fprintf(out, "RECORDED: %s -- answer stored, NOT observed delivered\n", stamp)
	}
	if resolvedBy != "" {
		_, _ = fmt.Fprintf(out, "RESOLVED_BY: %s\n", resolvedBy)
	} else {
		_, _ = fmt.Fprintln(out,
			"RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved")
	}
	_, _ = fmt.Fprintf(out, "ANSWER: %s\n", answerText)
	return reportDelivery(out, status, carrier, reason)
}
