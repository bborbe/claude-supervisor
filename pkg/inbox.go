// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/collection"
	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/bborbe/validation"
)

// InboxItemKind says what an inbox item is written to the child as.
type InboxItemKind string

// Recognised InboxItemKind values. AvailableInboxItemKinds mirrors this set.
const (
	// MessageInboxItemKind is a plain prompt, answered by the model.
	MessageInboxItemKind InboxItemKind = "message"
	// SlashCommandInboxItemKind is an allowlisted slash command, run by the
	// child itself rather than sent to a model.
	SlashCommandInboxItemKind InboxItemKind = "slash-command"
)

// InboxItemKinds is a collection of InboxItemKind values.
type InboxItemKinds []InboxItemKind

// AvailableInboxItemKinds lists every kind an inbox item may carry.
var AvailableInboxItemKinds = InboxItemKinds{
	MessageInboxItemKind,
	SlashCommandInboxItemKind,
}

// String returns the kind as its wire value.
func (k InboxItemKind) String() string {
	return string(k)
}

// Validate reports whether the kind is one of AvailableInboxItemKinds.
func (k InboxItemKind) Validate(ctx context.Context) error {
	if !AvailableInboxItemKinds.Contains(k) {
		return errors.Wrapf(ctx, validation.Error, "unknown inbox item kind '%s'", k)
	}
	return nil
}

// Contains reports whether kind is in the collection.
func (k InboxItemKinds) Contains(kind InboxItemKind) bool {
	return collection.Contains(k, kind)
}

// InboxItemState is where an inbox item stands between being recorded and being
// settled.
type InboxItemState string

// Recognised InboxItemState values. AvailableInboxItemStates mirrors this set.
const (
	// AcceptedInboxItemState is recorded and not yet written to the child.
	AcceptedInboxItemState InboxItemState = "accepted"
	// DeliveredInboxItemState is written to the child's stdin; its turn has not
	// closed yet.
	DeliveredInboxItemState InboxItemState = "delivered"
	// RanInboxItemState means the turn that carried the item closed.
	RanInboxItemState InboxItemState = "ran"
	// ExpiredInboxItemState means the item waited past its deadline and was never
	// written.
	ExpiredInboxItemState InboxItemState = "expired"
	// SessionEndedInboxItemState means the child left before the item settled.
	SessionEndedInboxItemState InboxItemState = "session-ended"
	// UnprovenInboxItemState means keys were sent to a tab session and its
	// transcript never showed the message. It may have arrived, so it is never
	// sent again. A headless item never gets here: its write returns an error.
	UnprovenInboxItemState InboxItemState = "unproven"
)

// InboxItemStates is a collection of InboxItemState values.
type InboxItemStates []InboxItemState

// AvailableInboxItemStates lists every state an inbox item may be in.
var AvailableInboxItemStates = InboxItemStates{
	AcceptedInboxItemState,
	DeliveredInboxItemState,
	RanInboxItemState,
	ExpiredInboxItemState,
	SessionEndedInboxItemState,
	UnprovenInboxItemState,
}

// String returns the state as its wire value.
func (s InboxItemState) String() string {
	return string(s)
}

// Validate reports whether the state is one of AvailableInboxItemStates.
func (s InboxItemState) Validate(ctx context.Context) error {
	if !AvailableInboxItemStates.Contains(s) {
		return errors.Wrapf(ctx, validation.Error, "unknown inbox item state '%s'", s)
	}
	return nil
}

// Terminal reports whether the item can no longer change: it ran, expired, its
// session ended, or its delivery stayed unproven. Retention may drop only
// terminal items.
func (s InboxItemState) Terminal() bool {
	return s == RanInboxItemState || s == ExpiredInboxItemState ||
		s == SessionEndedInboxItemState || s == UnprovenInboxItemState
}

// Contains reports whether state is in the collection.
func (s InboxItemStates) Contains(state InboxItemState) bool {
	return collection.Contains(s, state)
}

