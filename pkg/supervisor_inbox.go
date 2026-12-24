// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"sync"

	"github.com/bborbe/errors"
)

// childInbox is one child's inbox: what was recorded for it, and the bookkeeping
// that keeps a delivery to one turn boundary.
//
// It exists because a prompt written to a headless child's stdin while a
// tool-using turn runs is not queued by the child — it is pulled into the running
// turn at the next tool round, so the turn ends with the second prompt's answer
// and the stream carries one `result` for two written turns. Everything that
// counts turns (a sequence, the ledger verdict, the turn-end close) is then one
// short. The inbox holds the item on this side and writes it only once the turn
// has closed.
type childInbox struct {
	// items is every retained item, oldest first. Guarded by the child's mutex.
	items []InboxItem
	// inFlight is the single-delivery reservation, guarded by the child's mutex.
	//
	// The write must happen outside that mutex — sendTurn takes it — so between
	// "this item is next" and the write's own pendingTurns++ the child still reads
	// idle. Without the flag a second trigger in that gap would pick the same item
	// and write it twice, and a turn-end close would read the child as finished
	// and stop it with the delivery half made.
	inFlight bool
	// locks is the session lock set; nil means no lock to respect.
	locks *SessionLocks
	// persist writes the items into the child's durable record; nil disables it.
	persist func(ctx context.Context, items []InboxItem) error
	// persistMu serializes record writes. Each write reads the items afresh while
	// holding it, so however the writes are scheduled the last one to run carries
	// the newest state — an older snapshot can never land on top of a newer one.
	persistMu sync.Mutex
	// background counts the goroutines the event loop started for this inbox, so
	// whoever must not be outlived by them — a caller about to remove the state
	// directory they write to — can wait for them.
	background sync.WaitGroup
}

// wireInbox gives a child its inbox collaborators and, for an adopted child, the
// items its record carried.
//
// A restored `accepted` item stays accepted and is delivered by the normal
// triggers. A restored `delivered` item stays delivered and says why: its turn
// may have closed while no daemon was reading, and marking it `ran` would invent
// an observation nobody made.
func (s *supervisor) wireInbox(c *child, restored []InboxItem) {
	c.inbox.locks = s.locks
	if s.store != nil {
		id := c.id
		c.inbox.persist = func(ctx context.Context, items []InboxItem) error {
			return s.persistInbox(ctx, id, items)
		}
	}
	if len(restored) == 0 {
		return
	}
	c.inbox.items = make([]InboxItem, len(restored))
	copy(c.inbox.items, restored)
	for index := range c.inbox.items {
		if c.inbox.items[index].State == DeliveredInboxItemState {
			c.inbox.items[index].Reason = inboxReasonRestarted
		}
	}
}

// persistInbox writes a child's inbox into its record, so a successor can
// restore it.
func (s *supervisor) persistInbox(ctx context.Context, id string, items []InboxItem) error {
	if err := s.store.Update(ctx, id, func(record *SessionRecord) {
		record.Inbox = items
	}); err != nil {
		return errors.Wrapf(ctx, err, "persist inbox for %s failed", id)
	}
	return nil
}

// Enqueue records one item for a child and delivers it at once when the child is
// already at a turn boundary.
func (s *supervisor) Enqueue(
	ctx context.Context,
	id string,
	request InboxRequest,
) (InboxItem, bool, error) {
	s.mutex.RLock()
	c, ok := s.sessions[id]
	s.mutex.RUnlock()
	if !ok {
		return InboxItem{}, false, errors.Wrapf(ctx, ErrSessionNotFound, "unknown session %q", id)
	}
	item, err := newInboxItem(ctx, request, s.now.Now())
	if err != nil {
		return InboxItem{}, false, err
	}
	stored, deduplicated, reserved, err := c.acceptInbox(ctx, item)
	if err != nil {
		return InboxItem{}, false, err
	}
	if deduplicated {
		return stored, true, nil
	}
	if reserved {
		c.deliverInbox(ctx)
	} else {
		c.persistInbox(ctx)
	}
	return c.inboxItem(stored), false, nil
}

// Inbox returns every item the child retains, oldest first.
func (s *supervisor) Inbox(ctx context.Context, id string) ([]InboxItem, error) {
	s.mutex.RLock()
	c, ok := s.sessions[id]
	s.mutex.RUnlock()
	if !ok {
		return nil, errors.Wrapf(ctx, ErrSessionNotFound, "unknown session %q", id)
	}
	return c.inboxSnapshot(), nil
}

