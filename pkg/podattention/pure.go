// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package podattention renders and judges an attention-store item.
//
// This is the first slice of `scripts/pod-attention.py`: the answer and verdict
// shaping, which is pure. The store client, the TTL handling and the two commands
// (`ask`, `gate`) follow in their own slice, so the `.py` stays until they land.
package podattention

import (
	"fmt"
	"strings"
)

// Decisions is every decision a permission-class item may carry.
//
// Mirrored from the Python's module constant, which is itself mirrored from the Go
// permission-answer hook in `bborbe/attention-controller` — the pod and the in-pane
// hook must not disagree about what releases a gate.
var Decisions = []string{"allow", "deny"}

// pyRepr renders a value the way Python's `!r` does for the types this package sees.
//
// ⚠️ **Single quotes, and a bare `None`.** The refusal reasons are compared verbatim
// against the Python's output in the parity fixture, and Go's `%q` would produce
// `"open"` where the Python produces `'open'` — a diff that looks cosmetic and is a
// behaviour change for every caller that greps the reason.
func pyRepr(value any) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return "'" + strings.ReplaceAll(text, "'", `\'`) + "'"
	}
	return fmt.Sprint(value)
}

// pyStr renders a value the way Python's `str()` does for the types this package sees.
func pyStr(value any) string {
	if value == nil {
		return "None"
	}
	if flag, ok := value.(bool); ok {
		if flag {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(value)
}

// DescribeOne renders one `answer` / `answers` entry, or nil when it carries no kind.
func DescribeOne(answer map[string]any) *string {
	kind, _ := answer["kind"].(string)
	if kind == "" {
		return nil
	}
	if values, ok := answer["values"].([]any); ok && len(values) > 0 {
		rendered := make([]string, 0, len(values))
		for _, value := range values {
			rendered = append(rendered, pyStr(value))
		}
		out := kind + ": " + strings.Join(rendered, ", ")
		return &out
	}
	value, _ := answer["value"].(string)
	if value != "" {
		out := kind + ": " + value
		return &out
	}
	return &kind
}

// DescribeAnswer renders the stored answer, or nil when the item carries no answer
// content.
//
// ⚠️ **`answer` and `answers` are both read, in that order of precedence: `answers`
// first.** A single-question item uses `answer` and a multi-question item uses
// `answers`; they are mutually exclusive by construction, so a reader stopping at one
// is reading half the schema. `decision` is deliberately NOT read — that is a
// permission item's verdict, and folding it in would blur the distinction `Verdict`
// exists to draw.
func DescribeAnswer(item map[string]any) *string {
	if answers, ok := item["answers"].([]any); ok && len(answers) > 0 {
		rendered := make([]string, 0, len(answers))
		for _, entry := range answers {
			answer, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			described := DescribeOne(answer)
			if described == nil {
				continue
			}
			question := pyStr(answer["question"])
			rendered = append(rendered, question+": "+*described)
		}
		if len(rendered) > 0 {
			out := strings.Join(rendered, "; ")
			return &out
		}
	}
	answer, ok := item["answer"].(map[string]any)
	if !ok {
		return nil
	}
	return DescribeOne(answer)
}

// Verdict is a permission-class item's judgement: whether it releases a gate, the
// decision, and the reason either way.
type Verdict struct {
	// OK is true only when all three conditions hold.
	OK bool
	// Decision is "allow" or "deny" when OK, and "" otherwise.
	Decision string
	// Reason is the human-readable why, matching the Python's wording verbatim.
	Reason string
}

// Judge returns the verdict for an item.
//
// ⚠️ **All three conditions are load-bearing, and the third is the legitimacy basis:**
// a gate releases only on an answer an ARM delivered. Dropping the `resolved_by` test
// would let any store write that happens to carry `state: answered` release a gate,
// which is the failure the hook and the pod are mirrored to prevent.
func Judge(raw any) Verdict {
	// ⚠️ The parameter is `any`, not `map[string]any`: the store can return a non-object
	// (the Python guards with `isinstance(item, dict)`), and that case has its own
	// refusal reason. Typing it as a map would make the guard unreachable.
	item, ok := raw.(map[string]any)
	if !ok || item == nil {
		return Verdict{Reason: "the store returned no item object"}
	}
	state := item["state"]
	if state != "answered" {
		return Verdict{Reason: fmt.Sprintf("state is %s, not 'answered'", pyRepr(state))}
	}
	decision := item["decision"]
	if decision == nil || decision == "" {
		return Verdict{Reason: "the item carries no decision, so there is nothing to settle"}
	}
	text, ok := decision.(string)
	if !ok || !contains(Decisions, text) {
		return Verdict{Reason: fmt.Sprintf("decision %s is not one of %s",
			pyRepr(decision), strings.Join(Decisions, "/"))}
	}
	resolvedBy, ok := item["resolved_by"].(string)
	if !ok || resolvedBy == "" {
		return Verdict{Reason: "the item carries no resolved_by, so no arm delivered this " +
			"answer, and a permission gate releases only on an arm answer"}
	}
	return Verdict{OK: true, Decision: text,
		Reason: fmt.Sprintf("answered by arm %s", pyRepr(resolvedBy))}
}

// contains reports whether values holds target.
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
