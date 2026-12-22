// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// FetchItem reads one attention item.
func FetchItem(ctx context.Context, cfg Config, itemID string) (Item, error) {
	var item Item
	err := getJSON(ctx, cfg, cfg.StoreURL+"/api/1.0/attention/"+itemID, &item)
	return item, err
}

// CmdAnswer answers one card: the mirror branch for a Stop-hook card the store never held,
// the permission branch for a permission-class item, and the message branch (a bare settle or
// an `--answer-text` content answer) for a message-class item.
func CmdAnswer(
	ctx context.Context,
	cfg Config,
	registry []RegistryEntry,
	itemID, answeredBy, resolvedBy, decision, answerText, answerer string,
	out io.Writer,
) int {
	item, err := FetchItem(ctx, cfg, itemID)
	if err != nil {
		var status *StatusError
		if !asStatus(err, &status) || status.Code != 404 {
			if asStatus(err, &status) {
				_, _ = fmt.Fprintf(out, "FAILED: store returned %d for %s\n", status.Code, itemID)
				if explanation := StoreExplanation(status.Body); explanation != "" {
					_, _ = fmt.Fprintf(out, "REASON: %s\n", explanation)
				}
			} else {
				return storeFailure(ctx, cfg, err, out)
			}
			return 1
		}
		return cmdAnswerMirror(ctx, cfg, registry, itemID, answeredBy, resolvedBy, out)
	}

	switch item.AnswerMechanism {
	case "permission":
		return CmdAnswerPermission(ctx, cfg, item, answeredBy, resolvedBy, decision, answerText, out)
	case "message":
		// fall through to the message branch below
	default:
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s is %s-class; it asks nothing, so there is nothing to route\n",
			itemID, item.AnswerMechanism)
		return 2
	}

	// A message-class card carrying an operator-reserved form or action is the operator's to
	// settle. Checked HERE, before either branch writes, so the bare settle and the text
	// answer are closed by one gate rather than only the one a live breach happened to use.
	if refusal := OperatorReservedPayloadRefusal(item, answeredBy); refusal != "" {
		_, _ = fmt.Fprintf(out, "REFUSED: %s: %s\n", itemID, refusal)
		return 2
	}

	if answerText != "" {
		return CmdAnswerContent(ctx, cfg, item, answeredBy, resolvedBy, answerText, answerer, out)
	}

	fields, refusal := MessageAnswerFields(item, decision)
	if refusal != "" {
		_, _ = fmt.Fprintf(out, "REFUSED: %s: %s\n", itemID, refusal)
		return 2
	}
	// A bare settle by a lower arm stores nothing AND delivers nothing: this branch's
	// delivery is the CALLER's SendMessage, and only the operator's relay has words to send.
	if len(fields) == 0 && !IsOperatorArm(answeredBy) {
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s is message-class and this arm gave no answer — pass --decision "+
				"<%s|option label> or --answer-text TEXT. A bare settle stores no answer, "+
				"which downstream cannot tell from an answer that was lost.\n",
			itemID, strings.Join(Decisions, "|"))
		return 2
	}
	if resolvedBy == "" {
		resolvedBy = ResolvedSessionID()
	}
	var answerBody map[string]any
	if value, ok := fields["answer"].(map[string]any); ok {
		answerBody = value
	}
	answerDecision, _ := fields["decision"].(string)
	answered, postErr := PostAnswer(ctx, cfg, itemID, answeredBy, resolvedBy, answerDecision, answerBody)
	if postErr != nil {
		var status *StatusError
		if asStatus(postErr, &status) && status.Code == 409 {
			// 409 covers more than one failure; only the body's code says which, and either
			// way this arm did not win, so it must not route.
			_, _ = fmt.Fprintln(out,
				AnswerConflictLine(itemID, StoreErrorCode(status.Body), "send", answeredBy))
		} else if asStatus(postErr, &status) {
			_, _ = fmt.Fprintf(out, "FAILED: store returned %d for %s\n", status.Code, itemID)
		} else {
			return storeFailure(ctx, cfg, postErr, out)
		}
		return 1
	}

	_, _ = fmt.Fprintf(out, "ANSWERED: %s at %s by %s\n",
		itemID, answered.AnsweredAt, answered.AnsweredBy)
	if resolvedBy != "" {
		_, _ = fmt.Fprintf(out, "RESOLVED_BY: %s\n", resolvedBy)
	} else {
		_, _ = fmt.Fprintln(out,
			"RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved")
	}
	// Tell the asking session's own hook WHO answered, written AFTER the store accepted the
	// answer: a marker for an answer that failed to land would attribute a question nobody
	// answered. The party is derived from the arm, never hardcoded.
	answererSession, answererKind := AnswererForArm(answeredBy, resolvedBy)
	_ = WriteAnswerMarker(cfg.StateDir, item.ProducerID, answererSession, answererKind)
	answerValue := answerDecision
	if value, ok := answerBody["value"].(string); ok && value != "" {
		answerValue = value
	}
	// A bare settle (an operator's card with no answer to carry) records the settle and has
	// nothing to deliver: an empty text is not a delivery failure.
	delivered := true
	if answerValue != "" {
		var deliveryWhy string
		delivered, deliveryWhy = DeliverMessageAnswer(ctx, cfg, item, answerValue)
		if delivered {
			_, _ = fmt.Fprintf(out, "DELIVERED: %s\n", item.ProducerID)
		} else {
			_, _ = fmt.Fprintf(out, "DELIVERY_FAILED: %s\n", deliveryWhy)
			_, _ = fmt.Fprintf(out,
				"RETRY: claude-wrapper deliver-message --session-id %s --text %s\n",
				item.ProducerID, ShellQuote(MessageDeliveryText(item, answerValue)))
		}
	}
	PrintFinality(itemID, out)
	if delivered {
		// The command delivered the answer itself; a TARGET line here would invite the
		// caller to message the same session a second time.
		return 0
	}
	_, _ = fmt.Fprintln(out, TargetLine(item.ProducerID, registry))
	return 1
}

