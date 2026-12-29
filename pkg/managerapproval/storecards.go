// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"context"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/answeredattribution"
	"github.com/bborbe/claude-supervisor/pkg/attentionanswer"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
)

// storeExpiry is how long an attention card lives when it carries no `expires_at`: the
// store's own default, so a card without one is judged the same way here.
const storeExpiry = 24 * time.Hour

// StoreCards reads confirmation cards from the attention store.
type StoreCards struct {
	Config attentionaskpoll.Config
	// Now is the clock the expiry is compared against; nil is time.Now.
	Now func() time.Time
}

// Card reads one card by its store item id. found is false when the store no longer holds
// it: an unanswered card past its deadline is removed there.
func (s StoreCards) Card(ctx context.Context, itemID string) (Card, bool, error) {
	item, found, err := attentionaskpoll.Fetch(ctx, s.Config, itemID)
	if err != nil || !found {
		return Card{}, found, err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	return cardFromItem(item, now), true, nil
}

// cardFromItem reads one store record. Only an operator's own option answer counts: a
// manager's answer, a dismissal and an expired or closed card are never a confirmation.
func cardFromItem(item map[string]any, now time.Time) Card {
	state, _ := item["state"].(string)
	delivery, _ := item["answer_delivery"].(string)
	answered := item["answered_at"] != nil && item["answered_at"] != ""
	if state == "open" && (delivery == "failed_returned" || !answered) {
		if deadline, ok := cardDeadline(item); ok && !now.Before(deadline) {
			return Card{Expired: true}
		}
		return Card{}
	}
	answer, ok := item["answer"].(map[string]any)
	if !ok {
		// Closed with no answer recorded: no operator answer can arrive on it any more.
		return Card{Expired: true}
	}
	kind, _ := answer["kind"].(string)
	switch kind {
	case "skip", "hidden":
		return Card{Declined: true}
	}
	value, _ := answer["value"].(string)
	answerer, _ := answer["answerer"].(string)
	// An option answer posted through `attention-answer` carries no `answerer`, so an
	// absent one is never the operator's by default: it must be positively attributed —
	// the operator's own arm, no manager resolution, and a client record with no
	// automation flag. Everything else (a manager's answer, a scripted client) is not.
	if answerer == "operator" || (answerer == "" && operatorAnswered(item)) {
		return Card{Answered: value}
	}
	return Card{ByManager: true}
}

// operatorAnswered reports whether an answer with no `answerer` field is the operator's own.
func operatorAnswered(item map[string]any) bool {
	answeredBy, _ := item["answered_by"].(string)
	if !attentionanswer.IsOperatorArm(answeredBy) {
		return false
	}
	// The store counts a set `resolved_by` as a manager resolution.
	if resolvedBy, _ := item["resolved_by"].(string); resolvedBy != "" {
		return false
	}
	return answeredattribution.OperatorAnswered(item)
}

// cardDeadline is the card's expires_at, else created_at plus the store's default life.
func cardDeadline(item map[string]any) (time.Time, bool) {
	if expires, ok := parseTime(item["expires_at"]); ok {
		return expires, true
	}
	if created, ok := parseTime(item["created_at"]); ok {
		return created.Add(storeExpiry), true
	}
	return time.Time{}, false
}

// parseTime reads a store timestamp in any of the layouts the vault pages arrive in.
func parseTime(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok || text == "" {
		return time.Time{}, false
	}
	for _, layout := range timeLayouts {
		if at, err := time.Parse(layout, text); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}
