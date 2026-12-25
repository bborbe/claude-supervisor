// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
// cap. It is an allow-list: any other reason, known or new, may mean a session is there.
var restartable = []string{"deferred", "blocked", "resume-churn", "progress-stalled", "held-no-park"}

// ofLiveSession are the census reasons that say no more than that the session is
// live, which the registry has confirmed by then.
var ofLiveSession = []string{"not-absent", "not-absent-dead", "already-live"}

// gaveUp are the census reasons of a row the daemon stopped reopening by itself.
var gaveUp = []string{"resume-churn", "progress-stalled", "held-no-park"}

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
		switch {
		case d.verdict == ShouldRun:
			d = e.respectHold(ctx, entry, session, d)
		case d.reason == needsReading:
			// A hold answers the row already, so no reader has to.
			d = e.askHold(ctx, entry, d)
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
		PageHash:      pageHash(answer.page),
	}
	if d.reason == needsReading {
		row.Brief = newBrief(d.wait, answer.page)
	}
	return result{row: row}
}

// pageHash identifies the page a verdict was reached on, "" for no page.
func pageHash(page pkg.VaultWaitPage) string {
	if page.Status == "" {
		return ""
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%#v", page))
	return hex.EncodeToString(sum[:8])
}

// respectHold keeps a row from being restarted that the daemon or the operator
// holds.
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
	return e.askHold(ctx, entry, d)
}

// askHold replaces d with the operator's hold on the row's session, if there is one.
// The hold reader is not safe for concurrent use, hence the lock.
func (e *evaluator) askHold(ctx context.Context, entry pkg.OpenableEntry, d decision) decision {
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
	// The operator set it, so it is an answer already and not a question.
	return decision{verdict: ReasonVerified,
		reason:   fmt.Sprintf("session is held by the operator (%s)", clip(oneLine(state.reason), 100)),
		evidence: append(d.evidence, "without the hold: "+d.reason)}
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
	// The blockers are done, but a later wait can still hold the row.
	if page.ParkEvent != "" || page.DeferDate != "" || session.Ends != "" || session.EndsFailed ||
		strings.HasPrefix(entry.Reason, "parked-") {
		park := e.decidePark(ctx, entry, session, page)
		park.evidence = append(d.evidence, park.evidence...)
		return park
	}
	return e.unlessHeld(ctx, entry, page, d)
}

// unlessHeld returns d, the end of the wait the page declares, unless something else
// may still hold the row: a wait the daemon reports, or a note on a row the daemon
// stopped reopening. Any other row the daemon opens by itself now.
func (e *evaluator) unlessHeld(
	ctx context.Context,
	entry pkg.OpenableEntry,
	page pkg.VaultWaitPage,
	d decision,
) decision {
	if census, ok := censusWait(entry); ok && census.structured() {
		if other := e.decideCensus(ctx, keyOf(entry), census); other.verdict != ShouldRun {
			return contradicted(other)
		}
	}
	token, _, _ := strings.Cut(entry.Reason, ":")
	if slices.Contains(gaveUp, token) && len(progressEntries(page.Body)) > 0 {
		return withSource(decision{verdict: CouldNotVerify, reason: needsReading, evidence: d.evidence},
			waitText{Text: noWaitText, Source: "page"})
	}
	return d
}

