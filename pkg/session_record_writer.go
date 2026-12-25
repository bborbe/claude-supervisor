// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"time"
)

// ObservedActivity is the activity value the session record carries.
//
// It is deliberately a separate vocabulary from State. State is this process's
// internal verdict, and the record's word for the same thing differs in exactly
// one place: `generating` is stored as `busy`, because the board and every other
// reader already call a session with an open turn busy. `unknown` is absent on
// purpose — it is a READ verdict the store derives from a stale `observed_at`,
// never a value a writer may store.
type ObservedActivity string

const (
	// ObservedActivityStarting is a child that has not begun its first turn.
	ObservedActivityStarting ObservedActivity = "starting"
	// ObservedActivityBusy is a turn in progress, including a session parked on
	// an open question. A park is `busy` plus a `question`, never an activity of
	// its own: the session is still inside its turn.
	ObservedActivityBusy ObservedActivity = "busy"
	// ObservedActivityIdle is a turn that ended and awaits the next prompt.
	ObservedActivityIdle ObservedActivity = "idle"
	// ObservedActivityExited is a child whose process is gone.
	ObservedActivityExited ObservedActivity = "exited"
)

// ObservedQuestionKind is what kind of prompt the session is parked on.
type ObservedQuestionKind string

const (
	// ObservedQuestionPermission is a tool call the gate refused.
	ObservedQuestionPermission ObservedQuestionKind = "permission"
	// ObservedQuestionChoice is an AskUserQuestion awaiting a selection.
	ObservedQuestionChoice ObservedQuestionKind = "choice"
	// ObservedQuestionCloser is the free-text prompt a tab mints at turn end.
	//
	// ⚠️ It exists only on the tab arm: a headless child has no closer (its turn
	// end is a ledger row, not an operator ask), and the hook writes one
	// `question` kind for both an AskUserQuestion and a closer, so the tab arm
	// discriminates on the event that opened it — Stop is a closer.
	ObservedQuestionCloser ObservedQuestionKind = "closer"
)

// ObservedQuestionChannel names what can release the question right now.
const (
	// ObservedChannelPermissionTool is the wrapper's own MCP permission tool,
	// which is what a board answer is delivered through for a headless child.
	ObservedChannelPermissionTool = "permission-tool"
	// ObservedChannelHookPermission is a permission prompt a live
	// PermissionRequest hook holds, so a board answer can release it through the
	// hook's claim.
	ObservedChannelHookPermission = "hook-permission"
	// ObservedChannelNone is a session with nothing open.
	ObservedChannelNone = "none"
	// ObservedChannelPane is a tab's question, answered by typing into the pane.
	//
	// ⚠️ It is the tab arm's only channel: a tab's prompt is released by the
	// operator's keystroke in the pane, never by this daemon's answer tool.
	ObservedChannelPane = "pane"
)

// ObservedQuestion is the open question as the record carries it.
type ObservedQuestion struct {
	// ID is the question's stable id — the harness's `tool_use_id` of the call
	// that raised the prompt.
	//
	// ⚠️ It is NOT `Question.RequestID`, which the MCP tool mints from the tool
	// process's clock per call. A resume produces a new request id, so a record
	// keyed on it would supersede every pending answer. The tool-use id is in the
	// transcript, so it survives a resume and a daemon restart.
	ID string `json:"id,omitempty"`
	// Kind is `permission` or `choice`.
	Kind ObservedQuestionKind `json:"kind"`
	// Text is the prompt's own text.
	Text string `json:"text,omitempty"`
	// Options is the choices offered.
	Options []string `json:"options,omitempty"`
	// OpenedAt is when the question opened.
	OpenedAt *time.Time `json:"opened_at,omitempty"`
	// Channel is what can release it right now.
	Channel string `json:"channel"`
}

// ObservedClosed is the last question that closed, as the record carries it.
//
// ⚠️ **This task defines the headless vocabulary, and it is the answer to Open
// Question 3 of `attention-controller/docs/session-record.md`.** The contract lists
// `closed.by` as "an action id, `pane`, `moved-on`, `replaced`, `exit`" and leaves
// the headless half `open`, because it assumed the released tool call's result
// would be read from the stream — a later stage of the roadmap. Until then the
// close path that actually fired is the evidence available locally, so `by` names
// it, and `replaced` and `exit` keep the contract's own words.
type ObservedClosed struct {
	// QuestionID is the id of the question that closed.
	QuestionID string `json:"question_id,omitempty"`
	// By names what closed it.
	By string `json:"by,omitempty"`
	// Evidence is what was observed at the close.
	Evidence string `json:"evidence,omitempty"`
}