// SweepInbox expires overdue items and delivers to every child that is at a turn
// boundary.
//
// It is the trigger for everything that unblocks a delivery without a turn
// result: an answered question, a sequence releasing the session lock, a failed
// write that is worth another attempt.
func (s *supervisor) SweepInbox(ctx context.Context) {
	s.mutex.RLock()
	children := make([]*child, 0, len(s.sessions))
	for _, c := range s.sessions {
		children = append(children, c)
	}
	s.mutex.RUnlock()
	for _, c := range children {
		// One delivery can wait out a write deadline, so a pass over a large fleet
		// can outlast the daemon: stop between children once it is draining.
		select {
		case <-ctx.Done():
			return
		default:
		}
		c.sweepInbox(ctx)
	}
}

// send writes one user turn the zero-turn guard may re-send verbatim.
func (c *child) send(ctx context.Context, text string) error {
	return c.sendTurn(ctx, text, text, nil)
}

// acceptInbox appends an item, or returns the pending slash command it
// duplicates. reserved reports that the caller now owns the delivery slot and
// must call deliverInbox.
func (c *child) acceptInbox(
	ctx context.Context,
	item InboxItem,
) (stored InboxItem, deduplicated bool, reserved bool, err error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.session.State == StateExited {
		return InboxItem{}, false, false,
			errors.Wrapf(ctx, ErrSessionExited, "session %q exited", c.id)
	}
	// A slash command is idempotent while it waits: two reloads queued behind one
	// turn would run back to back for nothing. A message is content, and the same
	// sentence sent twice is two messages.
	if item.Kind == SlashCommandInboxItemKind {
		for _, existing := range c.inbox.items {
			if existing.State == AcceptedInboxItemState &&
				existing.Kind == item.Kind && existing.Text == item.Text {
				return existing, true, false, nil
			}
		}
	}
	// ⚠️ An attention answer is idempotent by its answer id, whatever its text:
	// a repeated message carrying the same answer generation is the same decision,
	// not two messages — the session must receive it once. An item that EXPIRED
	// undelivered (or whose session ended before it settled) does not hold the
	// answer id: the answer never reached the session, so a redelivery may land.
	if item.AnswerID != "" {
		for _, existing := range c.inbox.items {
			if existing.AnswerID != item.AnswerID {
				continue
			}
			if existing.State == ExpiredInboxItemState ||
				existing.State == SessionEndedInboxItemState {
				continue
			}
			return existing, true, false, nil
		}
	}
	if pending := c.pendingInboxCountLocked(); pending >= InboxMaxPending {
		return InboxItem{}, false, false, errors.Wrapf(ctx, ErrInboxFull,
			"session %q already holds %d unsettled inbox items", c.id, pending)
	}
	c.inbox.items = trimInboxItems(append(c.inbox.items, item))
	return item, false, c.reserveInboxLocked(), nil
}

// pendingInboxCountLocked counts the items not yet settled. The caller must hold
// c.mutex.
func (c *child) pendingInboxCountLocked() int {
	pending := 0
	for _, item := range c.inbox.items {
		if !item.State.Terminal() {
			pending++
		}
	}
	return pending
}

// inboxPendingLocked reports whether the child still owes a delivery. The caller
// must hold c.mutex.
func (c *child) inboxPendingLocked() bool {
	if c.inbox.inFlight {
		return true
	}
	return c.nextAcceptedLocked() >= 0
}

// nextAcceptedLocked returns the index of the oldest accepted item, or -1.
func (c *child) nextAcceptedLocked() int {
	for index, item := range c.inbox.items {
		if item.State == AcceptedInboxItemState {
			return index
		}
	}
	return -1
}

// inboxDeliverableLocked reports whether a turn written now would start on its
// own rather than land in something already running. The caller must hold
// c.mutex.
//
// Every clause is a writer that may already own the next turn: an open or
// just-written turn, a parked question the child is waiting on, a zero-turn
// re-send or a continuation that has been decided but not yet written, and a
// stop that has committed to the kill.
func (c *child) inboxDeliverableLocked() bool {
	return c.session.State == StateIdle &&
		c.pendingTurns == 0 &&
		c.session.Question == nil &&
		!c.retrying &&
		!c.continuationPending &&
		!c.ending &&
		!c.procGone.Load()
}

// reserveInboxLocked claims the delivery slot when an item is waiting and the
// child is at a turn boundary. The caller must hold c.mutex and, on true, must
// call deliverInbox.
func (c *child) reserveInboxLocked() bool {
	if c.inbox.inFlight || !c.inboxDeliverableLocked() || c.nextAcceptedLocked() < 0 {
		return false
	}
	c.inbox.inFlight = true
	return true
}

