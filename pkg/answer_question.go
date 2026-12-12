// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"sort"
	"strings"
)

// answerKindFor reports the kind of the park a session holds, defaulting to a
// permission park when the session names none.
func answerKindFor(question *Question) AnswerKind {
	if question != nil && question.Kind != "" {
		return question.Kind
	}
	return AnswerKindPermission
}

// QuestionSelectionRefusal reports why an answer to a question park cannot be
// delivered, or "" when it can.
//
// Two shapes are refused, and both would otherwise report success for an answer
// the child can never consume.
//
// An allow with no selection: the child-side `questionVerdict` would marshal
// `{"answers": null}`, the child's schema check would reject it, and the worker
// would stay parked.
//
// A deny with neither a selection nor a message: a question park's deny is
// delivered by `verdictForMessage`, not `questionVerdict`, so the answers map
// never reaches the child — an empty message becomes the fixed
// `denied by claude-wrapper`, and the worker is told it was refused with no
// option and no provenance. That is the shape a manager's answer took before
// this existed (measured 2026-12-11: a manager answered an AskUserQuestion with
// `behavior: deny` plus `answers`, and the worker's tool_result was exactly
// `denied by claude-wrapper`).
func QuestionSelectionRefusal(
	kind AnswerKind,
	behavior string,
	answers map[string]string,
	message string,
) string {
	if kind != AnswerKindQuestion {
		return ""
	}
	switch behavior {
	case "allow", "":
		// An omitted behavior is the long-standing shape of an `answers`-only
		// answer: `verdictForAnswer` routes a question answer to `questionVerdict`
		// unless the behavior is `deny`, so the map is the selection. With no map
		// there is nothing to deliver, and the child's schema rejects
		// `answers: null` while this call reports success.
		if len(answers) == 0 {
			return "a question park needs `answers` keyed by question text — an answer " +
				"without a selection delivers `answers: null` and the worker stays parked"
		}
		return ""
	case "deny":
		if QuestionDenyMessage(kind, behavior, answers, message) == "" {
			return "a question park answered `deny` needs `answers` (the chosen label) or " +
				"`message` (the text the worker reads) — a bare deny delivers " +
				"`denied by claude-wrapper` with no option and no provenance prefix"
		}
		return ""
	default:
		// An unknown verdict carries no selection. Left through, it settles the
		// park and reports success while the child receives `answers: null`.
		return "a question park accepts `behavior` allow or deny (or `answers` alone) — " +
			"`" + behavior + "` carries no selection and the worker would stay parked"
	}
}

// QuestionDenyMessage is the text a question park's deny delivers.
//
// A question park answered `deny` takes the message arm: `verdictForAnswer`
// sends every deny to `verdictForMessage`, so `answers` is dropped there. The
// selection is therefore folded into the message, which is the only field the
// child's tool_result can carry.
//
// An explicit message wins, because a caller that supplied the text has already
// chosen its voice — the board path writes `Manager answer, via supervisor: …`
// itself and must not gain a second prefix. The synthesized form carries the
// manager prefix because `answer_permission` and `answer_pending` are
// manager-only surfaces: a worker cannot reach them, and the operator answers on
// the board instead.
func QuestionDenyMessage(
	kind AnswerKind,
	behavior string,
	answers map[string]string,
	message string,
) string {
	if kind != AnswerKindQuestion || behavior != "deny" {
		return message
	}
	if strings.TrimSpace(message) != "" {
		return message
	}
	if len(answers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(answers))
	for key := range answers {
		keys = append(keys, key)
	}
	// Sorted so a multi-question park renders the same labels in the same order
	// on every answer, rather than in Go's map iteration order.
	sort.Strings(keys)
	labels := make([]string, 0, len(keys))
	for _, key := range keys {
		if label := strings.TrimSpace(answers[key]); label != "" {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return ""
	}
	return ManagerPrefix + " " + strings.Join(labels, ", ")
}

// recordQuestionAnswerer writes the answer marker a child's hook reads to
// attribute the close to this manager.
//
// Only a question park needs it: a permission park's card close already records
// the answer, and a marker there would stamp the same answer twice. Best-effort
// by design — the answer has already landed, and a state-write failure must not
// turn it into an error the manager reads as a denied permission.
func (s *RosterToolServer) recordQuestionAnswerer(
	ctx context.Context,
	producerID string,
	answererSession string,
	kind AnswerKind,
) {
	if kind != AnswerKindQuestion {
		return
	}
	if err := WriteAnswerMarker(
		ctx, producerID, answererSession, AnswererKindManager, s.currentDateTime().Now(),
	); err != nil {
		log.Printf("WARNING: answer marker for %q failed: %v", producerID, err)
	}
}
