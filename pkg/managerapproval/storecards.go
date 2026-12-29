// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"context"
	"strings"
	"time"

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
	// Only a positively attributed operator answer counts. The `answerer` field is
	// self-asserted (any arm can pass `--answerer operator`), so it is never trusted: the
	// answer must carry the operator's own arm, no manager resolution, and a client record
	// with no automation flag. A manager's answer, a gate-answerer answer, a scripted
	// client and an unattributed record are all "not the operator's".
	if !operatorAnswered(item) {
		return Card{ByManager: true, DedupKey: cardDedupKey(item)}
	}
	kind, _ := answer["kind"].(string)
	switch kind {
	case "skip", "hidden":
		return Card{Declined: true, DedupKey: cardDedupKey(item)}
	}
	value, _ := answer["value"].(string)
	return Card{Answered: value, DedupKey: cardDedupKey(item)}
}

// cardDedupKey is the card's dedup key as the store holds it. It binds an answer to the
// exact list the card asked about.
func cardDedupKey(item map[string]any) string {
	key, _ := item["dedup_key"].(string)
	return key
}

// operatorAnswered reports whether the answer on this card is the operator's own. The
// `answerer` field is self-asserted and never read. The answer must be a board answer —
// `answered_by` the board's own value (`operator` or `attention-board`), no `resolved_by`,
// and a store-recorded client that is a browser (its User-Agent) with no automation flag. A
// command-line answer (`Go-http-client`), a manager arm's answer, the attention-next relay
// CLI and an unattributed record all read as not the operator's. The limit is the store's own: a process that posts the board's exact request
// on the operator's machine is indistinguishable from the board.
func operatorAnswered(item map[string]any) bool {
	answeredBy, _ := item["answered_by"].(string)
	// The board answers as `operator` or `attention-board`; any other arm (a manager, the
	// gate answerer, the attention-next relay CLI) is not the operator's own answer.
	if answeredBy != "operator" && !strings.Contains(answeredBy, "attention-board") {
		return false
	}
	// The store counts a set `resolved_by` as a manager resolution.
	if resolvedBy, _ := item["resolved_by"].(string); resolvedBy != "" {
		return false
	}
	client, ok := item["answered_client"].(map[string]any)
	if !ok {
		return false
	}
	if automation, ok := client["automation"].(bool); ok && automation {
		return false
	}
	agent, _ := client["user_agent"].(string)
	return strings.Contains(agent, "Mozilla/")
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