// zeroTurnRetryDueLocked reports whether the turn that just closed is one the
// turn-end path is about to re-send. The caller must hold c.mutex.
//
// The re-send is decided on a goroutine apply starts after this hook, so its
// `retrying` flag is not set yet. Reserving a delivery now would put two turns on
// the child at once — the re-sent prompt and the inbox item — which is the
// overlap the inbox exists to prevent. The item is left for the re-sent turn's own
// result.
func (c *child) zeroTurnRetryDueLocked() bool {
	closed := c.zeroTurns.closed
	return c.endsAtTurnEnd() && closed != nil && closed.turns == 0 && closed.text != "" &&
		c.zeroTurns.retries < zeroTurnRetryBudget
}

// inboxTurnClosedLocked is the turn-boundary hook: it settles the item the closed
// turn carried and starts the next delivery. apply calls it with c.mutex held, so
// it only decides and reserves; the write runs on its own goroutine, the way
// checkTerminalTask keeps a syscall off the event loop.
func (c *child) inboxTurnClosedLocked(turn uint64) {
	changed := c.markInboxRanLocked(turn)
	if c.ctx == nil {
		return
	}
	if !c.zeroTurnRetryDueLocked() && c.reserveInboxLocked() {
		c.inboxGo(c.deliverInbox)
		return
	}
	if changed {
		c.inboxGo(c.persistInbox)
	}
}

// inboxGo runs work off the event loop on the process-lifetime context. The
// caller holds c.mutex and has checked that c.ctx is set.
func (c *child) inboxGo(work func(ctx context.Context)) {
	c.inbox.background.Add(1)
	go func() {
		defer c.inbox.background.Done()
		work(c.ctx)
	}()
}

// markInboxRanLocked settles the delivered item the closed turn carried. A zero
// turn never matches: it is the value of an item this process did not deliver.
func (c *child) markInboxRanLocked(turn uint64) bool {
	if turn == 0 {
		return false
	}
	for index := range c.inbox.items {
		item := &c.inbox.items[index]
		if item.State != DeliveredInboxItemState || item.turn != turn {
			continue
		}
		item.State = RanInboxItemState
		item.ClosedAt = c.now.Now().Ptr()
		c.inbox.items = trimInboxItems(c.inbox.items)
		return true
	}
	return false
}

// settleInboxAtExitLocked closes every item the child can no longer serve. reap
// calls it with c.mutex held.
func (c *child) settleInboxAtExitLocked() {
	changed := false
	for index := range c.inbox.items {
		item := &c.inbox.items[index]
		switch item.State {
		case AcceptedInboxItemState:
			item.Reason = ""
		case DeliveredInboxItemState:
			item.Reason = inboxReasonCloseUnobserved
		default:
			continue
		}
		item.State = SessionEndedInboxItemState
		item.ClosedAt = c.now.Now().Ptr()
		changed = true
	}
	c.inbox.inFlight = false
	if !changed {
		return
	}
	c.inbox.items = trimInboxItems(c.inbox.items)
	if c.ctx != nil {
		c.inboxGo(c.persistInbox)
	}
}

// sweepInbox is one child's share of SweepInbox.
func (c *child) sweepInbox(ctx context.Context) {
	c.mutex.Lock()
	if len(c.inbox.items) == 0 {
		c.mutex.Unlock()
		return
	}
	expired := c.expireInboxLocked()
	reserved := c.reserveInboxLocked()
	c.mutex.Unlock()
	switch {
	case reserved:
		c.deliverInbox(ctx)
	case expired:
		c.persistInbox(ctx)
	}
}

// expireInboxLocked turns every accepted item past its deadline into `expired`.
// Such an item is never written: a caller that named a deadline is saying the
// item is worthless after it.
func (c *child) expireInboxLocked() bool {
	now := c.now.Now()
	changed := false
	for index := range c.inbox.items {
		item := &c.inbox.items[index]
		if item.State != AcceptedInboxItemState || !now.After(item.ExpiresAt) {
			continue
		}
		item.State = ExpiredInboxItemState
		item.ClosedAt = now.Ptr()
		changed = true
	}
	if changed {
		c.inbox.items = trimInboxItems(c.inbox.items)
	}
	return changed
}

