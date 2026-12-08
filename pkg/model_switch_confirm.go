package pkg

import (
	"context"
	"strings"
	"time"
)

// modelSwitchConfirmAttempts and modelSwitchConfirmInterval bound how long the
// confirmation is waited for: 15 × 200ms. The dialog paints within a frame or
// two of the command being submitted, so the wait is generous; a send that
// produced no dialog must not pay more than this.
const modelSwitchConfirmAttempts = 15

// modelSwitchConfirmInterval is a variable so a spec can shrink the wait; the
// production value keeps the whole confirm under three seconds.
var modelSwitchConfirmInterval = 200 * time.Millisecond

// modelSwitchAsked reports whether the pane is showing Claude Code's
// mid-conversation model-switch confirmation.
//
// Both phrases are load-bearing: "Switch model?" alone also appears in the
// harness's own documentation output, and "Enter to confirm" is shared with
// other dialogs, so neither identifies this one on its own.
func modelSwitchAsked(screen string) bool {
	plain := StripANSI(screen)
	return strings.Contains(plain, "Switch model?") &&
		strings.Contains(plain, "Enter to confirm")
}

// ConfirmModelSwitch presses Enter when a `/model <name>` send left the harness
// asking for confirmation, and does nothing for any other command.
//
// Why this exists: measured 2026-12-08 on the live daemon, a tab session given
// `/model claude-haiku-5-5` typed the command, submitted it, and then painted
//
//	Switch model?
//	Your next response will be slower and use more tokens
//	This conversation is cached for the current model. Switching to Haiku 5.5
//	means the full history gets re-read.
//	❯ 1. Yes, switch to Haiku 5.5
//	  2. No, go back
//	Enter to confirm · Esc to cancel
//
// so the switch never happened and the pane was left holding a dialog. The
// headless path has no such dialog; `/effort` has none in either mode.
//
// The default option ("Yes") is the one Enter selects, which is the command the
// caller already asked for. A pane that shows no dialog within the timeout is
// left untouched — a bare Enter on an idle composer would submit an empty turn.
func ConfirmModelSwitch(
	ctx context.Context,
	tabs TabClient,
	paneID string,
	command string,
) error {
	if !strings.HasPrefix(command, "/model ") {
		return nil
	}
	for attempt := 0; attempt < modelSwitchConfirmAttempts; attempt++ {
		screen, err := tabs.Text(ctx, paneID)
		if err != nil {
			// The command was already delivered. A pane read that fails here is
			// not a delivery failure, and reporting one would tell the caller the
			// command never landed when it did — so the confirm is best-effort.
			return nil
		}
		if modelSwitchAsked(screen) {
			return tabs.SendText(ctx, paneID, "")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(modelSwitchConfirmInterval):
		}
	}
	return nil
}