// cmdAnswerMirror answers a Stop-hook card the store never held. Nothing is POSTed — the
// caller delivers the answer straight to the producing session, which is what TARGET is for.
func cmdAnswerMirror(
	ctx context.Context,
	cfg Config,
	registry []RegistryEntry,
	itemID, answeredBy, resolvedBy string,
	out io.Writer,
) int {
	gate, found := MirrorGateFor(cfg.StateDir, itemID)
	if !found {
		_, _ = fmt.Fprintf(out,
			"FAILED: %s is neither a store item nor an open event-log card\n", itemID)
		return 1
	}
	if gate.SessionID == "" {
		_, _ = fmt.Fprintf(out, "FAILED: %s carries no producing session\n", itemID)
		return 1
	}
	if gate.Kind == "permission" {
		// Never relay a verdict for another session's parked gate: a SendMessage carrying
		// `--decision allow` is permission laundering even when the action looks small.
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s is a permission card; a relay cannot release another session's "+
				"parked gate\n", itemID)
		return 2
	}
	if gate.Kind != "question" {
		// Only `question` is a card here. Every other kind is a turn record — an `idle` line
		// names no ask — so there is nothing to answer.
		kind := gate.Kind
		if kind == "" {
			kind = "typeless"
		}
		_, _ = fmt.Fprintf(out, "FAILED: %s is a %s record, not a card\n", itemID, kind)
		return 1
	}
	// The marker goes down only for a card that can actually be DELIVERED to. A mirror has no
	// store write to wait on, so deliverability is the equivalent gate — and `ANSWERED:` would
	// be a state claim this branch has not established.
	name, reason := ResolveTarget(gate.SessionID, registry)
	if name == "" {
		_, _ = fmt.Fprintf(out, "UNDELIVERABLE: %s\n", reason)
		return 0
	}
	if resolvedBy == "" {
		resolvedBy = ResolvedSessionID()
	}
	mirrorSession, mirrorKind := AnswererForArm(answeredBy, resolvedBy)
	_ = WriteAnswerMarker(cfg.StateDir, gate.SessionID, mirrorSession, mirrorKind)
	_, _ = fmt.Fprintf(out, "ANSWERED: %s (no store record)\n", itemID)
	PrintFinality(itemID, out)
	_, _ = fmt.Fprintf(out, "TARGET: %s\n", name)
	return 0
}
