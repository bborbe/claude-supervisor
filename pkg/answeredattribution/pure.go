// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answeredattribution decides whether a stored attention answer actually
// answers, and who it can be attributed to.
package answeredattribution

import "fmt"

// The item states the store writes.
const (
	Open     = "open"
	Answered = "answered"
	Closed   = "closed"
)

// The verdicts `Classify` returns.
const (
	Attributed   = "attributed"
	Unattributed = "unattributed"
	Automated    = "automated"
	Nothing      = "nothing"
	Declined     = "declined"
	Hidden       = "hidden"
)

// AnsweredClient is the store-read client record, or nil when the item carries none.
//
// ⚠️ **A non-dict is treated as absent rather than iterated:** a malformed value must not
// raise in a sweep, and it must not be read as evidence either.
func AnsweredClient(item map[string]any) map[string]any {
	client, ok := item["answered_client"].(map[string]any)
	if !ok {
		return nil
	}
	return client
}

// WasActedOn reports whether the record carries an act, rather than a state alone.
//
// ⚠️ **An act is not a release.** A close *is* a move — the board's Acknowledge control
// closes an item and stamps the arm that did it, leaving `answered_at` unset because
// nothing is routed back — so `closed` + `answered_by` stays an act here. What it is not
// is a *release*: that distinction lives in `Classify`, because treating a clear as an
// answer opens a gate nobody opened.
func WasActedOn(item map[string]any) bool {
	if actedOn(item["answered_at"]) {
		return true
	}
	state, _ := item["state"].(string)
	return actedOn(item["answered_by"]) && (state == Answered || state == Closed)
}

// actedOn reports whether a field carries a truthy value, Python-style.
func actedOn(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	case bool:
		return typed
	case float64:
		return typed != 0
	}
	return true
}

// AnswerKind is the kind the operator's answer took, or "" when the item carries none.
//
// ⚠️ **Two fields carry it and they are mutually exclusive by construction:** `answer`
// holds a single-question item's content and `answers` holds a multi-question item's. A
// multi-question item reads as `skip`/`hidden` only when EVERY unit carries that kind — a
// card with one tab answered and one hidden is not a whole-card close, and reporting it as
// one would swallow the tab the operator actually answered.
func AnswerKind(item map[string]any) string {
	if units, ok := item["answers"].([]any); ok && len(units) > 0 {
		kinds := map[string]bool{}
		for _, unit := range units {
			if entry, ok := unit.(map[string]any); ok {
				kind, _ := entry["kind"].(string)
				kinds[kind] = true
			}
		}
		if len(kinds) == 1 {
			for kind := range kinds {
				return kind
			}
		}
		return ""
	}
	if answer, ok := item["answer"].(map[string]any); ok {
		kind, _ := answer["kind"].(string)
		return kind
	}
	return ""
}

// Verdict is `Classify`'s answer: the verdict and a short reason a sweep can print.
type Verdict struct {
	Verdict string
	Reason  string
}

