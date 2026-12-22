// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// applyInit folds a `system/init` event into the session.
//
// The mode is taken from init on every turn, not only the first: init is
// re-emitted for each turn, so a mode changed on a running child appears here on
// the next one. Reading it only at startup would pin the field to the spawn
// value and report a stale mode as current.
func (c *child) applyInit(event map[string]any) {
	if model, ok := event["model"].(string); ok && model != "" && c.session.Model == "" {
		c.session.Model = model
		c.session.ModelSource = "init"
	}
	if mode, ok := event["permissionMode"].(string); ok && mode != "" {
		c.session.PermissionMode = mode
	}
	if c.session.State == StateStarting {
		c.session.State = StateIdle
	}
	// init is re-emitted for every turn, so this clear runs more than once on a
	// running child; it is idempotent, and the first one is what removes the
	// point before the deadline could act on it.
	c.session.Stall = nil
}

// resumeNotificationReason is the CLI's reason on the synthetic task notification
// it replays on resume for a background task the previous session left unfinished.
const resumeNotificationReason = "unfinished_at_resume"

// applyResumeNotification records that the CLI is about to run a turn of its own
// for a notification replayed from the previous session.
//
// ⚠️ Only the resume-replay reason qualifies. A background task that genuinely
// finished also arrives as a task_notification, and that one IS a turn of work;
// treating it as CLI bookkeeping would leave the daemon's turn open forever.
func (c *child) applyResumeNotification(event map[string]any) {
	if reason, _ := event["reason"].(string); reason != resumeNotificationReason {
		return
	}
	c.resumeNotificationPending = true
	c.resumeNotificationSeen = true
}

// applyResult folds a `result` event into the child's turn bookkeeping.
//
// ⚠️ Two classes of result are NOT this daemon's turn closing, and treating
// either as one is the defect this guards:
//
//   - a REPLAYED result. On a resume the child appends to the previous session's
//     events.jsonl, and the tailer replays that whole history. Those results
//     closed turns written by a daemon that is gone; decrementing the fresh
//     prompt turn's counter (or popping it) for one of them closed a turn that
//     had not been acted on.
//   - a LIVE result that closes the CLI's own resume-notification turn. The CLI
//     replays an undelivered background task as a turn of its own
//     (`task_notification reason=unfinished_at_resume` → `init` → `result
//     num_turns=0`) and then runs the next queued turn. Closing the daemon's
//     prompt turn here stopped the child before the prompt was read — measured
//     2026-12-08, `01c7124a` events 29811–29813.
//
// Only a live result with no resume notification outstanding closes the turn the
// daemon wrote.
func (c *child) applyResult(event map[string]any, replayed bool) {
	c.session.State = StateIdle
	if replayed {
		// A replayed result closes the adopted turn the replay built up, so the
		// next replayed assistant message starts a fresh one.
		c.zeroTurns.closeAdopted()
		return
	}
	if c.resumeNotificationPending {
		// The CLI's own turn, not ours. The caller's prompt is still queued and the
		// CLI runs it next; leave the daemon's turn open so nothing stops the child
		// at this boundary.
		c.resumeNotificationPending = false
		return
	}
	if c.pendingTurns > 0 {
		c.pendingTurns--
	}
	// Pop the turn this result closes, so the retry decision below and the exit
	// record are both about THAT turn rather than the newest one written.
	c.zeroTurns.close()
	c.recordTurnVerdict(event, c.closedTurnLocked())
	// Before checkTerminalTask: its goroutine must already see the reservation.
	c.inboxTurnClosedLocked(c.closedTurnLocked())
	c.checkTerminalTask()
}

// applyControlResponse stores the mode a set_permission_mode answer reports.
// Without this the change would be visible only in the HTTP response that asked
// for it: GET would keep reporting whatever the last init event said, which is
// the mode the child started with. Measured 2026-10-29 — a change answered
// `acceptEdits` left the session reading `default` until the next turn's init.
//
// A `mode` field is the discriminator rather than a request id: no other control
// response this wrapper reads carries one, and tracking ids here would duplicate
// the waiter that already does.
func (c *child) applyControlResponse(event map[string]any) {
	response, ok := event["response"].(map[string]any)
	if !ok {
		return
	}
	if subtype, _ := response["subtype"].(string); subtype != "success" {
		return
	}
	inner, ok := response["response"].(map[string]any)
	if !ok {
		return
	}
	if mode, ok := inner["mode"].(string); ok && mode != "" {
		c.session.PermissionMode = mode
	}
}

// applyStreamEvent moves the session to generating at a message boundary, and
// deliberately NOT back to idle at one.
//
// `message_start` opens an assistant message, which means a turn is under way.
// `message_stop` closes a MESSAGE, not the turn: a turn that emits two assistant
// messages carries one `message_stop` in the middle of it, so treating it as the
// turn end writes `idle` inside a live turn. The turn ends at the `result`
// event, which `apply` folds. A state that reads `idle` mid-turn is the
// constant-idle defect the session record exists to remove.
func (c *child) applyStreamEvent(event map[string]any) {
	inner, ok := event["event"].(map[string]any)
	if !ok {
		return
	}
	if inner["type"] == "message_start" {
		c.session.State = StateGenerating
	}
}