// InboxItem is one message or slash command recorded for a session, and what
// became of it.
type InboxItem struct {
	ID          string            `json:"id"`
	Kind        InboxItemKind     `json:"kind"`
	Text        string            `json:"text"`
	State       InboxItemState    `json:"state"`
	AcceptedAt  libtime.DateTime  `json:"accepted_at"`
	DeliveredAt *libtime.DateTime `json:"delivered_at,omitempty"`
	ClosedAt    *libtime.DateTime `json:"closed_at,omitempty"`
	ExpiresAt   libtime.DateTime  `json:"expires_at"`
	// Reason says why the item stands where it does when the state alone does not:
	// the last failed write, or a close that was never observed.
	Reason string `json:"reason,omitempty"`
	// AnswerID is the attention answer generation this message carries, when it
	// carries one. ⚠️ It is the idempotency key of the inbox: a repeated message
	// with the same answer id is delivered once, never twice — the answer a
	// session already received is not written to it again.
	AnswerID string `json:"answer_id,omitempty"`
	// WriteStartedAt, SubmittedAt and TranscriptOffset say how far a delivery into
	// a tab session got: each is on disk before the key press it stands for, so a
	// successor daemon knows which keys may have been sent. They are never set on a
	// headless item.
	//
	// WriteStartedAt is when the daemon was about to type the text.
	WriteStartedAt *libtime.DateTime `json:"write_started_at,omitempty"`
	// SubmittedAt is when the daemon was about to press Enter.
	SubmittedAt *libtime.DateTime `json:"submitted_at,omitempty"`
	// TranscriptOffset is where the search for the message starts: the
	// transcript's size before typing, and once delivered the entry that proved it.
	TranscriptOffset *int64 `json:"transcript_offset,omitempty"`
	// ClearStartedAt is when the daemon began taking the text this item typed out
	// of the input box again, after the item ended without a submit. It is on disk
	// before the first backspace, so a prefix left by a removal that stopped
	// halfway is known to be the item's own text and not a person's draft.
	ClearStartedAt *libtime.DateTime `json:"clear_started_at,omitempty"`
	// ClearedAt is when the text this item typed was taken out of the input box
	// again after the item ended without a submit. An unsent command left in the
	// box reads as a person's draft and holds back every later message.
	ClearedAt *libtime.DateTime `json:"cleared_at,omitempty"`
	// turn is the sequence number of the turn that carries a delivered item. It
	// is process-local on purpose: turn numbers restart with the daemon, so a
	// persisted one would match an unrelated turn of the successor and report a
	// close nobody observed.
	turn uint64
}

// InboxRequest is what a caller asks the inbox to record.
type InboxRequest struct {
	// Text is the message, or the slash command when it begins with `/`.
	Text string
	// ExpiresIn is how long the item may wait for a turn boundary. Zero means
	// DefaultInboxExpiry.
	ExpiresIn time.Duration
	// AnswerID is the attention answer generation this message carries, when it
	// carries one. It makes the message idempotent: a second request with the
	// same answer id returns the existing item and is not delivered again.
	AnswerID string
}

// InboxEnqueuer records one item for a child the supervisor holds. It is the one
// method the fleet path needs, so a fleet run can be exercised without a
// supervisor.
type InboxEnqueuer interface {
	Enqueue(ctx context.Context, id string, request InboxRequest) (InboxItem, bool, error)
}

const (
	// DefaultInboxExpiry is how long an item waits for a turn boundary when the
	// caller names no deadline.
	DefaultInboxExpiry = 60 * time.Minute
	// InboxSweepInterval is how often SweepInbox should be called. It bounds how
	// long an item waits once the thing that blocked it — a parked question, a
	// running sequence — is gone, since neither of those ends with a turn result.
	InboxSweepInterval = 5 * time.Second
	// inboxRetainedTerminal is how many settled items one child keeps for reading.
	inboxRetainedTerminal = 50
	// InboxMaxPending is how many unsettled items one child may hold. Retention
	// never drops an unsettled item, every transition rewrites the whole list into
	// the session record, and a pending item keeps a headless worker alive — so
	// without a bound one caller could grow all three for as long as it kept
	// posting.
	InboxMaxPending = 100
	// inboxReasonCloseUnobserved marks a delivered item whose turn was still open
	// when the child left.
	inboxReasonCloseUnobserved = "delivered, but the session ended before its turn closed"
	// inboxReasonRestarted marks a delivered item a successor daemon restored.
	inboxReasonRestarted = "daemon restarted before the turn closed"
)

// newInboxItem validates a request and builds the item it describes.
//
// Text beginning with `/` is a slash command and must be on the allowlist: the
// child runs it as a command, so what can be queued has to be the same reviewable
// set run_slash_command admits. The one addition is a `/goal <condition>` line,
// which set_goal and the fleet goal verb write into a busy child's inbox so the
// goal runs at its next turn boundary; it is validated by the goal path's own
// rules rather than by the slash allowlist, because `/goal` carries free text.
// Anything else is a message.
func newInboxItem(
	ctx context.Context,
	request InboxRequest,
	now libtime.DateTime,
) (InboxItem, error) {
	if strings.TrimSpace(request.Text) == "" {
		return InboxItem{}, errors.Wrapf(ctx, ErrInvalidInboxRequest, "text is required")
	}
	if request.ExpiresIn < 0 {
		return InboxItem{}, errors.Wrapf(ctx, ErrInvalidInboxRequest,
			"expiry %s is negative", request.ExpiresIn)
	}
	kind := MessageInboxItemKind
	if strings.HasPrefix(request.Text, "/") {
		if !isAllowedInboxCommand(request.Text) {
			return InboxItem{}, errors.Wrapf(
				ctx, ErrSlashCommandNotAllowed,
				"command %q is not allowlisted (allowed: %s, %s, /goal <condition>)",
				request.Text, allowedSlashCommandSummary(), strings.Join(inboxOnlySlashCommands, ", "),
			)
		}
		kind = SlashCommandInboxItemKind
	}
	expiresIn := request.ExpiresIn
	if expiresIn == 0 {
		expiresIn = DefaultInboxExpiry
	}
	return InboxItem{
		ID:         newID(),
		Kind:       kind,
		Text:       request.Text,
		State:      AcceptedInboxItemState,
		AcceptedAt: now,
		ExpiresAt:  now.Add(libtime.Duration(expiresIn)),
		AnswerID:   request.AnswerID,
	}, nil
}

