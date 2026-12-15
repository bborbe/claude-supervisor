// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import "strings"

// The Python's decline-verdict constants.
const (
	ApproveDedupPrefix     = "command-approval:"
	ReleasingAnswerPrefix  = "run it"
	DecliningDecision      = "deny"
)

var managerTargetPrefixes = []string{"goal:", "topic:", "fleet"}

// ManagerDeclineVerdict returns (declined, refusal) for a cited approve card, from its
// stored record — the Python's `manager_decline_verdict`.
//
// Pure: the caller fetches, this decides. `(true, "")` only when the card is a real
// store item, approve-class, manager-tier, NOT released, and bound to this post.
//
// ⚠️ Fail closed on every branch. Unknown is not consent: an absent field, an
// unreadable record and a non-item id all refuse.
func ManagerDeclineVerdict(card map[string]any, producerID, dedupKey string) (bool, string) {
	if card == nil || stringField(card["item_id"]) == "" {
		return false, "the cited card did not resolve in the store"
	}
	itemID := stringField(card["item_id"])
	key := stringField(card["dedup_key"])
	if !strings.HasPrefix(key, ApproveDedupPrefix) {
		return false, "card " + itemID + " is not approve-class: its dedup_key does not start " +
			pythonRepr(ApproveDedupPrefix)
	}
	target := stringField(card["target"])
	matchesTarget := false
	for _, prefix := range managerTargetPrefixes {
		if strings.HasPrefix(target, prefix) {
			matchesTarget = true
			break
		}
	}
	if !matchesTarget {
		return false, "card " + itemID + " is not manager-tier: its target is " +
			pythonRepr(truncateRunes(target, 40)) + ", which is not goal:/topic:/fleet"
	}
	if producerID == "" || dedupKey == "" {
		return false, "card " + itemID + " cannot be bound: the post names no producer or no " +
			"dedup key to bind it to"
	}
	owner := stringField(card["producer_id"])
	if owner != producerID {
		return false, "card " + itemID + " belongs to another producer (" +
			pythonRepr(truncateRunes(owner, 20)) + "), not the session citing it"
	}
	if key != dedupKey {
		return false, "card " + itemID + " answers a different question: its dedup_key is " +
			pythonRepr(truncateRunes(key, 40)) + ", not " + pythonRepr(truncateRunes(dedupKey, 40))
	}
	answer, _ := card["answer"].(map[string]any)
	kind := stringField(answer["kind"])
	value := stringField(answer["value"])
	decision := stringField(card["decision"])
	// ⚠️ The verdict is stored in ONE OF TWO FIELDS, and both must be read.
	if decision != "" {
		if decision != DecliningDecision {
			return false, "card " + itemID + " was decided " + pythonRepr(decision) +
				", not denied: only " + pythonRepr(DecliningDecision) + " is a manager decline"
		}
	} else if kind == "" && value == "" {
		return false, "card " + itemID + " carries no recorded answer: a cleared or unanswered " +
			"card is not a manager decline"
	}
	if strings.HasPrefix(value, ReleasingAnswerPrefix) {
		return false, "card " + itemID + " was approved, not declined: its stored answer " +
			"releases (" + pythonRepr(ReleasingAnswerPrefix) + ")"
	}
	// ⚠️ WHO answered — the discriminator is `resolved_by`, not the answerer's name.
	if stringField(card["resolved_by"]) == "" {
		return false, "card " + itemID + " carries no resolved_by: an operator answer, not a " +
			"manager one — an operator decline keeps its cooldown and is not re-posted"
	}
	return true, ""
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// IsManagerSession is true when producerID is a manager arm, by the guard's own rule.
func IsManagerSession(producerID string) bool {
	if producerID == "" {
		return false
	}
	entry := RegistryEntry(producerID, "")
	if entry == nil {
		return false
	}
	topics, goals := VaultPageNames()
	return ManagerArm(entry, topics, goals) != ""
}

// IsWorkerPoster is true only on a POSITIVE worker identification.
//
// ⚠️ Never `!IsManagerSession(...)`: a missing registry entry and any error both mean
// "do not gate".
func IsWorkerPoster(producerID string) bool {
	entry := RegistryEntry(producerID, "")
	if entry == nil {
		return false
	}
	topics, goals := VaultPageNames()
	return ManagerArm(entry, topics, goals) == ""
}
