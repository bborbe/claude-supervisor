// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
)

// needsReading is the reason of a row whose wait is prose no probe decides.
const needsReading = "needs reading"

// restartable are the census reasons a row may be restarted from: a wait or a churn
// cap, both judged here. It is an allow-list, because every other reason, known or
// new, may mean a session is there or that the daemon refuses the row.
var restartable = []string{"deferred", "blocked", "resume-churn", "progress-stalled", "held-no-park"}

// ofLiveSession are the census reasons that say no more than that the session is
// live, which the registry has confirmed by then.
var ofLiveSession = []string{"not-absent", "not-absent-dead", "already-live"}

func mayRestart(reason string, live bool) bool {
	token, _, _ := strings.Cut(reason, ":")
	if live && slices.Contains(ofLiveSession, token) {
		return true
	}
	return reason == "" || strings.HasPrefix(token, "parked-") || slices.Contains(restartable, token)
}

// evaluator decides rows over one session snapshot and one set of probes.
type evaluator struct {
	now         time.Time
	sessions    map[string]SessionState
	sessionsErr error
	probes      *probes

	holdMu sync.Mutex
	held   func(ctx context.Context, sessionID string) (string, bool, error)
	// probeTimeout bounds the hold read, which the probes do not own.
	probeTimeout time.Duration
}

// result is one census row's answer: a report row, or a flag that is off.
type result struct {
	row     Row
	flagOff *FlagOff
}

// newEvaluator takes the session snapshot once: the registry and the transcript
// listing answer every row, and reading them per row would repeat both.
func newEvaluator(
	ctx context.Context,
	deps Deps,
	now time.Time,
	entries []pkg.OpenableEntry,
) *evaluator {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.SessionID != "" {
			ids = append(ids, entry.SessionID)
		}
	}
	sessions, err := bounded(ctx, deps.ProbeTimeout,
		func(ctx context.Context) (map[string]SessionState, error) {
			return deps.Sessions(ctx, distinct(ids))
		})
	return &evaluator{
		now: now, sessions: sessions, sessionsErr: err, probes: &probes{deps: deps, now: now},
		held: deps.Held, probeTimeout: deps.ProbeTimeout,
	}
}

// decision is a row's verdict before it is joined to its key.
type decision struct {
	verdict  Verdict
	reason   string
	evidence []string
	question string
	cardID   string
	cardOpen bool
	// wait is the text a "needs reading" verdict was reached on.
	wait waitText
}

// row reads the page first, for every row: only the page says whether the flag is
// still on, so not even a working session can be reported without it.
func (e *evaluator) row(ctx context.Context, entry pkg.OpenableEntry) result {
	census := fmt.Sprintf("census: %s", entry.Decision)
	if entry.Reason != "" {
		census += " (" + entry.Reason + ")"
	}
	session := e.sessions[entry.SessionID]
	answer, err := e.probes.page(ctx, keyOf(entry))
	var d decision
	switch {
	case err != nil:
		d = decision{verdict: CouldNotVerify, reason: "page could not be read",
			evidence: []string{"page: " + clip(oneLine(err.Error()), 200)}}
	case !answer.found:
		d = decision{verdict: CouldNotVerify, reason: "page does not exist",
			evidence: []string{"page: not in vault " + entry.Vault}}
	case !answer.page.Flagged:
		return result{flagOff: &FlagOff{Key: keyOf(entry), Flag: answer.page.Flag}}
	case entry.SessionID == "" && answer.page.SessionID == "" && entry.Reason == "":
		// The census can be two ticks old, and a fresh session reaches the page late.
		d = decision{verdict: CouldNotVerify, reason: "the daemon may have just opened it",
			evidence: []string{"page: no claude_session_id"}}
	case answer.page.SessionID != entry.SessionID:
		// What the census says is about another session.
		d = decision{verdict: CouldNotVerify, reason: "session changed since the census",
			evidence: []string{"page: claude_session_id " + answer.page.SessionID}}
	default:
		d = e.decide(ctx, entry, session, answer.page)
		if d.verdict == ShouldRun {
			d = e.respectHold(ctx, entry, session, d)
		}
	}
	row := Row{
		Key:           keyOf(entry),
		SessionID:     entry.SessionID,
		SessionLive:   session.Live,
		SessionStatus: session.Status,
		Verdict:       d.verdict,
		Reason:        d.reason,
		Evidence:      append([]string{census}, d.evidence...),
		Question:      d.question,
		CardID:        d.cardID,
		CardOpen:      d.cardOpen,
	}
	if d.reason == needsReading {
		row.Brief = newBrief(d.wait, answer.page)
	}
	return result{row: row}
}