// contradicted is the verdict when one source says the wait is over and other, decided
// from a second one, does not. Nothing here knows which of the two is newer.
func contradicted(other decision) decision {
	if other.verdict == ReasonVerified {
		other.verdict, other.reason = CouldNotVerify, needsReading
	}
	return other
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
	self := keyOf(entry)
	event := waitText{Text: page.ParkEvent, Source: "park_event"}
	census, censusFound := censusWait(entry)
	closer := decision{}
	switch {
	case session.Live && session.Ends != "":
		closer = e.decideText(ctx, self, waitText{Text: session.Ends, Source: "the session's ⏰ Ends:"})
	case censusFound && strings.HasPrefix(entry.Reason, "parked-"):
		closer = e.decideCensus(ctx, self, census)
	}
	if closer.verdict != "" {
		// Every other declared source must agree with the closer: a park_event or a
		// census wait that disagrees is a row nothing here can decide.
		others := make([]decision, 0, 2)
		if page.ParkEvent != "" {
			others = append(others, e.decideText(ctx, self, event))
		}
		if censusFound {
			others = append(others, e.decideCensus(ctx, self, census))
		}
		for _, other := range others {
			if other.verdict == "" || other.verdict == closer.verdict {
				continue
			}
			if closer.verdict == ShouldRun {
				return contradicted(other)
			}
			return contradicted(closer)
		}
		return closer
	}
	state, _, err := pkg.DeferState(ctx, page.DeferDate, e.now)
	switch state {
	case pkg.DeferDue:
		if page.ParkEvent != "" {
			if other := e.decideText(ctx, self, event); other.verdict != ShouldRun {
				return contradicted(other)
			}
		}
		return e.unlessHeld(ctx, entry, page, decision{verdict: ShouldRun, reason: "defer_date is past"})
	case pkg.DeferDeferred, pkg.DeferNone:
	default:
		detail := "defer_date: " + page.DeferDate
		if err != nil {
			detail = clip(oneLine(err.Error()), 200)
		}
		return decision{verdict: CouldNotVerify, reason: "defer_date is unreadable", evidence: []string{detail}}
	}
	switch {
	case page.ParkEvent != "":
		return e.decideText(ctx, self, event)
	case state == pkg.DeferDeferred && page.Recurring != "":
		return decision{verdict: ReasonVerified, reason: "recurring task is due at its next date",
			evidence: []string{"recurring: " + page.Recurring}}
	case censusFound:
		return e.decideCensus(ctx, self, census)
	}
	// Neither a date ahead nor its absence says why the row does not run.
	return withSource(decision{verdict: CouldNotVerify, reason: needsReading},
		waitText{Text: noWaitText, Source: "page"})
}

// decideText decides a wait from its own words, and only when it understands all of
// them; see boundTo.
func (e *evaluator) decideText(ctx context.Context, self Key, text waitText) decision {
	if until, ok := boundTo(ctx, text.Text, e.now); ok {
		return withSource(decision{verdict: ReasonVerified,
			reason: "the wait is bound to " + until.Format(time.RFC3339)}, text)
	}
	words := bare(text.Text)
	return withSource(decideFindings(e.probes.observables(ctx, self, words),
		onlyReferences(words)), text)
}

// decideFindings is combine for findings read out of prose. understood says that the
// prose names nothing else; otherwise what the references say decides nothing.
func decideFindings(findings []finding, understood bool) decision {
	d := combine(findings)
	// Work on one reference does not end the wait on another.
	mixed := d.verdict == ShouldRun &&
		slices.ContainsFunc(findings, func(f finding) bool { return f.outcome == waiting })
	if len(findings) == 0 || mixed ||
		(!understood && (d.verdict == ShouldRun || d.verdict == ReasonVerified)) {
		d.verdict, d.reason = CouldNotVerify, needsReading
	}
	return d
}

// decideCensus decides the wait the daemon reports: its structured fields, and its
// summary when that quotes what the session waits on.
func (e *evaluator) decideCensus(ctx context.Context, self Key, wait censusWaiting) decision {
	words := bare(wait.text.Text)
	findings := e.probes.observables(ctx, self, strings.TrimSpace(
		wait.prURL+" "+words+" "+wait.cardID))
	for _, name := range wait.blockers {
		findings = append(findings, e.probes.blocker(ctx, self, name))
	}
	if len(findings) > 0 {
		d := decideFindings(findings, !wait.parked || onlyReferences(words) || deadlineOnlyRe.MatchString(words))
		if d.verdict == ShouldRun && wait.until != "" {
			// The end of a reference does not end the deadline beside it.
			d.verdict, d.reason = CouldNotVerify, needsReading
		}
		return withSource(d, wait.text)
	}
	if wait.until != "" && deadlineOnlyRe.MatchString(strings.ReplaceAll(words, wait.until, "")) {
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
	return e.decideText(ctx, self, wait.text)
}

func withSource(d decision, text waitText) decision {
	d.wait = text
	d.evidence = append([]string{text.Source + ": " + clip(oneLine(text.Text), 300)}, d.evidence...)
	return d
}

// combine folds the findings of one wait into one decision. A failed probe wins
// over everything, then an open question, then work the session can do now; a
// wait holds while any observable is still pending.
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
