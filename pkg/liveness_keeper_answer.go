// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"time"
)

// This file ports `fleet-keeper.py`'s answer gate: `act_on_answer` and
// `act_on_fresh_answer`.
//
// The gate is what makes `resume it` real, and it is the reason the keeper's
// report-only ruling still allows exactly one spawn: the operator answers a card,
// and only that answer — corroborated, bounded and used at most once — reaches a
// restart.
//
// ⚠️ **Every answer is used at most once, and the marker is written BEFORE the
// resume.** A tick that dies mid-resume must never become a second resume.
const (
	// FleetKeeperResumeSettle is how long a transcript must be silent before the death
	// is corroborated.
	FleetKeeperResumeSettle = 300.0
)

// FleetKeeperAnswerEffects are the gate's side effects, injected.
type FleetKeeperAnswerEffects struct {
	// AnswerOf returns the card's answer option and the store's answer epoch.
	// `known` false means unanswered or unreadable.
	AnswerOf func(ctx context.Context, itemID string) (option string, answeredAt float64, known bool)
	// Corroborate reports whether every independent read agrees the session is gone.
	Corroborate func(ctx context.Context, sessionID string, nowEpoch float64) (ok bool, why string, retryable bool)
	// LoadEpisodes / SaveEpisodes own `episodes.json`.
	LoadEpisodes func(ctx context.Context) map[string]map[string]any
	SaveEpisodes func(ctx context.Context, episodes map[string]map[string]any) bool
	// ResumeAbsent runs the one resume this keeper holds.
	ResumeAbsent func(ctx context.Context, sessionID string) (bool, string)
	// RestartFresh runs the lapse restart — the keeper's only kill path.
	RestartFresh func(ctx context.Context, sessionID string) (bool, string)
	// Notify posts one card.
	Notify func(ctx context.Context, dedupKey, payload string, options []string) string
	// Logf writes one keeper log line.
	Logf func(ctx context.Context, line string)
}

// ActOnAnswer runs the resume once for this card: only on `resume it`, only on a
// corroborated death, only once.
//
// It returns whether the resume RAN. `false` covers every no-op: an already-consumed
// answer, an answer that is not ours, a held answer inside the defer window, and an
// answer consumed unrun.
//
//nolint:funlen // mirrors act_on_answer's ordered steps; the ORDER is the guard and is asserted
func ActOnAnswer(
	ctx context.Context,
	now time.Time,
	sessionID, condition, itemID string,
	fx FleetKeeperAnswerEffects,
) bool {
	nowEpoch := float64(now.UnixNano()) / 1e9
	episodes := fx.LoadEpisodes(ctx)
	episode := episodes[condition]
	if episode == nil {
		episode = map[string]any{}
	}

	if consumed, ok := episode["consumed_item"].(string); ok && consumed == itemID {
		// ⚠️ The answer is spent. A second resume from the same answer is the exact
		// failure the pre-written marker exists to prevent.
		return false
	}

	option, answeredAt, known := fx.AnswerOf(ctx, itemID)
	if !known || option != FleetKeeperResumeOption {
		// Not answered, or answered with something that is not the resume. `acknowledge`
		// is not a resolution and resumes nothing.
		return false
	}

	// The bound runs from the STORE's answer time when it has one, else from first
	// sight — so a keeper that was down for hours does not hand an hours-old answer a
	// fresh window.
	seen := nowEpoch
	seenItem, _ := episode["answer_seen_item"].(string)
	seenAt, hasSeenAt := episode["answer_seen_at"].(float64)
	if seenItem == itemID && hasSeenAt {
		seen = seenAt
	} else if answeredAt > 0 {
		seen = answeredAt
	}
	episode["answer_seen_at"] = seen
	episode["answer_seen_item"] = itemID

	ok, why, retryable := fx.Corroborate(ctx, sessionID, nowEpoch)
	if !ok && retryable && nowEpoch-seen < FleetKeeperResumeDeferMax.Seconds() {
		// A transient miss that may clear: wait, but tell the operator once.
		fx.Logf(ctx, fmt.Sprintf("resume answered for %s, waiting — %s",
			cutRunes(sessionID, 8), why))
		heldItem, _ := episode["held_noticed"].(string)
		firstNotice := heldItem != itemID
		episode["held_noticed"] = itemID
		episodes[condition] = episode
		// Posted only once the marker that suppresses the NEXT post is on disk: an
		// unwritable record would repost the held card every tick, for the whole wait.
		if fx.SaveEpisodes(ctx, episodes) && firstNotice {
			fx.Notify(ctx, "fleet-keeper-resume-held-"+itemID, fmt.Sprintf(
				"You answered '%s' for the fleet manager (session %s). Not run yet: %s. The "+
					"keeper waits at most %d min from your answer for that to clear, then drops "+
					"it unrun.",
				FleetKeeperResumeOption, cutRunes(sessionID, 8), why,
				int(FleetKeeperResumeDeferMax.Minutes())),
				[]string{FleetKeeperAcknowledgeOption})
		}
		return false
	}

	// ⚠️ The marker is written BEFORE the resume. If it cannot be written, the resume is
	// REFUSED: an unpersisted marker means a tick that dies mid-resume would resume
	// again, which is the one thing the gate exists to prevent.
	episode["consumed_item"] = itemID
	episodes[condition] = episode
	if !fx.SaveEpisodes(ctx, episodes) {
		fx.Logf(ctx, fmt.Sprintf("cannot persist the answer marker for %s; refusing to resume",
			cutRunes(sessionID, 8)))
		return false
	}

	if !ok {
		// A final miss — the session is alive, or its silence cannot be measured. Both
		// are final, so the answer is consumed UNRUN rather than retried forever.
		reason := why
		if retryable {
			reason = fmt.Sprintf("%s, still after %ds", why, int(nowEpoch-seen))
		}
		fx.Logf(ctx, fmt.Sprintf("resume answer for %s consumed UNRUN — %s",
			cutRunes(sessionID, 8), reason))
		fx.Notify(ctx, "fleet-keeper-resume-dropped-"+itemID, fmt.Sprintf(
			"Your '%s' for the fleet manager (session %s) was NOT run and is now used up: %s. "+
				"If it is still dead, the next card asks again.",
			FleetKeeperResumeOption, cutRunes(sessionID, 8), reason),
			[]string{FleetKeeperAcknowledgeOption})
		return false
	}

	done, detail := fx.ResumeAbsent(ctx, sessionID)
	outcome := "ok"
	if !done {
		outcome = "FAILED"
	}
	fx.Logf(ctx, fmt.Sprintf("resume of %s on answer %s: %s — %s",
		cutRunes(sessionID, 8), itemID, outcome, detail))
	if done {
		fx.Notify(ctx, "fleet-keeper-resumed-"+itemID, fmt.Sprintf(
			"Resumed the fleet manager (session %s) on your answer: %s. It must re-arm its loop "+
				"(/supervisor:fleet-loop) — a dead session's jobs died with it.",
			cutRunes(sessionID, 8), detail), []string{FleetKeeperAcknowledgeOption})
	} else {
		fx.Notify(ctx, "fleet-keeper-resumed-"+itemID, fmt.Sprintf(
			"The resume you asked for did NOT complete for session %s: %s. Nothing was killed.",
			cutRunes(sessionID, 8), detail), []string{FleetKeeperAcknowledgeOption})
	}
	return done
}

