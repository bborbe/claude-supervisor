// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"time"

	"github.com/golang/glog"
)

// tabDelivery carries one item into its session. It holds the session's lock for
// as long as it runs. The steps are those of docs/inbox.md § Tab sessions.
//
// Every key press comes after its own successful save. A step that cannot go on
// returns false and leaves the item where the last save put it; the next run reads
// that and continues, which is the same path a restarted daemon takes.
type tabDelivery struct {
	inbox *tabInbox
	queue *tabQueue
	item  InboxItem
}

// run reports whether the item is settled, so the next one may follow.
func (d *tabDelivery) run(ctx context.Context) bool {
	if d.item.WriteStartedAt != nil {
		if settled, done := d.lookUp(ctx); done {
			return settled
		}
	}
	terminal, err := d.inbox.terminals.Resolve(ctx, d.queue.sessionID)
	if err != nil {
		return d.wait(ctx, "the session's terminal was not found: "+err.Error())
	}
	screen, err := terminal.Screen(ctx)
	if err != nil {
		return d.wait(ctx, "the session's screen could not be read: "+err.Error())
	}
	box := observeComposer(screen)
	switch {
	case d.item.SubmittedAt != nil:
		if box.Live && box.holds(d.item.Text) {
			return d.submit(ctx, terminal)
		}
		return d.prove(ctx, tabReasonNoProof)
	case d.item.WriteStartedAt != nil:
		return d.resume(ctx, terminal, box)
	}
	if reason := tabBoxBlocked(box); reason != "" {
		return d.wait(ctx, reason)
	}
	if box.State != composerEmpty {
		return d.wait(ctx, tabReasonDraft)
	}
	return d.typeText(ctx, terminal)
}

// lookUp searches the transcript for an item that may have been typed. It comes
// before any look at the screen and needs no terminal. done is false when the
// transcript does not decide and there is time left.
func (d *tabDelivery) lookUp(ctx context.Context) (settled bool, done bool) {
	if d.item.TranscriptOffset == nil {
		// Not written by this daemon. A search from the start of the transcript
		// could take an older, identical message for this one.
		return d.unproven(ctx, tabReasonNoOffset), true
	}
	proof, _, err := d.find(ctx, *d.item.TranscriptOffset)
	switch {
	case proof != nil:
		return d.delivered(ctx, proof), true
	case d.inbox.now.Now().After(d.item.ExpiresAt):
		return d.unproven(ctx, tabReasonPastExpiry), true
	case err != nil:
		return d.wait(ctx, "the transcript could not be read: "+err.Error()), true
	}
	return false, false
}

// tabBoxBlocked says why the input box cannot be judged right now, "" when it can.
func tabBoxBlocked(box composerObservation) string {
	switch {
	case box.State == composerDialog:
		return tabReasonMenu
	case box.State == composerUnknown:
		return tabReasonNoBox
	case !box.Live:
		return tabReasonNotLive
	}
	return ""
}

// resume continues a delivery that may have typed its text but never pressed
// Enter.
func (d *tabDelivery) resume(ctx context.Context, terminal TabTerminal, box composerObservation) bool {
	if reason := tabBoxBlocked(box); reason != "" {
		return d.wait(ctx, reason)
	}
	switch {
	case box.State == composerEmpty:
		return d.typeText(ctx, terminal)
	case box.holds(d.item.Text):
		return d.submit(ctx, terminal)
	}
	return d.unproven(ctx, tabReasonNotAlone)
}

// typeText types the text into an empty box and submits it once the box holds
// exactly that.
func (d *tabDelivery) typeText(ctx context.Context, terminal TabTerminal) bool {
	offset, err := d.inbox.transcripts.Size(ctx, d.queue.sessionID)
	if err != nil {
		return d.wait(ctx, "the transcript could not be read: "+err.Error())
	}
	now := d.inbox.now.Now()
	if !d.save(ctx, func(item *InboxItem) error {
		if now.After(item.ExpiresAt) {
			return errTabItemMoved
		}
		item.WriteStartedAt = now.Ptr()
		item.TranscriptOffset = &offset
		item.Reason = ""
		return nil
	}) {
		return false
	}
	if err := terminal.Type(ctx, d.item.Text); err != nil {
		return d.wait(ctx, "typing the text failed: "+err.Error())
	}
	box, err := d.awaitText(ctx, terminal)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		return d.wait(ctx, "the session's screen could not be read: "+err.Error())
	}
	if reason := tabBoxBlocked(box); reason != "" {
		return d.wait(ctx, reason)
	}
	switch {
	case box.holds(d.item.Text):
		return d.submit(ctx, terminal)
	case box.State == composerEmpty:
		// The person at the keyboard may have pressed Enter.
		return d.prove(ctx, tabReasonNotDrawn)
	}
	return d.unproven(ctx, tabReasonNotAlone)
}

