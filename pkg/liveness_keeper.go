// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"time"
)

// This file ports `fleet-keeper.py`'s decision: `main()`'s branch table.
//
// The keeper is REPORT-ONLY by operator ruling 2026-11-01 (efc771fb). Its whole
// surface is: read the round's staleness, and if a lapse is owed, raise exactly one
// card and log its id. It holds no kill and no re-arm path, and it starts nothing on
// its own judgement — its only route to a spawn is the operator's answer to a card.
//
// ⚠️ **Every side effect is injected.** The Python shells out to `fleet-keepalive.py`
// for staleness, to `manager-liveness.py --state` for the stand-down, to
// `session-liveness.py` for the session verdict, and to `attention-ask.py` for the
// cards. Modelling those as effects is what makes the branch table testable without
// a live fleet or a live board — and it is why the guards below are testable at all.
const (
	// FleetKeeperReportAfter is how long a stale round must hold before it is a lapse.
	//
	// ⚠️ NOT the 18/38/51-minute arm→digest measurement. That measurement is why the
	// ruling is report-only; the threshold is 40 minutes of continuous `stale`, about
	// 58 minutes of digest age, because the keepalive turns `stale` at 18 min.
	FleetKeeperReportAfter = 40 * time.Minute
	// FleetKeeperResumeDeferMax bounds how long the ABSENT branch suppresses the card
	// for a death the keeper itself caused.
	FleetKeeperResumeDeferMax = 30 * time.Minute
	// FleetKeeperResumeOption is the card option that resumes a dead session once.
	FleetKeeperResumeOption = "resume it"
	// FleetKeeperFreshOption is the card option that restarts a lapsed manager fresh.
	FleetKeeperFreshOption = "restart fresh"
	// FleetKeeperFreshPrompt is the first turn a fresh manager gets.
	FleetKeeperFreshPrompt = "/supervisor:fleet-loop"
	// FleetKeeperAcknowledgeOption is the do-nothing answer.
	FleetKeeperAcknowledgeOption = "acknowledge"
)

// FleetKeeperLapse is the lapse in progress, mirroring `lapse.json`.
//
// The three `Fresh*` keys are the fresh restart's: `FreshConsumed` is the card item
// whose `restart fresh` answer has been spent, `FreshFirstTry` is the epoch of the
// first attempt and also bounds the ABSENT suppression, and `FreshSid` is the session
// the keeper stopped — the suppression is keyed on it so the REPLACEMENT's death is
// still carded.
type FleetKeeperLapse struct {
	Since         float64
	Reported      string
	ReportedDay   int
	FreshConsumed string
	FreshFirstTry float64
	FreshSid      string
}

// FleetKeeperEffects are the keeper's side effects, injected.
type FleetKeeperEffects struct {
	// Verdict is `fleet-keepalive.py` — the ONLY staleness input.
	Verdict func(ctx context.Context) (word, detail string)
	// StandDown answers STOPPED / running, known=false when unreadable.
	StandDown func(ctx context.Context) (state string, known bool)
	// FleetSession is the newest registered fleet manager's session id.
	FleetSession func(ctx context.Context) (sessionID string, found bool)
	// Liveness answers LIVE / ABSENT / UNKNOWN / AMBIGUOUS / MALFORMED.
	Liveness func(ctx context.Context, sessionID string) string
	// RaiseOnce posts one card per EPISODE of a condition.
	RaiseOnce func(ctx context.Context, condition, payload, detail string, options []string) string
	// Notify posts one card under a dedup key.
	Notify func(ctx context.Context, dedupKey, payload, detail string, options []string) string
	// ActOnAnswer runs the answer-gated resume for a corroborated death.
	ActOnAnswer func(ctx context.Context, sessionID, condition, itemID string)
	// ActOnFreshAnswer runs the answer-gated fresh restart.
	ActOnFreshAnswer func(ctx context.Context, sessionID string, lapse *FleetKeeperLapse)
	// LoadLapse / SaveLapse / ClearLapse own `lapse.json`.
	LoadLapse  func(ctx context.Context) (*FleetKeeperLapse, bool)
	SaveLapse  func(ctx context.Context, lapse *FleetKeeperLapse) bool
	ClearLapse func(ctx context.Context) bool
	// EndEpisodes retires the open-condition record when the fleet is healthy.
	EndEpisodes func(ctx context.Context) bool
	// Logf writes the keeper's own line.
	Logf func(ctx context.Context, line string)
}