// The close paths a headless park can take.
//
// `replaced` and `exit` are the contract's own words. The rest name the code path
// that released the park, which is the only evidence available until the released
// tool call's result is read from the stream.
const (
	// ObservedClosedByAnswer is a park released by a delivered answer.
	ObservedClosedByAnswer = "answer"
	// ObservedClosedByForget is a park the child stopped waiting on.
	ObservedClosedByForget = "forget"
	// ObservedClosedByReplaced is a park closed because a new one opened over it.
	ObservedClosedByReplaced = "replaced"
	// ObservedClosedByExit is a park still open when its child left.
	ObservedClosedByExit = "exit"
	// ObservedClosedByRejected is a park whose registration could not be persisted,
	// so the park was refused rather than held.
	ObservedClosedByRejected = "rejected"
)

// ObservedRecord is the observed half of one session's record, as the wrapper
// posts it.
//
// ⚠️ `observed_at` is absent by design: the store stamps it from its OWN clock
// on every accepted write. A writer that could declare its own freshness could
// declare itself immortal.
type ObservedRecord struct {
	SessionID   string            `json:"session_id"`
	Role        string            `json:"role,omitempty"`
	Owner       string            `json:"owner,omitempty"`
	Task        string            `json:"task,omitempty"`
	Vault       string            `json:"vault,omitempty"`
	SessionType string            `json:"session_type,omitempty"`
	Activity    ObservedActivity  `json:"activity,omitempty"`
	Question    *ObservedQuestion `json:"question,omitempty"`
	Closed      *ObservedClosed   `json:"closed,omitempty"`
}

// ObservedActivityFor maps this process's State onto the record's activity word.
//
// An unknown State yields the empty string rather than a guess: a record with no
// activity is refused by the store, which is louder than a wrong one being
// stored and read back as fact.
func ObservedActivityFor(state State) ObservedActivity {
	switch state {
	case StateStarting:
		return ObservedActivityStarting
	case StateGenerating:
		return ObservedActivityBusy
	case StateIdle:
		return ObservedActivityIdle
	case StateExited:
		return ObservedActivityExited
	default:
		return ""
	}
}

// ObservedRoleFor translates this process's role word onto the record's.
//
// The record is deliberately narrower: `agent` and `human` are both `worker`,
// because the distinction the ledger draws is who spawned the session, and the
// record carries that as `owner` instead.
func ObservedRoleFor(role string) string {
	switch role {
	case "manager":
		return "manager"
	case "agent", "human":
		return "worker"
	default:
		return ""
	}
}

// ObservedSessionTypeFor maps the spawn mode onto the record's session type.
func ObservedSessionTypeFor(mode string) string {
	if mode == "headless" {
		return "headless"
	}
	return "tab"
}

// buildObservedRecord derives the record from the session's current state.
//
// It is a pure function of the session, so a test can drive the child's events
// and assert the record without a store, a clock or a network. That is what
// makes the derivation falsifiable: the same events must always produce the same
// record.
func buildObservedRecord(session Session, task, vault string) ObservedRecord {
	return ObservedRecord{
		SessionID:   session.ID,
		Role:        ObservedRoleFor(session.Role),
		Owner:       session.Owner,
		Task:        task,
		Vault:       vault,
		SessionType: ObservedSessionTypeFor(session.Mode),
		Activity:    ObservedActivityFor(session.State),
		Question:    observedQuestionFor(session),
	}
}

// observedQuestionFor derives the open question, or nil when nothing is open.
func observedQuestionFor(session Session) *ObservedQuestion {
	question := session.Question
	if question == nil {
		return nil
	}
	observed := &ObservedQuestion{
		ID:      question.ToolUseID,
		Kind:    observedKindFor(question.Kind),
		Channel: observedChannelFor(session),
	}
	if !question.RequestedAt.IsZero() {
		openedAt := question.RequestedAt
		observed.OpenedAt = &openedAt
	}
	if len(question.Questions) > 0 {
		// A single AskUserQuestion call can carry several prompts. The record's
		// `question.text` and `question.options` are single-valued, so the first
		// prompt is what it carries; the rest stay on the session's own view.
		first := question.Questions[0]
		observed.Text = first.Question
		for _, option := range first.Options {
			observed.Options = append(observed.Options, option.Label)
		}
	}
	return observed
}

