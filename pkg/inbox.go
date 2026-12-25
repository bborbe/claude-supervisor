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

// Terminal reports whether the item can no longer change: it ran, expired, or
// its session ended. Retention may drop only terminal items.
func (s InboxItemState) Terminal() bool {
	return s == RanInboxItemState || s == ExpiredInboxItemState || s == SessionEndedInboxItemState
}

// Contains reports whether state is in the collection.
func (s InboxItemStates) Contains(state InboxItemState) bool {
	return collection.Contains(s, state)
}

// InboxItem is one message or slash command recorded for a headless child, and
// what became of it.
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
		if !isAllowedSlashCommand(request.Text) && !isAllowedGoalCommand(request.Text) {
			return InboxItem{}, errors.Wrapf(
				ctx, ErrSlashCommandNotAllowed,
				"command %q is not allowlisted (allowed: %s, /goal <condition>)",
				request.Text, allowedSlashCommandSummary(),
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