// respectHold keeps a row from being restarted that the daemon or the operator
// holds. The hold reader is not safe for concurrent use, hence the lock.
func (e *evaluator) respectHold(
	ctx context.Context,
	entry pkg.OpenableEntry,
	session SessionState,
	d decision,
) decision {
	if !mayRestart(entry.Reason, session.Live) {
		return decision{verdict: CouldNotVerify,
			reason:   fmt.Sprintf("the daemon holds it as %q", entry.Reason),
			evidence: append(d.evidence, "without that: "+d.reason)}
	}
	if entry.SessionID == "" {
		return d
	}
	type hold struct {
		reason string
		held   bool
	}
	e.holdMu.Lock()
	defer e.holdMu.Unlock()
	state, err := bounded(ctx, e.probeTimeout, func(ctx context.Context) (hold, error) {
		reason, held, err := e.held(ctx, entry.SessionID)
		return hold{reason: reason, held: held}, err
	})
	if err != nil {
		return decision{verdict: CouldNotVerify, reason: "session holds could not be read",
			evidence: append(d.evidence, "session holds: "+clip(oneLine(err.Error()), 200))}
	}
	if !state.held {
		return d
	}
	return decision{verdict: NeedsOperator, reason: "session is held by the operator",
		evidence: append(d.evidence, "session hold: "+state.reason, "without the hold: "+d.reason),
		question: fmt.Sprintf("Release the hold on session %s (%s) so %q can run, or leave it held?",
			clip(entry.SessionID, 8), state.reason, entry.Name)}
}

// decide applies the rules in order, cheapest first. The order is the policy: an
// operator hold and an agent-set flag come before "finished", because the open
// path would refuse both.
func (e *evaluator) decide(
	ctx context.Context,
	entry pkg.OpenableEntry,
	session SessionState,
	page pkg.VaultWaitPage,
) decision {
	if e.sessionsErr != nil {
		return decision{verdict: CouldNotVerify, reason: "session liveness could not be read",
			evidence: []string{"session registry: " + clip(oneLine(e.sessionsErr.Error()), 200)}}
	}
	evidence := make([]string, 0, 8)
	evidence = append(evidence, sessionEvidence(session))
	if session.Live && (session.Status == "busy" || session.Status == "shell") {
		if !session.TranscriptRead {
			return decision{verdict: CouldNotVerify, reason: "transcript age could not be read",
				evidence: evidence}
		}
		if session.TranscriptAge < transcriptage.StallSeconds*time.Second {
			return decision{verdict: Running, reason: "session is working", evidence: evidence}
		}
		// A long tool call and a hung session look the same from here.
		return decision{verdict: CouldNotVerify, reason: "session is busy but silent", evidence: evidence}
	}

	d := e.decidePage(ctx, entry, session, page)
	pageEvidence := fmt.Sprintf("page: status %s", page.Status)
	if page.DeferDate != "" {
		pageEvidence += " · defer_date " + page.DeferDate
	}
	d.evidence = append(append(evidence, pageEvidence), d.evidence...)
	return d
}

func sessionEvidence(session SessionState) string {
	if !session.Live {
		return "session: not live"
	}
	age := "unreadable"
	if session.TranscriptRead {
		age = session.TranscriptAge.Round(time.Second).String()
	}
	return fmt.Sprintf("session: live · %s · transcript age %s", session.Status, age)
}

func (e *evaluator) decidePage(
	ctx context.Context,
	entry pkg.OpenableEntry,
	session SessionState,
	page pkg.VaultWaitPage,
) decision {
	switch page.Status {
	case "completed", "aborted":
		return decision{verdict: ReasonVerified, reason: "page is already " + page.Status}
	case "hold":
		return decision{verdict: ReasonVerified, reason: "operator hold"}
	}
	if !slices.Contains(pkg.OpeningActors, strings.TrimSpace(entry.FlagSetBy)) {
		return decision{verdict: NeedsOperator,
			reason:   "flag was set by " + entry.FlagSetBy + ", not by the operator",
			evidence: []string{"flag_set_by: " + entry.FlagSetBy},
			question: fmt.Sprintf("Should the %s %q run? Its flag was set by %q, which opens nothing.",
				entry.Kind, entry.Name, entry.FlagSetBy)}
	}
	card, err := e.probes.openCardFor(ctx, entry.SessionID)
	if err != nil {
		return decision{verdict: CouldNotVerify, reason: "open cards could not be read",
			evidence: []string{clip(oneLine(err.Error()), 200)}}
	}
	if card != nil {
		id := stringField(card, "item_id")
		return decision{verdict: NeedsOperator, reason: "the session has an open question",
			evidence: []string{fmt.Sprintf("card %s: open · target %s", id, stringField(card, "target"))},
			question: cardQuestion(card), cardID: id, cardOpen: true}
	}
	if session.Live && session.Status == "waiting" {
		question := session.PendingCall
		if question == "" {
			question = "the session waits on a prompt its transcript does not name"
		}
		return decision{verdict: NeedsOperator, reason: "the session waits on a prompt that has no card",
			evidence: []string{"no open card for the session"}, question: question}
	}
	if open, total, sections := gatingBoxes(page.Body); sections > 0 && total > 0 && open == 0 {
		return decision{verdict: ShouldRun, reason: "finished but not closed",
			evidence: []string{fmt.Sprintf("gating boxes: 0 open of %d", total)}}
	}
	return e.decideWait(ctx, entry, session, page)
}