// observedKindFor maps the park's kind onto the record's.
func observedKindFor(kind AnswerKind) ObservedQuestionKind {
	switch kind {
	case AnswerKindPermission:
		return ObservedQuestionPermission
	case AnswerKindQuestion:
		return ObservedQuestionChoice
	default:
		return ""
	}
}

// observedChannelFor names what can release the park right now.
//
// A headless child's park is released through the wrapper's own permission tool,
// which is the `answer` control. Without that control nothing can release it, so
// the channel is `none` rather than a promise the session cannot keep.
func observedChannelFor(session Session) string {
	if session.Controls.Contains(ControlAnswer) {
		return ObservedChannelPermissionTool
	}
	return ObservedChannelNone
}

// publishRecord queues this child's current state for the record writer when it
// is a REAL state change — a record identical to the last one published is
// dropped.
//
// It never blocks and never grows the queue: a newer record replaces an unposted
// one, because the reader needs the LATEST state and an intermediate `busy`
// between two `busy` samples carries no information. Called from the tailer
// AFTER apply returns, so it never holds the fold's lock across a network call.
//
// ⚠️ The tailer calls this after EVERY event line, and a streaming turn emits a
// `stream_event` line per delta while the state stays `busy`. Before the compare
// each delta posted the same record over HTTP — measured 2026-12-22: 44,597
// POST /api/1.0/session-record in 18.5 min, 5 busy sessions sent 54.9 % of them
// (one sent 7,339, up to 21 in one second). Only a changed record is posted now;
// the 30 s re-post (publishRecordForced) keeps an unchanged one fresh.
func (c *child) publishRecord() {
	c.publishRecordIfChanged(false)
}

// publishRecordForced queues the current record even when it is unchanged — the
// periodic re-post that keeps a quiet session inside the store's freshness window.
func (c *child) publishRecordForced() {
	c.publishRecordIfChanged(true)
}

// publishRecordIfChanged builds the record and queues it when force is set or the
// record differs from the last one published.
func (c *child) publishRecordIfChanged(force bool) {
	if c.recordQueue == nil {
		return
	}
	session := c.snapshot()
	c.mutex.Lock()
	writer := c.recordWriter
	token := c.recordToken
	closed := c.closed
	last := c.lastRecord
	// No token means no writer identity, which means the store would refuse the
	// write with 403. Publishing anyway would fill the log with refusals for a
	// child that is simply unrecorded.
	if writer == nil || token == "" {
		c.mutex.Unlock()
		return
	}
	record := buildObservedRecord(*session, "", "")
	record.Closed = closed
	if !force && last != nil && sameObservedRecord(*last, record) {
		c.mutex.Unlock()
		return
	}
	published := record
	c.lastRecord = &published
	c.mutex.Unlock()
	select {
	case c.recordQueue <- record:
		return
	default:
	}
	select {
	case <-c.recordQueue:
	default:
	}
	select {
	case c.recordQueue <- record:
	default:
	}
}

// sameObservedRecord reports whether two records carry the same state.
//
// Every field is compared by value, with the Question and Closed pointers
// dereferenced, so a repeated snapshot of an unchanged session is equal while
// any state change (activity, open/closed question, role, type) is not.
func sameObservedRecord(a, b ObservedRecord) bool {
	if a.SessionID != b.SessionID ||
		a.Role != b.Role ||
		a.Owner != b.Owner ||
		a.Task != b.Task ||
		a.Vault != b.Vault ||
		a.SessionType != b.SessionType ||
		a.Activity != b.Activity {
		return false
	}
	if !sameObservedQuestion(a.Question, b.Question) {
		return false
	}
	return sameObservedClosed(a.Closed, b.Closed)
}

// sameObservedQuestion compares two open-question snapshots by value.
func sameObservedQuestion(a, b *ObservedQuestion) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.ID != b.ID || a.Kind != b.Kind || a.Text != b.Text || a.Channel != b.Channel {
		return false
	}
	if (a.OpenedAt == nil) != (b.OpenedAt == nil) {
		return false
	}
	if a.OpenedAt != nil && !a.OpenedAt.Equal(*b.OpenedAt) {
		return false
	}
	if len(a.Options) != len(b.Options) {
		return false
	}
	for i := range a.Options {
		if a.Options[i] != b.Options[i] {
			return false
		}
	}
	return true
}