// acceptInboxItem appends item to a session's items, or returns the one already
// there that it repeats. Both kinds of session record through it, so what
// collapses and when an inbox is full cannot differ between them.
//
// The caller holds the lock of items, so the order is decided here. The item's time
// was taken before that lock: of two requests at once, the later one in the queue can
// carry the earlier time. It is moved behind the item before it, so that sorting by
// accepted_at gives the order of delivery.
func acceptInboxItem(
	ctx context.Context,
	sessionID string,
	items []InboxItem,
	item InboxItem,
) (updated []InboxItem, stored InboxItem, deduplicated bool, err error) {
	if existing, ok := repeatedInboxItem(items, item); ok {
		return items, existing, true, nil
	}
	if pending := pendingInboxItems(items); pending >= InboxMaxPending {
		return nil, InboxItem{}, false, errors.Wrapf(ctx, ErrInboxFull,
			"session %q already holds %d unsettled inbox items", sessionID, pending)
	}
	if last := len(items) - 1; last >= 0 && !item.AcceptedAt.After(items[last].AcceptedAt) {
		item.AcceptedAt = items[last].AcceptedAt.Add(libtime.Duration(time.Microsecond))
	}
	return trimInboxItems(append(items, item)), item, false, nil
}

// provenInTab reports whether a tab's transcript showed the item. Only a tab's item
// carries an offset.
func (i InboxItem) provenInTab() bool {
	return i.TranscriptOffset != nil && i.DeliveredAt != nil
}

// repeatedInboxItem returns the recorded item that the new one repeats.
func repeatedInboxItem(items []InboxItem, item InboxItem) (InboxItem, bool) {
	// A slash command is idempotent while it waits: two reloads queued behind one
	// turn would run back to back for nothing. A message is content, and the same
	// sentence sent twice is two messages.
	if item.Kind == SlashCommandInboxItemKind {
		for _, existing := range items {
			if existing.State == AcceptedInboxItemState &&
				existing.Kind == item.Kind && existing.Text == item.Text {
				return existing, true
			}
		}
	}
	return RepeatedInboxAnswer(items, item.AnswerID)
}

// RepeatedInboxAnswer returns the item that already carries the answer.
//
// ⚠️ An attention answer is idempotent by its answer id, whatever its text:
// a repeated message carrying the same answer generation is the same decision,
// not two messages — the session must receive it once. An item that EXPIRED
// undelivered (or whose session ended before it settled) does not hold the
// answer id: the answer never reached the session, so a redelivery may land.
// An unproven one does hold it: it may have arrived. So does one of a tab that
// ended after the transcript had shown the answer: a tab is resumed under the
// same id, and would get the answer a second time.
func RepeatedInboxAnswer(items []InboxItem, answerID string) (InboxItem, bool) {
	if answerID == "" {
		return InboxItem{}, false
	}
	for _, existing := range items {
		if existing.AnswerID != answerID ||
			existing.State == ExpiredInboxItemState ||
			existing.State == SessionEndedInboxItemState && !existing.provenInTab() {
			continue
		}
		return existing, true
	}
	return InboxItem{}, false
}

// pendingInboxItems counts the items not yet settled.
func pendingInboxItems(items []InboxItem) int {
	pending := 0
	for _, item := range items {
		if !item.State.Terminal() {
			pending++
		}
	}
	return pending
}

// expireInboxItems turns every accepted item past its deadline into `expired`, in
// place, and reports whether it changed one. Such an item is never written: a
// caller that named a deadline is saying the item is worthless after it. An item
// the daemon already typed into a tab is left alone, `expired` would say it was
// never written.
func expireInboxItems(items []InboxItem, now libtime.DateTime) bool {
	changed := false
	for index := range items {
		item := &items[index]
		if item.State != AcceptedInboxItemState || item.WriteStartedAt != nil ||
			!now.After(item.ExpiresAt) {
			continue
		}
		item.State = ExpiredInboxItemState
		item.ClosedAt = now.Ptr()
		changed = true
	}
	return changed
}

// trimInboxItems drops the oldest terminal items beyond the retention bound. A
// non-terminal item is never dropped: it is still owed a delivery or a close.
func trimInboxItems(items []InboxItem) []InboxItem {
	terminal := 0
	for _, item := range items {
		if item.State.Terminal() {
			terminal++
		}
	}
	drop := terminal - inboxRetainedTerminal
	if drop <= 0 {
		return items
	}
	kept := make([]InboxItem, 0, len(items)-drop)
	for _, item := range items {
		if drop > 0 && item.State.Terminal() {
			drop--
			continue
		}
		kept = append(kept, item)
	}
	return kept
}