// Classify returns the verdict and reason for one item — the single rule every caller
// uses.
func Classify(item map[string]any) Verdict {
	if state, _ := item["state"].(string); state == Open {
		// ⚠️ **An OPEN item is a live gate — EXCEPT a HELD card, which is an answer
		// recorded and awaiting delivery.** The two shapes are told apart by the
		// store's own `answer_delivery` marker, not by the stale answer fields:
		//   - HELD (state open + answered_at set, answer_delivery != failed_returned) —
		//     the operator's live answer, delivery pending: fall through to the
		//     attribution rules below so the polling producer reads ANSWERED.
		//   - REOPENED after a failed delivery (`answer_delivery == "failed_returned"`,
		//     or no answered_at) — the card is a live gate again: NOTHING, so `poll`
		//     prints OPEN.
		// Measured 2026-12-13: a card reopened by the delivery bound was read as
		// ATTRIBUTED and `poll` printed `ANSWERED: (no answer content recorded;
		// item is open)` on a card whose worker was still parked — that guard stays
		// for the reopened shape only.
		delivery, _ := item["answer_delivery"].(string)
		if delivery == "failed_returned" || !actedOn(item["answered_at"]) {
			return Verdict{Nothing, "the card was reopened after its answer failed to deliver " +
				"(state open), so the asking session is still parked"}
		}
	}
	if !WasActedOn(item) {
		// ⚠️ **Never default this to `open`.** A record with no readable state is
		// deliberately not claimed as open, and a fallback here would make the reason
		// contradict the caller's own gate on the same record.
		state, _ := item["state"].(string)
		if state == "" {
			state = "unreadable"
		}
		return Verdict{Nothing, fmt.Sprintf("no answer recorded (state %s)", state)}
	}
	// ⚠️ **A close is a clear, not an answer.** `answered_at` is the discriminator: an
	// item answered and later closed carries it and its answer stands, while the board's
	// Acknowledge control closes a card with `answered_at` unset and nothing routed back,
	// leaving the asking session frozen. Releasing on that opens a gate nobody opened.
	if state, _ := item["state"].(string); state == Closed && !actedOn(item["answered_at"]) {
		return Verdict{Unattributed, "the item was closed without an answer — a close is a " +
			"clear, not an answer, so the asking session is still frozen and the gate is " +
			"not released"}
	}
	// ⚠️ The answer's KIND is read BEFORE the client evidence, and that ordering is
	// load-bearing: a decline or a hidden close is a fact about what the operator did.
	// Asking "was this client flagged as automated?" first answers ATTRIBUTED for a card
	// the operator explicitly dismissed — which let a bottom-Dismiss release a gate.
	switch AnswerKind(item) {
	case "skip":
		return Verdict{Declined, "the operator dismissed the card — a decline, not an " +
			"acceptance, so the gate is not released"}
	case "hidden":
		return Verdict{Hidden, "the card was closed as handled elsewhere — the operator " +
			"answered in the asking session's own pane, so there is no answer here to " +
			"release a gate with"}
	}
	// The client evidence is read next, so an item positively flagged as automated still
	// reads AUTOMATED rather than being flattened into the generic unattributed case.
	client := AnsweredClient(item)
	if client == nil {
		return Verdict{Unattributed, "the record carries no answered_client, so the " +
			"answering client is unknown (answers recorded before attention-controller " +
			"v0.12.0 carry none)"}
	}
	if automation, ok := client["automation"].(bool); ok && automation {
		return Verdict{Automated, "the answering client reported automation: true, so a " +
			"scripted browser drove this"}
	}
	// ⚠️ **`resolved_by` is reported when present but does NOT decide the verdict.** It
	// was unforgeable by a board click, which was its point — but the board's JavaScript
	// never sends it, so requiring it refused the operator's own board answer and left the
	// asking session frozen. A gate the product's primary flow cannot satisfy is not a
	// fix; it is the feature deleted.
	if resolvedBy, ok := item["resolved_by"].(string); ok && resolvedBy != "" {
		return Verdict{Attributed, fmt.Sprintf("answered by an arm carrying resolved_by "+
			"(%s) with no positive automation flag", pyRepr(resolvedBy))}
	}
	return Verdict{Attributed, "answered by a client reporting no positive automation " +
		"flag, so the answer stands (a board answer is trusted until the agents move off " +
		"this machine)"}
}

// OperatorAnswered reports whether an arm delivered the answer and nothing is positively
// flagged.
//
// ⚠️ **The name is the claim, and it is stronger than what this proves.** It does NOT mean
// "the operator personally answered": a board answer carries the operator's own signature
// whether a person or a script produced it. It means the weaker, honest thing — an answer
// was recorded, with a client record present and no positive automation flag.
func OperatorAnswered(item map[string]any) bool {
	return Classify(item).Verdict == Attributed
}

// pyRepr renders a string the way Python's `!r` does, because the reason text is compared
// verbatim in the parity fixture.
func pyRepr(value string) string {
	return "'" + value + "'"
}