// FleetKeeperRun is one tick's answer: the verdict pair and the exit code.
type FleetKeeperRun struct {
	// Word is the FIRST output line — `ok`, `stopped`, `pending`, `reported`,
	// `cannot-tell` or `dead`.
	Word string
	// Sentence is the second output line.
	Sentence string
	// ExitCode is the keeper's own exit. ⚠️ It is NOT the contract: exit 1 covers
	// `reported`, `cannot-tell` and `dead`.
	ExitCode int
}

// RunFleetKeeper runs one tick.
//
// Branch order is the reference's, and it is load-bearing: a stand-down is checked
// before the session verdict, so a deliberately stopped loop is never reported as a
// dead manager; and the lapse timer is checked before the card, so a slow round is
// never reported as a lapse.
//
//nolint:funlen,gocognit,gocyclo // mirrors main()'s branch table branch for branch; the specs pin each
func RunFleetKeeper(
	ctx context.Context,
	now time.Time,
	fx FleetKeeperEffects,
) FleetKeeperRun {
	nowEpoch := float64(now.UnixNano()) / 1e9
	state, detail := fx.Verdict(ctx)

	switch state {
	case "ok":
		recovered, hadLapse := fx.LoadLapse(ctx)
		if !fx.ClearLapse(ctx) || !fx.EndEpisodes(ctx) {
			return unclearableKeeper(ctx, now, detail, fx)
		}
		sentence := detail
		if sentence == "" {
			sentence = "the fleet round is inside its limit"
		}
		if hadLapse && recovered != nil {
			sentence += fmt.Sprintf("; the lapse since %s recovered",
				isoClock(recovered.Since))
		}
		return reportKeeper(ctx, FleetKeeperVerdictOK, sentence, fx)

	case "unknown":
		item := fx.RaiseOnce(ctx, "unknown",
			"The fleet keeper cannot read the digest ledger, so it cannot tell whether the "+
				"fleet round is running. It is NOT treating that as healthy.",
			detail, []string{FleetKeeperAcknowledgeOption})
		return reportKeeper(ctx, FleetKeeperVerdictCannotTell, fmt.Sprintf("%s — reported, never treated as fine%s", detail, cardSuffix(item)), fx)
	}

	// ---- stale ----
	stood, stoodKnown := fx.StandDown(ctx)
	if stoodKnown && stood == "STOPPED" {
		if !fx.ClearLapse(ctx) || !fx.EndEpisodes(ctx) {
			return unclearableKeeper(ctx, now, detail, fx)
		}
		return reportKeeper(ctx, FleetKeeperVerdictStopped,
			"the fleet loop was stood down with /supervisor:stop — a deliberate stop, "+
				"not a lapse; left alone until it is re-armed", fx)
	}

	sessionID, hasSession := fx.FleetSession(ctx)
	live := ""
	if hasSession {
		live = fx.Liveness(ctx, sessionID)
	}
	if live == "UNKNOWN" || live == "AMBIGUOUS" || live == "MALFORMED" {
		// An undecidable probe is never death — but it IS a fault, independent of round
		// speed, so it is carded at once rather than folded into the lapse timer. The
		// lapse timing below still runs, so a genuine lapse behind it is reported too.
		fx.RaiseOnce(ctx, "liveness-unknown", fmt.Sprintf(
			"The fleet round is stale and the liveness probe for the fleet manager (session "+
				"%s) answers %s, so the keeper cannot tell whether the session is alive.",
			cutRunes(sessionID, 8), live), detail, []string{FleetKeeperAcknowledgeOption})
		fx.Logf(ctx, fmt.Sprintf("liveness %s for %s — carded; lapse timing continues",
			live, cutRunes(sessionID, 8)))
	}

	if live == "ABSENT" {
		if suppressAbsent(ctx, nowEpoch, sessionID, fx) {
			return reportKeeper(ctx, FleetKeeperVerdictPending, fmt.Sprintf(
				"fleet manager was restarted fresh %ds ago on the operator's answer; session %s "+
					"is the one the keeper stopped, so its ABSENT reading is not carded",
				int(nowEpoch-freshFirstTry(ctx, fx)), cutRunes(sessionID, 8)), fx)
		}
		condition := "absent-" + cutRunes(sessionID, 8)
		// This card carries an ACTION, so an unreadable stop state is said ON it: a
		// manager stood down on purpose and then closed is ABSENT too, and must not be
		// resumed blind.
		stopCaveat := ""
		if !stoodKnown {
			stopCaveat = " ⚠️ The keeper could not read whether the fleet was stood down on " +
				"purpose — if it was (/supervisor:stop), do not resume it."
		}
		item := fx.RaiseOnce(ctx, condition, fmt.Sprintf(
			"The fleet manager (session %s) is ABSENT — the session is gone, not merely lapsed. "+
				"Nothing supervises the fleet until one is started. Answer '%s' to have the keeper "+
				"resume it once, after it confirms the death; it never starts or restarts one on "+
				"its own.%s", cutRunes(sessionID, 8), FleetKeeperResumeOption, stopCaveat),
			detail, []string{FleetKeeperResumeOption, FleetKeeperAcknowledgeOption})
		if item != "" {
			fx.ActOnAnswer(ctx, sessionID, condition, item)
		}
		return reportKeeper(ctx, FleetKeeperVerdictDead, fmt.Sprintf(
			"fleet manager %s is ABSENT — reported%s",
			cutRunes(sessionID, 8), cardSuffix(item)), fx)
	}

	lapse, hasLapse := fx.LoadLapse(ctx)
	if !hasLapse || lapse == nil || lapse.Since > nowEpoch {
		// A start time in the future is clock skew; restart the timer rather than hold a
		// negative age that would keep the lapse `pending` for as long as the skew lasts.
		lapse = &FleetKeeperLapse{Since: nowEpoch}
		if !fx.SaveLapse(ctx, lapse) {
			item := fx.Notify(ctx, "fleet-keeper-state-unwritable-"+utcDay(now),
				"The fleet keeper cannot write its lapse file, so it cannot time a lapse: every "+
					"tick would start a fresh 40-minute timer and a real lapse would never be "+
					"reported. The fleet round is stale right now.",
				detail, []string{FleetKeeperAcknowledgeOption})
			return reportKeeper(ctx, FleetKeeperVerdictCannotTell,
				fmt.Sprintf("cannot persist lapse state — reported%s", cardSuffix(item)), fx)
		}
	}

	held := nowEpoch - lapse.Since
	if held < FleetKeeperReportAfter.Seconds() {
		return reportKeeper(ctx, FleetKeeperVerdictPending, fmt.Sprintf(
			"stale for %ds of the %ds that make a lapse — possibly a slow but healthy round; "+
				"not reported yet", int(held), int(FleetKeeperReportAfter.Seconds())), fx)
	}

	lapseDay := int(held / 86400)
	if lapse.Reported != "" && lapse.ReportedDay == lapseDay {
		if live == "LIVE" {
			fx.ActOnFreshAnswer(ctx, sessionID, lapse)
		}
		return reportKeeper(ctx, FleetKeeperVerdictReported, fmt.Sprintf(
			"lapse since %s already reported%s; nothing more until it recovers",
			isoClock(lapse.Since), cardSuffix(lapse.Reported)), fx)
	}

	who := "no registered fleet manager"
	if hasSession {
		who = "session " + cutRunes(sessionID, 8)
	}
	fresh := hasSession && live == "LIVE"
	caveat := ""
	if !stoodKnown {
		caveat = " ⚠️ The keeper could not read whether the fleet was stood down on purpose, " +
			"so this may be a deliberate /supervisor:stop."
	}
	payload := fmt.Sprintf(
		"The fleet round has been stale for %d min (%s). That is past the longest healthy "+
			"round measured, so this is a lapse, not a slow round. ", int(held/60), who)
	if fresh {
		payload += fmt.Sprintf(
			"Answer '%s' to have the keeper stop it and start a NEW fleet manager (fresh "+
				"context, first turn %s) once; it never does so on its own. ",
			FleetKeeperFreshOption, FleetKeeperFreshPrompt)
	} else {
		payload += "Check its tab and re-arm its loop (/supervisor:fleet-loop), or restart it " +
			"deliberately. "
	}
	payload += trimLeadingSpace(caveat)

	options := []string{FleetKeeperAcknowledgeOption}
	if fresh {
		options = []string{FleetKeeperFreshOption, FleetKeeperAcknowledgeOption}
	}
	note := ""
	if !stoodKnown {
		note = " (stop state unreadable)"
	}
	item := fx.Notify(ctx, fmt.Sprintf("fleet-keeper-lapse-%d-d%d", int(lapse.Since), lapseDay),
		payload, detail, options)
	if item == "" {
		// ⚠️ The card could not be posted. Reporting `reported` here is what made a
		// six-hour lapse silent: the verdict said "reported" while no card existed. Fail
		// loudly and leave the lapse unmarked so the next tick retries.
		return reportKeeper(ctx, FleetKeeperVerdictCannotTell, fmt.Sprintf(
			"stale for %ds — lapse NOT reported: notify failed, will retry next tick%s",
			int(held), note), fx)
	}
	lapse.Reported = item
	lapse.ReportedDay = lapseDay
	if !fx.SaveLapse(ctx, lapse) {
		// The card is up; only the "already reported" marker failed to persist. The next
		// tick re-posts under the same dedup key, so the board still holds one card.
		note += " (reported-marker not persisted; next tick re-posts under the same key)"
	}
	return reportKeeper(ctx, FleetKeeperVerdictReported, fmt.Sprintf(
		"stale for %ds — lapse reported for %s%s%s", int(held), who, cardSuffix(item), note), fx)
}

