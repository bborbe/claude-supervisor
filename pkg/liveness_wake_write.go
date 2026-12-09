// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// This file ports `manager-wake.py`'s pane write: `composer_line` and `wake`.
//
// ⚠️ **It never reports WOKEN unverified.** It reads the composer line, treats our
// text still sitting there as a swallowed Enter and RE-PRESSES it, and reports WOKEN
// only when the composer cleared AND the prompt is visible in the pane — so a send
// that never landed is UNVERIFIED, not a false success.
//
// ⚠️ This is an ACTION, not a read: it reports its own outcome rather than collapsing
// a failure into an empty result.
const (
	// WakePromptGlyph is the composer's prompt character.
	WakePromptGlyph = "❯"
	// WakeWriteAttempts is how many sends a swallowed Enter gets.
	WakeWriteAttempts = 3
	// WakeComposerPolls is how many composer reads one attempt gets.
	WakeComposerPolls = 5
	// WakeSettleDelay lets the text reach the composer before the first read.
	WakeSettleDelay = 400 * time.Millisecond
	// WakePollDelay is the pause between composer reads.
	WakePollDelay = 500 * time.Millisecond
	// wakeHeadRunes bounds the prompt fragment matched against the pane.
	wakeHeadRunes = 40
)

// wakeQueuedHints are the composer states that mean the prompt was QUEUED rather than
// typed — still a success, but named so the operator can see it.
var wakeQueuedHints = []string{
	"queued message",
	"queued messages",
	"press up to edit queued",
}

// WakeWriteEffects are the pane write's side effects, injected.
type WakeWriteEffects struct {
	// SendText types one payload into the pane. `ok` false carries the reason.
	SendText func(ctx context.Context, paneID, payload string) (bool, string)
	// PaneText returns the pane's recent output.
	PaneText func(ctx context.Context, paneID string) string
	// Sleep pauses between reads. Nil uses the real clock.
	Sleep func(ctx context.Context, d time.Duration)
}

// ComposerLine is the last line carrying the prompt glyph, lead-stripped.
func ComposerLine(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		stripped := strings.TrimLeft(StripANSI(lines[i]), promptLead)
		if strings.HasPrefix(stripped, WakePromptGlyph) {
			return stripped, true
		}
	}
	return "", false
}

// TypeWake types the wake prompt and CONFIRMS it left the composer.
//
//nolint:gocognit // mirrors wake()'s confirmation loop; each outcome has its own spec
func TypeWake(
	ctx context.Context,
	paneID, prompt string,
	dryRun bool,
	fx WakeWriteEffects,
) string {
	if dryRun {
		return fmt.Sprintf("WOULD-WAKE pane=%s prompt=%s", paneID, pyRepr(prompt))
	}
	sleep := fx.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}

	head := prompt
	if idx := strings.Index(head, "\n"); idx >= 0 {
		head = head[:idx]
	}
	head = strings.TrimSpace(head)
	if len([]rune(head)) > wakeHeadRunes {
		head = string([]rune(head)[:wakeHeadRunes])
	}

	sawOurs := false
	for attempt := 0; attempt < WakeWriteAttempts; attempt++ {
		payload := "\r"
		if attempt == 0 {
			payload = prompt + "\r"
		}
		ok, reason := fx.SendText(ctx, paneID, payload)
		if !ok {
			return fmt.Sprintf("WAKE-FAILED pane=%s %s", paneID, reason)
		}
		sleep(ctx, WakeSettleDelay)
		for poll := 0; poll < WakeComposerPolls; poll++ {
			sleep(ctx, WakePollDelay)
			text := fx.PaneText(ctx, paneID)
			line, found := ComposerLine(text)
			if !found {
				continue
			}
			composer := strings.TrimSpace(strings.TrimPrefix(line, WakePromptGlyph))
			if composer == "" {
				if strings.Contains(text, head) {
					return fmt.Sprintf("WOKEN pane=%s prompt=%s", paneID, pyRepr(prompt))
				}
				// Not landed yet — keep polling this attempt, never claim success.
				continue
			}
			if strings.Contains(composer, head) {
				sawOurs = true
				break // still in the composer: swallowed Enter, retried next attempt
			}
			if hasQueuedHint(composer) {
				return fmt.Sprintf("WOKEN pane=%s prompt=%s (queued)", paneID, pyRepr(prompt))
			}
			return fmt.Sprintf("UNVERIFIED pane=%s prompt=%s — composer holds text this send did not write",
				paneID, pyRepr(prompt))
		}
	}
	if sawOurs {
		return fmt.Sprintf("FAILED pane=%s prompt=%s — the Enter was swallowed", paneID, pyRepr(prompt))
	}
	return fmt.Sprintf("UNVERIFIED pane=%s prompt=%s — the submit could not be confirmed",
		paneID, pyRepr(prompt))
}

// hasQueuedHint reports whether the composer shows a queued prompt.
func hasQueuedHint(composer string) bool {
	lower := strings.ToLower(composer)
	for _, hint := range wakeQueuedHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

// pyRepr renders a string the way Python's `repr` does for the values this line
// carries: single-quoted unless the value contains a single quote.
//
// ⚠️ Go's `%q` would emit DOUBLE quotes, so the line would not match the reference's
// `prompt={prompt!r}`.
func pyRepr(value string) string {
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + strings.ReplaceAll(value, "'", `\'`) + "'"
}