// submit presses Enter. The caller has just seen the text, and only the text, in
// the box; what a person types from there on goes in with it, so nothing but the
// save happens in between.
func (d *tabDelivery) submit(ctx context.Context, terminal TabTerminal) bool {
	now := d.inbox.now.Now()
	if !d.save(ctx, func(item *InboxItem) error {
		item.SubmittedAt = now.Ptr()
		item.Reason = ""
		return nil
	}) {
		return false
	}
	if err := terminal.Type(ctx, enterKeyPress); err != nil {
		return d.wait(ctx, "pressing Enter failed: "+err.Error())
	}
	return d.prove(ctx, tabReasonNoProof)
}

// prove waits for the transcript to show the message. Without it the item ends
// unproven for the given reason.
func (d *tabDelivery) prove(ctx context.Context, reason string) bool {
	offset := *d.item.TranscriptOffset
	var proof *TabProof
	var err error
	d.inbox.timing.poll(ctx, d.inbox.timing.Proof, func() bool {
		proof, offset, err = d.find(ctx, offset)
		return proof != nil
	})
	switch {
	case proof != nil:
		return d.delivered(ctx, proof)
	case ctx.Err() != nil:
		return false
	case err != nil:
		return d.wait(ctx, "the transcript could not be read: "+err.Error())
	}
	return d.unproven(ctx, reason)
}

// awaitText reads the screen until the box holds the text or the wait is over, and
// returns the last reading.
func (d *tabDelivery) awaitText(ctx context.Context, terminal TabTerminal) (composerObservation, error) {
	var box composerObservation
	var err error
	d.inbox.timing.poll(ctx, d.inbox.timing.Draw, func() bool {
		var screen string
		screen, err = terminal.Screen(ctx)
		if err != nil {
			return false
		}
		box = observeComposer(screen)
		return box.Live && box.holds(d.item.Text)
	})
	return box, err
}

func (d *tabDelivery) find(ctx context.Context, offset int64) (*TabProof, int64, error) {
	return d.inbox.transcripts.Find(ctx, d.queue.sessionID, offset, d.item.Text)
}

func (d *tabDelivery) delivered(ctx context.Context, proof *TabProof) bool {
	at := proof.At
	if at == nil {
		at = d.inbox.now.Now().Ptr()
	}
	return d.save(ctx, func(item *InboxItem) error {
		item.State = DeliveredInboxItemState
		item.DeliveredAt = at
		item.TranscriptOffset = &proof.Offset
		item.Reason = ""
		return nil
	})
}

func (d *tabDelivery) unproven(ctx context.Context, reason string) bool {
	glog.Warningf("inbox item %s for session %s is unproven: %s", d.item.ID, d.queue.sessionID, reason)
	now := d.inbox.now.Now()
	return d.save(ctx, func(item *InboxItem) error {
		item.State = UnprovenInboxItemState
		item.ClosedAt = now.Ptr()
		item.Reason = reason
		return nil
	})
}

// wait leaves the item for a later run and says why. It always returns false.
func (d *tabDelivery) wait(ctx context.Context, reason string) bool {
	if ctx.Err() == nil && d.item.Reason != reason {
		d.save(ctx, func(item *InboxItem) error {
			item.Reason = reason
			return nil
		})
	}
	return false
}

// save stores a change to the item and reports whether it is on disk. A key may
// be pressed only after true, and never once the daemon is stopping.
func (d *tabDelivery) save(ctx context.Context, change func(item *InboxItem) error) bool {
	item, err := d.inbox.change(ctx, d.queue, d.item.ID, change)
	if err != nil {
		if !stderrors.Is(err, errTabItemMoved) {
			glog.Warningf("save inbox item %s failed: %v", d.item.ID, err)
		}
		return false
	}
	d.item = item
	return ctx.Err() == nil
}

// poll calls done until it returns true or total has passed. It calls it at least
// once.
func (t TabInboxTiming) poll(ctx context.Context, total time.Duration, done func() bool) {
	for waited := time.Duration(0); ctx.Err() == nil && !done(); waited += t.Poll {
		if t.Poll <= 0 || waited >= total {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(t.Poll):
		}
	}
}