// deliverInbox writes the oldest accepted item as its own turn. The caller holds
// the delivery reservation; this releases it on every path.
//
// The session lock is taken for the write alone. A sequence holds that lock
// across several turns and counts their results, so a turn written between two
// of its steps would be read as the step's close; and the message route takes the
// same lock, which is what stops a plain message from landing in the gap between
// this delivery's decision and its write. A held lock is not an error — the item
// stays accepted and the sweeper tries again.
func (c *child) deliverInbox(ctx context.Context) {
	defer c.persistInbox(ctx)
	release, ok := c.inbox.acquire(c.id)
	if !ok {
		c.releaseInbox()
		return
	}
	defer release()
	item, ok := c.claimInboxItem()
	if !ok {
		return
	}
	// A slash command produces no model message, so its turn always closes with
	// zero assistant turns — exactly what the zero-turn guard reads as a stream
	// that died and re-sends. An empty retry text exempts it: the command ran, and
	// running it twice is the duplicate the guard's own budget exists to avoid.
	retryText := item.Text
	if item.Kind == SlashCommandInboxItemKind {
		retryText = ""
	}
	err := c.sendTurn(ctx, item.Text, retryText, func(turn uint64) {
		// Under c.mutex, before the write: the item must carry its turn number
		// before any result can close that turn, or a fast child's result would
		// find nothing to settle and the item would read `delivered` forever.
		c.markInboxDeliveredLocked(item.ID, turn)
	})
	c.settleInboxDelivery(item.ID, err)
	if err != nil {
		log.Printf("WARNING: agent %s: inbox item %s could not be delivered: %v", c.id, item.ID, err)
	}
}

// acquire takes the session lock for one write, or reports that a sequence holds
// it. No lock set means nothing else serializes turns here.
func (i *childInbox) acquire(id string) (func(), bool) {
	if i.locks == nil {
		return func() {}, true
	}
	return i.locks.TryAcquire(id)
}

// releaseInbox gives the delivery reservation back without having written.
func (c *child) releaseInbox() {
	c.mutex.Lock()
	c.inbox.inFlight = false
	c.mutex.Unlock()
}

// claimInboxItem re-reads the turn boundary once the session lock is held and
// returns the item to write. It releases the reservation when there is nothing to
// write after all.
//
// The re-read is not redundant with the reservation: the reservation was taken
// before the lock, and a message accepted by the lock's previous holder may have
// opened a turn in between.
func (c *child) claimInboxItem() (InboxItem, bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	index := c.nextAcceptedLocked()
	if index < 0 || !c.inboxDeliverableLocked() {
		c.inbox.inFlight = false
		return InboxItem{}, false
	}
	return c.inbox.items[index], true
}

// markInboxDeliveredLocked records that an item's turn has been numbered and is
// about to be written. The caller holds c.mutex.
func (c *child) markInboxDeliveredLocked(id string, turn uint64) {
	for index := range c.inbox.items {
		item := &c.inbox.items[index]
		// Only an accepted item moves: a child reaped since the claim has already
		// settled it, and that verdict stands.
		if item.ID != id || item.State != AcceptedInboxItemState {
			continue
		}
		item.State = DeliveredInboxItemState
		item.DeliveredAt = c.now.Now().Ptr()
		item.Reason = ""
		item.turn = turn
		return
	}
}

// settleInboxDelivery releases the reservation and, when the write failed, puts
// the item back so the sweeper retries it until it expires.
func (c *child) settleInboxDelivery(id string, sendErr error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.inbox.inFlight = false
	if sendErr == nil {
		return
	}
	for index := range c.inbox.items {
		item := &c.inbox.items[index]
		// Only a non-terminal item is put back: the child may have been reaped
		// while the write was failing, and that verdict stands.
		if item.ID != id || item.State.Terminal() {
			continue
		}
		item.State = AcceptedInboxItemState
		item.DeliveredAt = nil
		item.turn = 0
		item.Reason = sendErr.Error()
		return
	}
}

// inboxSnapshot copies the items for a reader. It is never nil, so a caller
// renders an empty inbox as an empty list.
func (c *child) inboxSnapshot() []InboxItem {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	items := make([]InboxItem, len(c.inbox.items))
	copy(items, c.inbox.items)
	return items
}

// inboxItem returns the current reading of an item, or fallback when retention
// has already dropped it.
func (c *child) inboxItem(fallback InboxItem) InboxItem {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	for _, item := range c.inbox.items {
		if item.ID == fallback.ID {
			return item
		}
	}
	return fallback
}

// persistInbox writes the current items into the child's record. A failure is
// logged, not returned: the item is already accepted in memory and will be
// delivered; what is lost is only its survival across a daemon restart.
func (c *child) persistInbox(ctx context.Context) {
	if c.inbox.persist == nil {
		return
	}
	c.inbox.persistMu.Lock()
	defer c.inbox.persistMu.Unlock()
	if err := c.inbox.persist(ctx, c.inboxSnapshot()); err != nil {
		log.Printf("WARNING: %v", err)
	}
}