// suppressAbsent reports whether the ABSENT card is suppressed because the keeper
// itself caused the death.
//
// ⚠️ The session must be the one the keeper STOPPED. `FleetSession` returns the
// NEWEST registration, so once the replacement registers the id is the new session —
// and its death is exactly what this keeper exists to report. A session-agnostic
// guard would swallow that death for the whole window.
func suppressAbsent(
	ctx context.Context,
	nowEpoch float64,
	sessionID string,
	fx FleetKeeperEffects,
) bool {
	lapse, found := fx.LoadLapse(ctx)
	if !found || lapse == nil {
		return false
	}
	if lapse.FreshConsumed == "" || lapse.FreshSid != sessionID {
		return false
	}
	if lapse.FreshFirstTry <= 0 {
		return false
	}
	age := nowEpoch - lapse.FreshFirstTry
	return age >= 0 && age < FleetKeeperResumeDeferMax.Seconds()
}

// freshFirstTry is the epoch of the first fresh-restart attempt, 0 when absent.
func freshFirstTry(ctx context.Context, fx FleetKeeperEffects) float64 {
	lapse, found := fx.LoadLapse(ctx)
	if !found || lapse == nil {
		return 0
	}
	return lapse.FreshFirstTry
}

// unclearableKeeper reports a state record that could not be cleared, and says why it
// matters: an old "already reported" marker would make the NEXT lapse look handled.
func unclearableKeeper(
	ctx context.Context,
	now time.Time,
	detail string,
	fx FleetKeeperEffects,
) FleetKeeperRun {
	item := fx.Notify(ctx, "fleet-keeper-state-unclearable-"+utcDay(now),
		"The fleet keeper cannot clear its state. An old 'already reported' marker there "+
			"would make the NEXT fleet lapse or condition look already handled, so it would "+
			"never be reported.", detail, []string{FleetKeeperAcknowledgeOption})
	return reportKeeper(ctx, FleetKeeperVerdictCannotTell,
		fmt.Sprintf("cannot clear lapse state — reported%s", cardSuffix(item)), fx)
}

