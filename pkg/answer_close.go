// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// claimPollInterval is how long awaitCardClaim waits between item re-reads.
const claimPollInterval = 200 * time.Millisecond

// managerTierAnswerGrace is the store's manager-tier answer grace window: a
// permission card the routine policy held for a manager refuses an automated
// arm's answer until this much time has passed since the gate was asked
// (bborbe/attention-controller pkg/attention-store-hold.go ManagerTierAnswerGrace).
const managerTierAnswerGrace = 120 * time.Second

// graceRetryMargin is added to the remaining grace window before the retry, so
// the repost lands after the store's boundary rather than on it.
const graceRetryMargin = time.Second

// closeSettledCardTimeout bounds one card close. The answer calls keep the
// original 5 s, and the grace-window retry may additionally wait out the store's
// manager-tier grace window plus the retry margin.
const closeSettledCardTimeout = 5*time.Second + managerTierAnswerGrace + graceRetryMargin

// closeSettledCard closes the attention card that a manager's answer_permission
// settled, so the store stops showing a gate nobody can answer.
//
// Best-effort by design: the answer has already landed, and a store failure must
// not turn it into an error the manager reads as a denied permission.
//
// ⚠️ It closes only the card that belongs to the park this answer settled. A
// producer answers many gates over its life and a card from an earlier park can
// still be open, so a close keyed on the producer alone stamped an
// operator-tier card `answered_by: supervisor` on the back of a later benign
// answer — an operator gate recorded as settled by a manager that never
// classified it. cardSettlesPark is the join that prevents it.
//
// The closed card carries `resolved_by`, so it satisfies `answerFor`'s permission
// arm guard and the daemon's BoardDelivery may try to deliver it. The park it
// belonged to is already settled (the producer's Question is gone), so `deliver`
// finds nothing to answer. The one case `stale()`'s 5 s FreshnessSkew does not
// cover is a worker that re-parks within 5 s of this card's `created_at`; this
// change makes such a card automatic rather than operator-made, so that residual
// is stated rather than hidden.
func (s *RosterToolServer) closeSettledCard(
	ctx context.Context,
	producerID string,
	question *Question,
	behavior string,
	resolvedBy string,
) {
	if s.Board == nil || producerID == "" || question == nil {
		return
	}
	items, err := s.Board.Open(ctx)
	if err != nil {
		log.Printf("WARNING: attention card close skipped for %q: store unreadable: %v", producerID, err)
		return
	}
	cards := settledCards(items, producerID, question)
	if len(cards) == 0 {
		// The normal case: a tab worker, or a card another arm already closed, or a
		// card from an earlier park that this answer must not stamp.
		return
	}
	if len(cards) > 1 {
		// Two cards for the same producer still match this park — the store carries
		// no finer identity, so which one this answer settles cannot be told. Leave
		// them for attention-answer.py answer.
		log.Printf("attention card close skipped for %q: %d open permission cards (need exactly 1)", producerID, len(cards))
		return
	}
	itemID := cards[0].ItemID
	err = s.answerAfterGrace(ctx, cards[0], "supervisor", resolvedBy, behavior, question.RequestID, "")
	if err == nil {
		log.Printf("attention card %q closed by answer_permission (%s, request %s)",
			itemID, behavior, question.RequestID)
		s.recordAnswerDelivered(ctx, itemID, producerID)
		return
	}
	// The store holds a manager-tier permission card for a grace window after the
	// gate was asked: MANAGER_TIER_ANSWER_GRACE is a time-bounded refusal, not a
	// terminal one. answerAfterGrace already waited out the remaining window and
	// reposted once; a second refusal is reported, not looped.
	var grace *managerTierAnswerGraceError
	if errors.As(err, &grace) {
		log.Printf("WARNING: attention card %q close failed after grace-window retry: %v", itemID, err)
		return
	}
	// A claim landed between the open-list read and the POST, so the store refused the
	// session resolver with a claim-mismatch 409. Apply the CLI path's bounded repair:
	// re-read the item and repost ONCE naming its invocation_id. The repost can itself
	// hit the grace window when the claim lands inside it — answerAfterGrace waits that
	// window out too. A second refusal is reported, not looped, and any refusal that is
	// not the claim-mismatch is not retried at all.
	var mismatch *claimMismatchError
	if !errors.As(err, &mismatch) {
		log.Printf("WARNING: attention card %q close failed: %v", itemID, err)
		return
	}
	fresh, ok := s.awaitCardClaim(ctx, itemID)
	if !ok {
		log.Printf("WARNING: attention card %q close failed: claim mismatch and no invocation claim became releasable", itemID)
		return
	}
	if retryErr := s.answerAfterGrace(
		ctx, cards[0], "supervisor", resolvedBy, behavior, question.RequestID, fresh.InvocationID,
	); retryErr != nil {
		log.Printf("WARNING: attention card %q close failed after claim retry: %v", itemID, retryErr)
		return
	}
	log.Printf("attention card %q closed by answer_permission after claim retry (%s, request %s)",
		itemID, behavior, question.RequestID)
	s.recordAnswerDelivered(ctx, itemID, producerID)
}

