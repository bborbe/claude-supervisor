// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/bborbe/errors"
)

// fakeDurable supplies the durable half of the Supervisor interface to a test
// double that does not model it.
//
// Embedded rather than re-implemented per double: Adopt, Drain and SubscribeFrom
// describe a daemon's relationship to a restart, and a double that only exercises
// a sequencer or a roster has nothing to say about one. They panic rather than
// returning a zero value, because a zero value here reads as "nothing was
// adopted" or "nothing to drain" — a test double silently answering a question it
// was never built to answer.
type fakeDurable struct{}

func (fakeDurable) Adopt(context.Context) (AdoptReport, error) { return AdoptReport{}, nil }

func (fakeDurable) Drain(context.Context, time.Duration) DrainReport { return DrainReport{} }

func (fakeDurable) EnforceStartupDeadline(context.Context) int { return 0 }

// Enqueue answers as a supervisor that holds no child does. A double embedding
// this stands in for a daemon whose sessions are tabs, so "not found" is the true
// answer and the fleet path under test keeps its pane behaviour.
func (fakeDurable) Enqueue(ctx context.Context, id string, _ InboxRequest) (InboxItem, bool, error) {
	return InboxItem{}, false, errors.Wrapf(ctx, ErrSessionNotFound, "unknown session %q", id)
}

func (fakeDurable) Inbox(ctx context.Context, id string) ([]InboxItem, error) {
	return nil, errors.Wrapf(ctx, ErrSessionNotFound, "unknown session %q", id)
}

func (fakeDurable) SweepInbox(context.Context) {}

func (fakeDurable) SubscribeFrom(
	context.Context, string, int,
) ([]Event, int, <-chan Event, func(), error) {
	panic("SubscribeFrom is not modelled by this test double")
}