// reportKeeper is the shape every branch ends with: the verdict pair, logged.
func reportKeeper(
	ctx context.Context,
	word FleetKeeperVerdict,
	sentence string,
	fx FleetKeeperEffects,
) FleetKeeperRun {
	fx.Logf(ctx, fmt.Sprintf("%s — %s", word, sentence))
	exit := 0
	switch word {
	case FleetKeeperVerdictReported, FleetKeeperVerdictCannotTell, FleetKeeperVerdictDead:
		// ⚠️ One exit code for three verdicts. A handler mapping "exit 1" to "card
		// raised" logs two failures as successes.
		exit = 1
	}
	return FleetKeeperRun{Word: string(word), Sentence: sentence, ExitCode: exit}
}

// cardSuffix renders ` (card <id>)`, or nothing.
func cardSuffix(item string) string {
	if item == "" {
		return ""
	}
	return " (card " + item + ")"
}

// utcDay is the UTC day as a dedup bucket for cards that cannot be episodic.
func utcDay(now time.Time) string {
	return now.UTC().Format("20060102")
}

// isoClock renders an epoch as `HH:MM:SSZ`, the form the keeper's sentences use.
func isoClock(epoch float64) string {
	seconds := int64(epoch)
	nanos := int64((epoch - float64(seconds)) * 1e9)
	return time.Unix(seconds, nanos).UTC().Format("15:04:05") + "Z"
}

// trimLeadingSpace drops the leading space the caveats carry for inline use.
func trimLeadingSpace(text string) string {
	for len(text) > 0 && text[0] == ' ' {
		text = text[1:]
	}
	return text
}