// answerDeliveredCarrier names the answer_permission arm's delivery observation.
//
// ⚠️ The answer reached the worker through the wrapper's in-memory park
// (Supervisor.Answer) before closeSettledCard posts it to the store, so the
// store's answer is delivered. The attempt is what tells the store to settle
// the held card out of the open set: without it the card stays `open` with
// answered_at set (held) until the delivery-bound sweep, and every manager
// answer for the worker's next park then matches two open permission cards and
// is refused as ambiguous.
const answerDeliveredCarrier = "claude-wrapper:answer_permission"

// recordAnswerDelivered records the delivery observation for a card this
// answer_permission call closed.
//
// ⚠️ Best-effort, like the close itself: the answer has already landed in the
// wrapper, and a failed attempt write must not turn it into an error the
// manager reads as a denied permission.
func (s *RosterToolServer) recordAnswerDelivered(ctx context.Context, itemID, producerID string) {
	if s.Board == nil || itemID == "" {
		return
	}
	if err := s.Board.RecordAttempt(
		ctx, itemID, answerDeliveredCarrier, "delivered", producerID,
		"answer_permission settled the park in the wrapper",
	); err != nil {
		log.Printf("WARNING: attention card %q delivery record failed: %v", itemID, err)
	}
}

// answerAfterGrace posts the answer and, when the store refuses with the
// MANAGER_TIER_ANSWER_GRACE 409, waits out the remaining grace window for item and
// reposts the same body once. Bounded on purpose: one wait, one retry per call.
func (s *RosterToolServer) answerAfterGrace(
	ctx context.Context,
	item BoardItem,
	answeredBy string,
	resolvedBy string,
	behavior string,
	requestID string,
	invocationID string,
) error {
	err := s.Board.Answer(ctx, item.ItemID, answeredBy, resolvedBy, behavior, requestID, invocationID)
	var grace *managerTierAnswerGraceError
	if !errors.As(err, &grace) {
		return err
	}
	remaining := managerTierGraceRemaining(item, s.currentDateTime().Now().Time())
	if remaining > 0 && !s.sleep(ctx, remaining+graceRetryMargin) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Wrap(ctx, ctxErr, "grace window wait cancelled")
		}
		return errors.Errorf(ctx, "grace window wait cancelled")
	}
	// Re-read the item after the wait: the claim that forced the invocation_id
	// resolver can be released while the grace window runs — the worker resumes on
	// the in-memory answer, releasing the hook's claim — so the retry picks the
	// resolver the item carries NOW: invocation_id while a claim is live, the
	// session resolver otherwise.
	if fresh, getErr := s.Board.Get(ctx, item.ItemID); getErr == nil && fresh.CanRelease && fresh.InvocationID != "" {
		if retryErr := s.Board.Answer(
			ctx, item.ItemID, answeredBy, "", behavior, requestID, fresh.InvocationID,
		); retryErr != nil {
			return errors.Wrapf(ctx, retryErr, "grace-window retry failed")
		}
		return nil
	}
	if retryErr := s.Board.Answer(ctx, item.ItemID, answeredBy, resolvedBy, behavior, requestID, ""); retryErr != nil {
		return errors.Wrapf(ctx, retryErr, "grace-window retry failed")
	}
	return nil
}