// decideWait evaluates what the row waits on: blockers, then the live session's
// own declaration, then the page's park.
func (e *evaluator) decideWait(
	ctx context.Context,
	entry pkg.OpenableEntry,
	session SessionState,
	page pkg.VaultWaitPage,
) decision {
	links := distinct(page.BlockedBy)
	blockers := make([]finding, 0, len(links))
	for _, link := range links {
		blockers = append(blockers, e.probes.blocker(ctx, keyOf(entry), link))
	}
	if len(blockers) == 0 {
		return e.decidePark(ctx, entry, session, page)
	}
	d := combine(blockers)
	if d.verdict != ShouldRun {
		return d
	}
	// The blockers are done, but a later wait on the page can still hold the row.
	// Anything but a clear "should run" keeps it from being restarted.
	park := e.decidePark(ctx, entry, session, page)
	if park.verdict != ShouldRun {
		park.evidence = append(d.evidence, park.evidence...)
		return park
	}
	return d
}

func (e *evaluator) decidePark(
	ctx context.Context,
	entry pkg.OpenableEntry,
	session SessionState,
	page pkg.VaultWaitPage,
) decision {
	if session.Live && session.EndsFailed {
		return decision{verdict: CouldNotVerify, reason: "the session's closer could not be read"}
	}
	if session.Live && session.Ends != "" {
		return e.decideText(ctx, keyOf(entry), true,
			waitText{Clause: session.Ends, Full: session.Ends, Source: "the session's ⏰ Ends:"})
	}
	census, censusFound := censusWait(entry)
	if censusFound && strings.HasPrefix(entry.Reason, "parked-") {
		// The daemon holds the row on the session's own last closer, which is newer
		// than anything the page says.
		return e.decideCensus(ctx, keyOf(entry), census)
	}
	text, found := parkText(page)
	state, _, err := pkg.DeferState(ctx, page.DeferDate, e.now)
	switch state {
	case pkg.DeferDeferred:
		return e.decideDeferred(ctx, entry, page)
	case pkg.DeferDue:
		// An open card still needs its answer; any other wait lapsed with the date.
		// A card that could not be read may be that open one.
		if d := combine(e.probes.namedCards(ctx, text.Clause+" "+census.cardID)); d.verdict == NeedsOperator ||
			d.verdict == CouldNotVerify {
			return d
		}
		return decision{verdict: ShouldRun, reason: "defer_date is past"}
	case pkg.DeferNone:
		if found && (text.Newest || page.ParkEvent != "") {
			return e.decideText(ctx, keyOf(entry), false, text)
		}
		if censusFound {
			return e.decideCensus(ctx, keyOf(entry), census)
		}
		reason := "nothing readable holds it"
		if entry.Reason != "" {
			reason += " (census: " + entry.Reason + ")"
		}
		return decision{verdict: ShouldRun, reason: reason}
	}
	detail := "defer_date: " + page.DeferDate
	if err != nil {
		detail = clip(oneLine(err.Error()), 200)
	}
	return decision{verdict: CouldNotVerify, reason: "defer_date is unreadable", evidence: []string{detail}}
}

// decideDeferred decides a row whose defer_date is ahead. The date alone verifies
// nothing: only the wait behind it does.
func (e *evaluator) decideDeferred(
	ctx context.Context,
	entry pkg.OpenableEntry,
	page pkg.VaultWaitPage,
) decision {
	text, found := parkText(page)
	if page.Recurring != "" && !namesObservable(text.Clause) {
		return decision{verdict: ReasonVerified, reason: "recurring task is due at its next date",
			evidence: []string{"recurring: " + page.Recurring}}
	}
	switch {
	case !found:
	case text.Source != parkEntrySource, text.Newest && namesProbe(text.Clause):
		// The last thing the page says is what the row waits on, whatever its date.
		return e.decideText(ctx, keyOf(entry), false, text)
	case !staleEntry(ctx, text, e.now):
		d := e.decideText(ctx, keyOf(entry), false, text)
		if d.verdict == ShouldRun && !text.Newest {
			// A later entry may have replaced this wait, so its end proves nothing.
			return withSource(decision{verdict: CouldNotVerify, reason: needsReading}, text)
		}
		return d
	}
	if census, ok := censusWait(entry); ok {
		return e.decideCensus(ctx, keyOf(entry), census)
	}
	return withSource(decision{verdict: CouldNotVerify, reason: needsReading},
		waitText{Clause: noWaitText, Source: "page"})
}