// ActOnFreshAnswer runs the lapse restart, the keeper's only kill path, once for this
// card.
//
// ⚠️ It is reached from exactly one place — the `restart fresh` answer to a lapse's
// own card — and it is the only kill this package holds. It requires the session to be
// LIVE and the lapse to still be open, so an answer that arrives after the manager
// recovered does not kill a healthy one.
func ActOnFreshAnswer(
	ctx context.Context,
	now time.Time,
	sessionID string,
	lapse *FleetKeeperLapse,
	live string,
	fx FleetKeeperAnswerEffects,
) bool {
	nowEpoch := float64(now.UnixNano()) / 1e9
	if lapse == nil || sessionID == "" {
		return false
	}
	// The card this answer belongs to is the lapse's own reported item.
	itemID := lapse.Reported
	if itemID == "" {
		return false
	}
	if lapse.FreshConsumed == itemID {
		return false
	}
	option, _, known := fx.AnswerOf(ctx, itemID)
	if !known || option != FleetKeeperFreshOption {
		// `acknowledge` restarts nothing.
		return false
	}
	// ⚠️ A non-live manager is never restarted fresh: the card offered the option only
	// because it was live, and an answer that arrives after it died is not a licence to
	// kill.
	if live != "LIVE" {
		fx.Logf(ctx, fmt.Sprintf("fresh restart answered for %s but it is %s, not LIVE — not run",
			cutRunes(sessionID, 8), live))
		return false
	}

	// A busy refusal is retried inside the bound, then the answer is spent.
	firstTry := lapse.FreshFirstTry
	if firstTry <= 0 {
		firstTry = nowEpoch
		lapse.FreshFirstTry = firstTry
	}
	done, detail := fx.RestartFresh(ctx, sessionID)
	if !done && nowEpoch-firstTry < FleetKeeperResumeDeferMax.Seconds() {
		fx.Logf(ctx, fmt.Sprintf("fresh restart for %s refused, will retry — %s",
			cutRunes(sessionID, 8), detail))
		return false
	}
	// ⚠️ The marker is written after the attempt resolves, and it records the SESSION so
	// the ABSENT branch suppresses only the death this keeper caused.
	lapse.FreshConsumed = itemID
	lapse.FreshSid = sessionID
	outcome := "ok"
	if !done {
		outcome = "FAILED"
	}
	fx.Logf(ctx, fmt.Sprintf("fresh restart of %s on answer %s: %s — %s",
		cutRunes(sessionID, 8), itemID, outcome, detail))
	return done
}