// sameObservedClosed compares two closed-question snapshots by value.
func sameObservedClosed(a, b *ObservedClosed) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// headlessRecordRepostInterval is how often a live headless child re-posts its
// unchanged record.
//
// The headless writer otherwise posts on events only, so a quiet session — a
// long tool call, a turn waiting on something — ages out of the 60 s freshness
// window and reads `unknown` while it is still live (measured 2026-12-22: 36 of
// 70 readings stale on 6 of 8 sessions, ages up to 103 s). The tab writer
// already re-posts on DefaultTabRepostInterval (30 s); this is the same cadence
// for the headless arm. A var, not a const, so the suite can shorten it.
var headlessRecordRepostInterval = 30 * time.Second

// runRecordPoster drains the queue until this child's event stream ends.
//
// It is one goroutine per child so an HTTP call never runs on the tailer's
// path. A failed post is logged and dropped: the next event publishes a fresh
// record, so a transient store outage heals on the following event rather than
// needing a retry queue.
//
// ⚠️ It stops on the tailer's completion, not only on the process lifetime. The
// tailer is what ends a child's stream, and a poster that outlived it would leak
// one goroutine per child for as long as the daemon runs. On the way out it posts
// whatever is still queued, because the last record is the one carrying `exited`
// — the state a reader most needs and the one no further event will refresh.
func (c *child) runRecordPoster() {
	if c.recordQueue == nil || c.ctx == nil || c.recordWriter == nil {
		return
	}
	// ⚠️ The controller refuses a session-record write (403, `no token matched
	// session`) until the child token is registered. Registration starts off the
	// spawn path, so the poster waits for it here — otherwise the first post
	// races the registration and is refused (measured: the first post lands
	// ~19 ms after spawn, before the binding is persisted).
	if c.tokenRegistered != nil {
		select {
		case <-c.tokenRegistered:
		case <-c.ctx.Done():
			return
		}
	}
	repost := time.NewTicker(headlessRecordRepostInterval)
	defer repost.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.tailDone:
			c.drainRecordQueue()
			return
		case record := <-c.recordQueue:
			c.postRecord(record)
		case <-repost.C:
			// A quiet session has no event to publish, so its record would age out
			// of the freshness window. publishRecordForced snapshots the CURRENT state
			// and replaces any unposted record, so a re-post can neither resurrect a
			// closed question nor overwrite a newer state with an older one.
			c.publishRecordForced()
		}
	}
}

// postRecord writes one record, logging a failure rather than retrying.
//
// ⚠️ A record with no owner is resolved here, on the poster goroutine, so a
// transient ledger read error at spawn is retried on the next post instead of
// storing `fleet` for the session's whole life.
func (c *child) postRecord(record ObservedRecord) {
	if record.Owner == "" && c.ownerResolver != nil {
		resolveCtx, cancel := context.WithTimeout(c.ctx, ownerResolveTimeout)
		sourceID := c.ownerSourceID
		if sourceID == "" {
			sourceID = c.id
		}
		owner := c.resolveRetryOwner(resolveCtx, sourceID)
		cancel()
		if owner != "" {
			record.Owner = owner
			c.mutex.Lock()
			c.session.Owner = owner
			c.mutex.Unlock()
		}
	}
	if err := c.recordWriter.Post(c.ctx, c.recordToken, record); err != nil {
		log.Printf("WARNING: session %s record post failed: %v", c.id, err)
	}
}

// ownerResolveTimeout bounds the poster's owner re-resolution.
const ownerResolveTimeout = 5 * time.Second

// resolveRetryOwner resolves the owner a spawn could not settle at spawn time.
//
// ⚠️ A fresh spawn inherits its SPAWNER's owner only within one vault: the
// retry must apply the same rule spawn did (`SpawnOwner`), or a transient ledger
// error at spawn would let the retry attribute a cross-vault spawner's owner.
func (c *child) resolveRetryOwner(ctx context.Context, sourceID string) string {
	if c.ownerFromSpawner {
		if aware, ok := c.ownerResolver.(SpawnOwnerResolver); ok {
			return aware.SpawnOwner(ctx, sourceID, c.session.Cwd)
		}
	}
	return c.ownerResolver.ResolveOwner(ctx, sourceID)
}

// drainRecordQueue posts the newest queued record, if any.
func (c *child) drainRecordQueue() {
	select {
	case record := <-c.recordQueue:
		c.postRecord(record)
	default:
	}
}

