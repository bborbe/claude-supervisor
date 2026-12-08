// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// FallbackTurnSender writes a turn through the first sender that can reach the
// session: the supervisor for a child this daemon holds, the pane for a tab
// session it does not.
//
// ⚠️ Measured 2026-12-04: `park-wake/wakes.jsonl` carried 2 179 `send-failed`
// records against 883 `no-manager`, and the managers they named (`c651e42e`
// 970, `0817a46b` 431, `d8f4586e` 262) are tab sessions — live in Claude Code's
// registry with a pid and a WezTerm pane, but not children of this daemon, so
// `Supervisor.Send` answered `ErrSessionNotFound` and the wake turn was never
// written. Only a not-held answer falls through: any other error is the primary
// sender's own failure and is reported unchanged, because an exited child's pane
// is not a delivery target.
type FallbackTurnSender struct {
	Primary  TurnSender
	Fallback TurnSender
}

// Send implements TurnSender.
func (s *FallbackTurnSender) Send(ctx context.Context, id string, text string) error {
	if s.Primary == nil {
		if s.Fallback == nil {
			return errors.New(ctx, "no turn sender configured")
		}
		return s.Fallback.Send(ctx, id, text)
	}
	err := s.Primary.Send(ctx, id, text)
	if err == nil {
		return nil
	}
	if s.Fallback == nil || !stderrors.Is(err, ErrSessionNotFound) {
		return err
	}
	return s.Fallback.Send(ctx, id, text)
}

// NewPaneTurnSender returns a TurnSender that writes a turn into a session's
// WezTerm pane, for a session this daemon does not hold.
//
// It joins session → registry pid → tty → pane, then uses `SendWhenReady` so a
// turn typed before the pane's composer is ready is not swallowed.
func NewPaneTurnSender(
	registry SessionRegistry,
	joiner PaneJoiner,
	tabs TabClient,
	now libtime.CurrentDateTimeGetter,
) TurnSender {
	return &paneTurnSender{registry: registry, joiner: joiner, tabs: tabs, now: now}
}

type paneTurnSender struct {
	registry SessionRegistry
	joiner   PaneJoiner
	tabs     TabClient
	now      libtime.CurrentDateTimeGetter
}

// Send implements TurnSender.
func (s *paneTurnSender) Send(ctx context.Context, id string, text string) error {
	if s.registry == nil || s.joiner == nil || s.tabs == nil || s.now == nil {
		return errors.New(ctx, "pane turn sender is not wired")
	}
	entries, err := s.registry.Live(ctx)
	if err != nil {
		return errors.Wrapf(ctx, err, "read the registry for %s failed", id)
	}
	pid := 0
	for _, entry := range entries {
		if entry.SessionID == id {
			pid = entry.PID
			break
		}
	}
	if pid == 0 {
		return errors.Wrapf(ctx, ErrSessionNotFound, "session %q is not live in the registry", id)
	}
	panes, err := s.joiner.PanesForPIDs(ctx, []int{pid})
	if err != nil {
		return errors.Wrapf(ctx, err, "join pid %d to a pane failed", pid)
	}
	pane, ok := panes[pid]
	if !ok || pane == "" {
		return errors.Wrapf(ctx, ErrKeepaliveNoPane, "session %q has no pane", id)
	}
	// ⚠️ The wake pair, not SendWhenReady's spawn pair: a long-idle manager pane
	// carries the dim next-prompt suggestion, which `ComposerReady` refuses (an
	// 8 s stall and a false `send-failed`), and its confirmation is a spinner over
	// an empty composer, not the echoed text on a raw escaped screen. This is the
	// same pair `FleetPusher` sends its wake with.
	if err := SendWhenReadyWith(ctx, s.tabs, pane, text, s.now, PaneIsReady, WakeConfirmed); err != nil {
		return errors.Wrapf(ctx, err, "send the wake to pane %s failed", pane)
	}
	return nil
}
