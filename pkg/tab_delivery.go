// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strings"
	"time"
	"unicode/utf8"

	libtime "github.com/bborbe/time"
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
	if d.item.WriteStartedAt != nil || d.item.SubmittedAt != nil {
		if settled, done := d.lookUp(ctx); done {
			return settled
		}
	}
	if d.item.SubmittedAt == nil && strings.HasPrefix(d.item.Text, "/") {
		// The transcript shows a queued command only once it runs, so sent during a
		// turn it could not be told from a lost one.
		status, err := d.inbox.status(ctx, d.queue.sessionID)
		if err != nil {
			return d.wait(ctx, "the session's status could not be read: "+err.Error())
		}
		if inTurn(status) {
			return d.wait(ctx, tabReasonTurn)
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
		if !box.Live || !box.holds(d.item.Text) {
			return d.prove(ctx, tabReasonNoProof)
		}
		if d.inbox.now.Now().Sub(*d.item.SubmittedAt) < libtime.Duration(d.inbox.timing.Proof) {
			return d.submit(ctx, terminal)
		}
		// By now the person may have taken it back from the queue on purpose.
		return d.unproven(ctx, tabReasonStillInBox)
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
		// The person may have pressed Enter. The transcript is written late, and
		// during a turn a queued message may be recorded without its text.
		if now := d.inbox.now.Now(); now.Sub(*d.item.WriteStartedAt) < libtime.Duration(d.inbox.timing.Proof) {
			return d.wait(ctx, tabReasonMaybeSent)
		}
		if status, err := d.inbox.status(ctx, d.queue.sessionID); err != nil || inTurn(status) {
			return d.wait(ctx, tabReasonMaybeSent)
		}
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
		if item.TranscriptOffset == nil {
			// Typed again, the item keeps its first offset: a late entry of the first
			// attempt proves it as well.
			item.TranscriptOffset = &offset
		}
		item.Reason = ""
		return nil
	}) {
		return false
	}
	if !d.typePieces(ctx, terminal) {
		return false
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

// typePieces types the text and reports whether all of it was typed.
func (d *tabDelivery) typePieces(ctx context.Context, terminal TabTerminal) bool {
	for index, piece := range tabTextPieces(d.item.Text) {
		if index > 0 {
			// A prompt that opened meanwhile would take the next piece, and a line of
			// one digit would choose an option.
			status, err := d.awaitStatus(ctx)
			if err != nil {
				return d.wait(ctx, tabReasonStatusTyping)
			}
			if status == "waiting" {
				return d.wait(ctx, tabReasonMenuTyping)
			}
		}
		if err := terminal.Type(ctx, piece); err != nil {
			return d.wait(ctx, "typing the text failed: "+err.Error())
		}
		if !d.inbox.timing.pause(ctx, d.inbox.timing.Piece) {
			return false
		}
	}
	return true
}

// awaitStatus reads the session's status and tries again for a moment when it
// cannot: Claude Code may be writing the file, and stopping would leave half a
// message in the box.
func (d *tabDelivery) awaitStatus(ctx context.Context) (string, error) {
	var status string
	var err error
	d.inbox.timing.poll(ctx, d.inbox.timing.Draw, func() bool {
		status, err = d.inbox.status(ctx, d.queue.sessionID)
		return err == nil
	})
	return status, err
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
	for attempt := 1; ; attempt++ {
		if err := terminal.Type(ctx, enterKeyPress); err != nil {
			return d.wait(ctx, "pressing Enter failed: "+err.Error())
		}
		if attempt >= tabEnterAttempts || !d.swallowed(ctx, terminal) {
			return d.prove(ctx, tabReasonNoProof)
		}
	}
}

// swallowed reports whether an Enter had no effect: some time later the box still
// holds the text, all of it and nothing else, and the transcript does not show it.
// An accepted Enter empties the box at once.
func (d *tabDelivery) swallowed(ctx context.Context, terminal TabTerminal) bool {
	offset := *d.item.TranscriptOffset
	found := false
	d.inbox.timing.poll(ctx, d.inbox.timing.Enter, func() bool {
		proof, next, err := d.find(ctx, offset)
		offset, found = next, proof != nil || err != nil
		return found
	})
	if found || ctx.Err() != nil {
		return false
	}
	screen, err := terminal.Screen(ctx)
	if err != nil {
		return false
	}
	box := observeComposer(screen)
	return box.Live && box.holds(d.item.Text)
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
	if status, err := d.inbox.status(ctx, d.queue.sessionID); err == nil && inTurn(status) {
		// Claude Code sometimes queues a message without recording its text, and
		// shows it only when the turn is over.
		if d.item.SubmittedAt == nil {
			return d.wait(ctx, tabReasonMaybeSent)
		}
		return d.wait(ctx, tabReasonMaybeQueued)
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

// leave takes the text this delivery typed out of the input box when the item
// ended without a submit, and reports whether the box is free of it.
//
// A command left in the input line reads as a person's draft: the box is not
// empty, so no later message is typed into the session (measured 2026-12-31: one
// unsent `/compact` held back an operator answer and 12 gate wakes for 35
// minutes).
//
// ⚠️ Only the text this delivery typed is removed: the whole text when the box
// holds exactly that, or the prefix left when a removal stopped halfway. A
// person's draft, a dialog or another message's text is left alone. false means
// the box could not be read, the removal failed, or it did not finish — the
// caller must not record the text as cleared then, and tries again later.
func (d *tabDelivery) leave(ctx context.Context) bool {
	if d.item.WriteStartedAt == nil || d.item.SubmittedAt != nil {
		return true
	}
	terminal, err := d.inbox.terminals.Resolve(ctx, d.queue.sessionID)
	if err != nil {
		return false
	}
	screen, err := terminal.Screen(ctx)
	if err != nil {
		return false
	}
	box := observeComposer(screen)
	remaining, ours := typedRemainder(box, d.item.Text)
	if !ours {
		switch {
		case box.State == composerEmpty:
			return true
		case box.State == composerText && d.item.ClearStartedAt != nil:
			// A removal of ours started, so part of what the box holds may be
			// this item's text — but it cannot be proven to be. Nothing is
			// deleted; the item stays uncleared and is tried again.
			glog.Warningf(
				"inbox item %s: the input box holds text that cannot be proven to be this item's own; nothing deleted",
				d.item.ID,
			)
			return false
		case box.State == composerText:
			// A draft that is no prefix of the text: a person's, or a typing that
			// stopped. Left alone.
			return true
		default:
			// A dialog or an unreadable screen says nothing yet.
			return false
		}
	}
	if !box.holds(d.item.Text) && d.item.ClearStartedAt == nil {
		// A prefix of the text with no removal of ours started: it may be a
		// person's draft, or a typing that stopped halfway. Left alone, and not
		// recorded as cleared: part of the item's text may still be in the box.
		return false
	}
	if d.item.ClearStartedAt == nil {
		now := d.inbox.now.Now()
		if err := d.inbox.stamp(ctx, d.queue, d.item.ID, func(item *InboxItem) {
			item.ClearStartedAt = now.Ptr()
		}); err != nil {
			glog.Warningf("recording the clear start of inbox item %s failed: %v", d.item.ID, err)
			return false
		}
		d.item.ClearStartedAt = now.Ptr()
	}
	backspaces := strings.Repeat(backspaceKey, utf8.RuneCountInString(remaining))
	if err := terminal.Type(ctx, backspaces); err != nil {
		glog.Warningf("clearing the typed text of inbox item %s failed: %v", d.item.ID, err)
		return false
	}
	cleared := false
	d.inbox.timing.poll(ctx, d.inbox.timing.Draw, func() bool {
		screen, err := terminal.Screen(ctx)
		if err != nil {
			return false
		}
		cleared = observeComposer(screen).State == composerEmpty
		return cleared
	})
	return cleared
}

// typedRemainder returns the part of text the input box still holds: the whole
// text, or the non-empty prefix a removal that stopped halfway left behind. ok is
// false when the box holds anything else.
func typedRemainder(box composerObservation, text string) (string, bool) {
	if box.State != composerText {
		return "", false
	}
	if box.holds(text) {
		return text, true
	}
	return box.holdsPrefix(text)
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

// tabTextPieces splits text into the parts that are typed one by one.
//
// The TUI takes a long burst of characters for a paste and shows `[Pasted text #1]`
// in its place, which cannot be compared with the text. A real paste is no way out:
// the session is then told that the text came from somewhere else, and an answer
// would not count as one. A line break is typed on its own: that is the key for a
// new line, while the same character inside a burst is part of a paste.
func tabTextPieces(text string) []string {
	var pieces []string
	for index, line := range strings.Split(text, "\n") {
		if index > 0 {
			pieces = append(pieces, "\n")
		}
		runes := []rune(line)
		for len(runes) > 0 {
			size := min(len(runes), tabPieceRunes)
			pieces = append(pieces, string(runes[:size]))
			runes = runes[size:]
		}
	}
	return pieces
}

// pause waits for the given time and reports whether it may go on.
func (t TabInboxTiming) pause(ctx context.Context, duration time.Duration) bool {
	if duration > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(duration):
		}
	}
	return ctx.Err() == nil
}

// poll calls done until it returns true or total has passed. It calls it at least
// once.
func (t TabInboxTiming) poll(ctx context.Context, total time.Duration, done func() bool) {
	// Real time on purpose, and the time done itself takes counts: reading a screen
	// may take longer than the pause.
	deadline := time.Now().Add(total)
	for ctx.Err() == nil && !done() {
		if t.Poll <= 0 || !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(t.Poll):
		}
	}
}
