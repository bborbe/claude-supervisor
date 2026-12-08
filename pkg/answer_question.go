// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
)

// answerKindFor reports the kind of the park a session holds, defaulting to a
// permission park when the session names none.
func answerKindFor(question *Question) AnswerKind {
	if question != nil && question.Kind != "" {
		return question.Kind
	}
	return AnswerKindPermission
}

// questionSelectionRefusal reports why an allow on a question park cannot be
// delivered, or "" when it can.
//
// A question allow with no selection is the defect this route exists to remove,
// one step later: the child-side `questionVerdict` would marshal
// `{"answers": null}`, the child's schema check would reject it, and the worker
// would stay parked while this call reported success. Refusing here makes that
// visible to the manager instead of silently re-creating it.
func questionSelectionRefusal(
	kind AnswerKind,
	behavior string,
	answers map[string]string,
) string {
	if kind != AnswerKindQuestion || behavior != "allow" {
		return ""
	}
	if len(answers) == 0 {
		return "a question park needs `answers` keyed by question text — an allow " +
			"without a selection delivers `answers: null` and the worker stays parked"
	}
	return ""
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