// persistRecordToken writes the child's token into its durable record so a
// SUCCESSOR can post the exit.
//
// ⚠️ The token is NOT minted here. `childTokenEnv` already mints one per spawn and
// binds it at the controller for the child's answer arm, and the controller keeps
// exactly one token per session — a second mint would invalidate the first. This
// takes the token that spawn already produced.
//
// ⚠️ A child that dies while no daemon is running posts nothing, and without its
// token the next daemon cannot tell the controller that session ended. A failure
// here still leaves THIS process able to write, so it degrades to the pre-existing
// behaviour rather than disabling the record.
func (s *supervisor) persistRecordToken(ctx context.Context, id string, token string) {
	if s.store == nil || token == "" {
		return
	}
	if err := s.store.Update(ctx, id, func(record *SessionRecord) {
		record.RecordToken = token
	}); err != nil {
		log.Printf("WARNING: session %s record token not persisted: %v", id, err)
	}
}

// postExitedRecord writes the final record for a child that died while no daemon
// was running.
//
// ⚠️ It is the SUCCESSOR's job, not the child's: a dead child posts nothing, and
// its last write is whatever it was doing when it died — a `busy` that never ends
// reads as a stuck session rather than a finished one. The token persisted at
// spawn is the only thing that authorises this write.
//
// ⚠️ **The token is an authorisation, and a resume REPLACES it.** `Register`
// overwrites the session's binding, so the previous token stops verifying the
// moment a re-spawn mints a new one. Writing with a superseded token is answered
// 403 by the store, and that refusal is indistinguishable from a broken writer —
// which is what made this look like a store defect rather than an ownership
// question. Re-read the record instead of trusting the copy the caller listed: a
// spawn may have persisted a newer token between that list and this write, and a
// superseded writer must not write at all.
func (s *supervisor) postExitedRecord(ctx context.Context, record SessionRecord) {
	if s.recordWriter == nil || record.RecordToken == "" {
		return
	}
	if s.store != nil {
		current, err := s.store.Load(ctx, record.ID)
		if err != nil {
			log.Printf(
				"WARNING: session %s exited record not posted: record reload failed: %v",
				record.ID, err,
			)
			return
		}
		if current != nil && current.RecordToken != record.RecordToken {
			// Expected, not a failure: the session was resumed and a newer writer
			// holds the binding now. Logged at stdlib log like the other operational
			// lines, so the transition is visible without reading as an error.
			log.Printf(
				"exited record superseded: session %s holds a newer token", record.ID,
			)
			return
		}
	}
	// ⚠️ The exited post carries the same role the live posts did. Without it a
	// dead session's last record has no role while its ledger row reads `agent`,
	// so the session-record comparison counts it as a `ledger.role` disagreement
	// for the whole freshness window — one burst per dead session in the store
	// on every daemon restart.
	if err := s.recordWriter.Post(ctx, record.RecordToken, ObservedRecord{
		SessionID:   record.ID,
		Role:        ObservedRoleFor(RoleOrDefault(record.Options.Role)),
		Owner:       record.Options.Owner,
		SessionType: exitedSessionType(record),
		Activity:    ObservedActivityExited,
	}); err != nil {
		log.Printf("WARNING: session %s exited record not posted: %v", record.ID, err)
	}
}

// exitedSessionType is the session type an exited post carries: the record's
// own persisted type, else the type its spawn mode implies.
//
// ⚠️ A tab session's exited post must not overwrite the stored
// `session_type: tab` with `headless`; the tab arm persists "tab" on the record
// when it binds the token, and a record written before that field existed falls
// back to the spawn mode.
func exitedSessionType(record SessionRecord) string {
	if record.SessionType != "" {
		return record.SessionType
	}
	return ObservedSessionTypeFor(sessionMode(record.Options.Mode))
}

// Headless reports whether the id is a headless child this wrapper holds.
//
// It is the join the heartbeat poster needs: the registry answers about a pid,
// never about who owns it, so without this the poster cannot tell a child whose
// state the session record owns from a tab it must leave alone. An id this
// process does not hold is false, which leaves the poster's old behaviour intact
// for it.
func (s *supervisor) Headless(ctx context.Context, sessionID string) bool {
	s.mutex.RLock()
	c, ok := s.sessions[sessionID]
	s.mutex.RUnlock()
	if !ok {
		return false
	}
	return c.snapshot().Mode == "headless"
}