// parkText is the page's wait: `park_event`, else the newest park entry.
func parkText(page pkg.VaultWaitPage) (waitText, bool) {
	if page.ParkEvent != "" {
		return waitText{Clause: page.ParkEvent, Full: page.ParkEvent, Source: "park_event"}, true
	}
	return newestParkEntry(page.Body)
}

// decideText decides a wait from its own words: what it names is probed, a date
// it is bound to is compared, and any other prose needs a reader.
func (e *evaluator) decideText(
	ctx context.Context,
	self Key,
	live bool,
	text waitText,
) decision {
	if findings := e.probes.observables(ctx, self, text.Clause); len(findings) > 0 {
		d := combineText(findings, text.wording())
		if d.verdict == ShouldRun && namesObservable(strings.TrimPrefix(text.Tail, text.Clause)) {
			// The entry goes on to another reference, which was not probed.
			d.verdict, d.reason = CouldNotVerify, needsReading
		}
		return withSource(d, text)
	}
	if bound, ok := dateBound(ctx, text.Clause, e.now, live); ok {
		// A probeable reference next to the clause may be the real wait.
		if text.Full == text.Clause || !namesObservable(text.Full) {
			return withSource(decision{verdict: ReasonVerified, reason: bound}, text)
		}
	}
	return withSource(decision{verdict: CouldNotVerify, reason: needsReading}, text)
}

// decideCensus decides the wait the daemon reports. What it names is probed first;
// a deadline alone does not say what the row waits on, so it verifies the wait only
// when the summary is itself date-bound.
func (e *evaluator) decideCensus(ctx context.Context, self Key, wait censusWaiting) decision {
	findings := e.probes.observables(ctx, self, strings.TrimSpace(
		wait.prURL+" "+wait.text.Clause+" "+wait.cardID))
	for _, name := range wait.blockers {
		findings = append(findings, e.probes.blocker(ctx, self, name))
	}
	if len(findings) > 0 {
		return withSource(combineText(findings, wait.prose()), wait.text)
	}
	if wait.until != "" {
		state, _, err := pkg.DeferState(ctx, wait.until, e.now)
		switch {
		case err != nil:
			return withSource(decision{verdict: CouldNotVerify,
				reason: "the census deadline is unreadable"}, wait.text)
		case state == pkg.DeferDue:
			return withSource(decision{verdict: ShouldRun,
				reason: "the census deadline " + wait.until + " is past"}, wait.text)
		}
	}
	if bound, ok := dateBound(ctx, wait.text.Clause, e.now, false); ok && !wait.text.Cut {
		return withSource(decision{verdict: ReasonVerified, reason: bound}, wait.text)
	}
	return withSource(decision{verdict: CouldNotVerify, reason: needsReading}, wait.text)
}

func withSource(d decision, text waitText) decision {
	d.wait = text
	d.evidence = append([]string{text.Source + ": " + clip(oneLine(text.shown()), 300)}, d.evidence...)
	return d
}

// combineText is combine for findings read out of prose. References end the wait
// only when the prose names nothing else: a date or a person beside them
// is a wait nobody read.
func combineText(findings []finding, text string) decision {
	d := combine(findings)
	if d.verdict == ShouldRun && !onlyReferences(text) {
		d.verdict, d.reason = CouldNotVerify, needsReading
	}
	return d
}

// combine folds the findings of one wait into one decision. A failed probe wins
// over everything: the other findings cannot make the wait verified. Then an open
// question, then work the session can do now; a wait holds while any observable
// is still pending.
func combine(findings []finding) decision {
	d := decision{}
	byOutcome := map[outcome][]finding{}
	for _, f := range findings {
		d.evidence = append(d.evidence, f.evidence)
		byOutcome[f.outcome] = append(byOutcome[f.outcome], f)
	}
	for _, step := range []struct {
		outcome outcome
		verdict Verdict
	}{
		{unreadable, CouldNotVerify},
		{asking, NeedsOperator},
		{actionable, ShouldRun},
		{waiting, ReasonVerified},
		{cleared, ShouldRun},
	} {
		hits := byOutcome[step.outcome]
		if len(hits) == 0 {
			continue
		}
		reasons := make([]string, 0, len(hits))
		for _, hit := range hits {
			reasons = append(reasons, hit.reason)
		}
		d.verdict = step.verdict
		d.reason = strings.Join(reasons, " · ")
		d.cardID = hits[0].cardID
		d.question = hits[0].question
		d.cardOpen = step.outcome == asking
		return d
	}
	return d
}
