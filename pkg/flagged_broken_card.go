// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// brokenCardProducerPrefix is the producer id of the broken-rows card, before
// the family's vault name. One card per family tick: each family's count names
// its own rows, so a merged card would match no single family's count.
const brokenCardProducerPrefix = "claude-wrapper-broken-rows-"

// brokenCardDedupKey is constant: the store collapses a push with the same
// producer and dedup key onto the open item, which is what makes the card update
// in place instead of stacking a new one per tick.
const brokenCardDedupKey = "broken-rows"

// brokenCardPostTimeout bounds every attention-store call the broken card makes
// on its detached context.
//
// The tick publishes the card from its body context, which is already expired
// when a budget-expired tick reaches classification (measured 2026-12-20: every
// broken-card POST failed with `context deadline exceeded`). The store calls
// therefore run on a detached context with their own short bound, so the card is
// still posted or closed after the tick's deadline fires.
const brokenCardPostTimeout = 5 * time.Second

// brokenCardState is the card's in-process memory.
//
// itemID is the open card this process knows of, so N→0 can close it without a
// store read. payload is what was last pushed, so an unchanged broken set is not
// re-pushed every tick — a re-push rewrites the item's timestamps, and SC3 says
// the card is updated in place, not re-posted per tick. lookedUp records that the
// one store read a restart needs has run.
type brokenCardState struct {
	mu       sync.Mutex
	itemID   string
	payload  string
	lookedUp bool
}

// brokenCardProducerID is this tick's card producer.
func (t *FlaggedTick) brokenCardProducerID() string {
	return brokenCardProducerPrefix + t.OwnVault.Name
}

// publishBrokenCard keeps exactly one card per family naming the broken rows,
// updated in place while they stay broken and closed when the count reaches 0.
//
// A failure never changes the tick: the card is a report about the tick, and an
// unreachable store must not stop the tick that measures the rows.
func (t *FlaggedTick) publishBrokenCard(ctx context.Context, entries []RowStateEntry) {
	if t.Poster == nil {
		return
	}
	// Detach from the tick's body deadline: a budget-expired tick reaches this
	// call with ctx already done, and a card posted on it fails every time. Keep
	// values, drop cancellation, and bound the store calls with their own timeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), brokenCardPostTimeout)
	defer cancel()
	state := &t.brokenCard
	state.mu.Lock()
	defer state.mu.Unlock()
	broken := BrokenEntries(entries)
	if len(broken) == 0 {
		t.closeBrokenCard(ctx, state)
		return
	}
	payload := brokenCardPayload(t.OwnVault.Name, broken)
	if payload == state.payload && state.itemID != "" && t.brokenCardStillOpen(ctx, state.itemID) {
		return
	}
	itemID, err := t.Poster.Post(ctx, AttentionPostRequest{
		ProducerID:      t.brokenCardProducerID(),
		ProducerKind:    "cron",
		LivenessRef:     "owner:" + t.brokenCardProducerID(),
		DedupKey:        brokenCardDedupKey,
		InterruptClass:  "routine",
		Payload:         payload,
		AnswerMechanism: "ack",
	})
	if err != nil {
		t.logf("flagged-tick: broken-card outcome=post-failed broken=%d error=%v", len(broken), err)
		return
	}
	state.itemID, state.payload, state.lookedUp = itemID, payload, true
}

// brokenCardStillOpen reports whether the card this process last pushed is still
// the family's open card.
//
// The card is closed from outside too: the operator acks it on the board. An
// unchanged broken set is not re-pushed, so without this check an acked card was
// never replaced and the family read broken=N with no open card (measured live on
// v0.89.3, 2026-12-07: seibert-brogrammers broken=2, zero open cards). A failed
// read answers true: an unreachable store must not turn every tick into a re-push.
func (t *FlaggedTick) brokenCardStillOpen(ctx context.Context, itemID string) bool {
	if t.OpenCards == nil {
		return true
	}
	existing, err := t.OpenCards.ExistingCard(ctx, t.brokenCardProducerID(), brokenCardDedupKey)
	if err != nil {
		t.logf("flagged-tick: broken-card outcome=lookup-failed error=%v", err)
		return true
	}
	return existing == itemID
}

// closeBrokenCard withdraws the family's open card, if any.
//
// The card's id is known in-process after this process pushed it. After a
// restart it is not, so the FIRST tick at count 0 asks the store once for an
// open card from this producer — a card the previous build left open must not
// outlive a fleet with nothing broken. A tick at 0 with no card posts nothing.
func (t *FlaggedTick) closeBrokenCard(ctx context.Context, state *brokenCardState) {
	if state.itemID == "" && !state.lookedUp && t.OpenCards != nil {
		existing, err := t.OpenCards.ExistingCard(ctx, t.brokenCardProducerID(), brokenCardDedupKey)
		if err != nil {
			t.logf("flagged-tick: broken-card outcome=lookup-failed error=%v", err)
			return
		}
		state.itemID, state.lookedUp = existing, true
	}
	state.payload = ""
	if state.itemID == "" {
		return
	}
	if t.CardCloser == nil {
		return
	}
	if err := t.CardCloser.Close(ctx, state.itemID); err != nil {
		t.logf("flagged-tick: broken-card outcome=close-failed item=%s error=%v", state.itemID, err)
		return
	}
	state.itemID = ""
}

// brokenCardPayload renders the card: the count, then one line per broken row as
// `<kind> <row key> — <reason>`. The key carries the vault, so a row is findable
// from the card alone, and a card carrying only the count cannot satisfy the
// criterion. The kind is printed because one session can serve a task and a goal,
// so a key alone cannot tell those two rows apart.
func brokenCardPayload(family string, broken []RowStateEntry) string {
	lines := make([]string, 0, len(broken)+1)
	lines = append(lines, fmt.Sprintf(
		"%d flagged row(s) in %s are broken — not running and not waiting on anything that will clear by itself:",
		len(broken), family,
	))
	for _, entry := range broken {
		lines = append(lines, fmt.Sprintf("- %s %s — %s", entry.Kind, entry.Key, entry.Reason))
	}
	return strings.Join(lines, "\n")
}