// managerTierGraceRemaining returns how much of the store's manager-tier answer
// grace window is left for item, measured from asked_at when present and
// created_at otherwise — the same base the store uses. Zero when the window has
// elapsed or the item carries no usable timestamp.
func managerTierGraceRemaining(item BoardItem, now time.Time) time.Duration {
	base := item.CreatedAt
	if item.AskedAt != "" {
		base = item.AskedAt
	}
	asked, err := time.Parse(time.RFC3339, base)
	if err != nil {
		return 0
	}
	remaining := managerTierAnswerGrace - now.Sub(asked)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// sleep waits d or until ctx is done, reporting false when the context ended
// first. Sleep overrides the wait for tests so the grace window runs on a fake
// clock.
func (s *RosterToolServer) sleep(ctx context.Context, d time.Duration) bool {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// awaitCardClaim re-reads the item until the store reports its claim releasable, or the
// context budget expires. Bounded on purpose: a claim that never becomes releasable must
// be reported, not waited on.
func (s *RosterToolServer) awaitCardClaim(ctx context.Context, itemID string) (BoardItem, bool) {
	for {
		fresh, err := s.Board.Get(ctx, itemID)
		if err == nil && fresh.CanRelease && fresh.InvocationID != "" {
			return fresh, true
		}
		select {
		case <-ctx.Done():
			return BoardItem{}, false
		case <-time.After(claimPollInterval):
		}
	}
}

// settledCards returns every open permission card a producer holds that belongs
// to the park this answer settles.
//
// The card's subject is resolved the same way delivery resolves it
// (subjectSessionID): a relayed card names the worker in `liveness_ref` while
// its producer is the relaying manager, so keying on ProducerID alone would miss
// the very card this answer settled.
func settledCards(items []BoardItem, producerID string, question *Question) []BoardItem {
	var bound, unbound []BoardItem
	for _, item := range items {
		if item.AnswerMechanism != "permission" || item.State != "open" || subjectSessionID(item) != producerID {
			continue
		}
		if !cardSettlesPark(item, question) {
			continue
		}
		if item.RequestID != "" {
			bound = append(bound, item)
			continue
		}
		unbound = append(unbound, item)
	}
	// ⚠️ A card that names the park's request id decides alone. The unbound-card
	// join is a heuristic for cards that predate the request-id route; when an
	// exactly-bound card is open, another unbound card on the same producer (a
	// helper's park, a legacy card) is NOT this park's card. Counting both made a
	// worker holding its own park plus a helper's read "the park matches 2 open
	// permission cards, so the current target is ambiguous" and refused every
	// manager answer.
	if len(bound) > 0 {
		return bound
	}
	return unbound
}

// cardSettlesPark reports whether a card was raised for the park this answer
// settles.
//
// Two joins, in order of strength:
//
//   - A card that names its gate is matched exactly on the request id. That is
//     the only per-request identity the store carries, so it decides alone.
//   - A card that names no gate — every permission card the child's hook
//     produces, which predates the route — can only be joined to the park it was
//     raised for: it must not predate this park (a stale card is one an earlier
//     park left open), and its payload must name this park's tool. A stale
//     operator-tier card from an earlier park fails both.
func cardSettlesPark(item BoardItem, question *Question) bool {
	if item.RequestID != "" {
		return item.RequestID == question.RequestID
	}
	if stale(item, *question) {
		return false
	}
	return cardNamesTool(item.Payload, question.ToolName)
}

// cardNamesTool reports whether a permission card's payload names the tool this
// park is about. The hook writes `<ToolName>: <detail>`, so the tool name is the
// payload's prefix.
func cardNamesTool(payload, toolName string) bool {
	if strings.TrimSpace(toolName) == "" {
		// No tool to compare against: the card cannot be excluded on this axis, and
		// the freshness join has already decided.
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(payload), toolName+":")
}
