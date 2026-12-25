// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// The tab arm's file vocabulary.
//
// A tab session's observed state is written by the tab's OWN hooks, not by this
// process: `claude-wrapper heartbeat-state` writes the activity at
// UserPromptSubmit / Stop / Notification / SessionEnd, and `attention-log-event`
// writes the open question and the line that closes it. This file reads those
// per-session files and derives the record from them, so a tab and a headless
// child are written by the same process with the same vocabulary — the decision
// recorded in attention-controller's `docs/session-record.md`.
const (
	// TabHeartbeatStateDirEnv overrides the heartbeat-state directory. It is the
	// hook's own override name, so a test, the hook and this reader cannot
	// disagree about the path — a disagreement looks exactly like a hook that
	// never fired.
	TabHeartbeatStateDirEnv = "SUPERVISOR_HEARTBEAT_STATE_DIR"
	// TabAttentionStateDirEnv overrides the attention state directory. It is
	// attention-controller's own override name.
	TabAttentionStateDirEnv = "ATTENTION_STATE_DIR"

	// tabHeartbeatSuffix is the activity file `<sid>.json`.
	tabHeartbeatSuffix = ".json"
	// tabOpenSuffix is the open-question file `<sid>.open.json`.
	tabOpenSuffix = ".open.json"
	// tabEventsSuffix is the append-only event log `<sid>.events.jsonl`.
	tabEventsSuffix = ".events.jsonl"

	// tabStateTailBytes bounds how much of the event log is read. The close line
	// is the last thing appended, and the open line it belongs to is within a few
	// lines of it, so the tail is enough; reading a session's whole history on
	// every poll would be the cost this bound avoids.
	tabStateTailBytes = 256 * 1024

	// tabHeartbeatStampFormat matches `heartbeatstate.stampFormat`: Python's
	// `datetime.now(timezone.utc).isoformat()` with `Z`, six fractional digits.
	tabHeartbeatStampFormat = "2006-01-02T15:04:05.000000Z"
)

// TabHeartbeatStateDir returns the directory the heartbeat-state hook writes.
//
// ⚠️ The resolution mirrors `heartbeatstate.StateDir` exactly. A second
// resolution that drifted would read a directory nothing writes and report a
// silent tab, which is indistinguishable from a tab whose hook is broken.
func TabHeartbeatStateDir() string {
	if override := os.Getenv(TabHeartbeatStateDirEnv); override != "" {
		return override
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join("claude-supervisor", "heartbeat-state")
		}
		stateHome = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(stateHome, "claude-supervisor", "heartbeat-state")
}

// TabAttentionStateDir returns the directory `attention-log-event` writes.
//
// ⚠️ The resolution mirrors attention-controller's `attnlog.stateDir`: the same
// env name and the same `~/.claude/state/attention` default.
func TabAttentionStateDir() string {
	if override := os.Getenv(TabAttentionStateDirEnv); override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "attention")
}

// TabHeartbeat is the activity the heartbeat-state hook recorded.
type TabHeartbeat struct {
	// State is the hook's own word: `busy`, `idle` or `waiting-on-operator`.
	State string `json:"state"`
	// At is when the hook fired, from the hook's own clock. It is zero when the
	// stamp could not be parsed.
	At time.Time `json:"-"`
	// AtRaw is the stamp as written, kept so a parse failure is visible.
	AtRaw string `json:"at"`
}

// TabOption is one choice an open question offers.
type TabOption struct {
	Label string `json:"label"`
}

// TabQuestionUnit is one question unit of an AskUserQuestion gate.
type TabQuestionUnit struct {
	Payload string      `json:"payload"`
	Options []TabOption `json:"options"`
}

// TabOpenItem is the open question as `<sid>.open.json` carries it.
type TabOpenItem struct {
	ItemID    string            `json:"item_id"`
	Kind      string            `json:"kind"`
	Detail    string            `json:"detail"`
	ToolName  string            `json:"tool_name"`
	ToolUseID string            `json:"tool_use_id"`
	Event     string            `json:"event"`
	Options   []TabOption       `json:"options"`
	Questions []TabQuestionUnit `json:"questions"`
	TS        float64           `json:"ts"`
	// Transcript is the transcript path the open line recorded, used to read the
	// turn-starting prompt of a supersede close.
	Transcript string `json:"transcript"`
}

// TabCloseLine is the last close line in `<sid>.events.jsonl`, with the id of
// the question it closed.
type TabCloseLine struct {
	// ItemID is the closed item's content hash.
	ItemID string
	// ClosedBy is the hook event that closed it, or `SupersededByNewItem`.
	ClosedBy string
	// QuestionID is the record's stable question id for the closed item: the
	// open line's `tool_use_id`, a closer's synthesised id, or the item id.
	QuestionID string
}

// tabEventLine is the subset of one event-log line this reader needs.
type tabEventLine struct {
	ItemID       string            `json:"item_id"`
	Type         string            `json:"type"`
	Kind         string            `json:"kind"`
	Event        string            `json:"event"`
	ToolName     string            `json:"tool_name"`
	ToolUseID    string            `json:"tool_use_id"`
	Detail       string            `json:"detail"`
	Options      []TabOption       `json:"options"`
	Questions    []TabQuestionUnit `json:"questions"`
	Transcript   string            `json:"transcript"`
	ClosedBy     string            `json:"closed_by"`
	SupersededBy string            `json:"superseded_by"`
	Forward      *bool             `json:"forward"`
	TS           float64           `json:"ts"`
}

// TabQuestionState is the question state derived from the events log by walking
// back from the end to the newest question open line and deciding whether a
// legitimate ending came after it.
type TabQuestionState struct {
	// Found reports whether the events log carried a question open line.
	Found bool
	// Open is the newest question still open, rebuilt from its open line; nil
	// when the newest question was legitimately ended.
	Open *TabOpenItem
	// Closed is the close that legitimately ended the newest question; nil when
	// it is still open.
	Closed *TabCloseLine
}

// PromptKindFunc classifies the prompt at a close's timestamp. `shape` tells it
// whether the close was written at the prompt time (a window around the close)
// or at the turn end (the last prompt at or before the close). A nil func
// treats every prompt as operator, which keeps the pre-fix behaviour.
type PromptKindFunc func(transcript string, closeTS time.Time, shape TabPromptShape) TabPromptKind

// ReadTabHeartbeat reads `<sid>.json`, returning nil when it is absent.
//
// An absent file is a positive fact — the SessionEnd hook REMOVES it — so the
// caller distinguishes "the session is over" from "the hook has not fired yet".
func ReadTabHeartbeat(dir, sessionID string) (*TabHeartbeat, bool) {
	if dir == "" || sessionID == "" {
		return nil, false
	}
	body, err := os.ReadFile(filepath.Join(dir, sessionID+tabHeartbeatSuffix))
	if err != nil {
		return nil, false
	}
	var heartbeat TabHeartbeat
	if err := json.Unmarshal(body, &heartbeat); err != nil {
		return nil, false
	}
	if heartbeat.AtRaw != "" {
		// A stamp that will not parse leaves At zero, and the record simply omits
		// `opened_at` rather than inventing one.
		if parsed, err := time.Parse(tabHeartbeatStampFormat, heartbeat.AtRaw); err == nil {
			heartbeat.At = parsed
		}
	}
	return &heartbeat, true
}

// ReadTabOpenItem reads `<sid>.open.json`, returning nil when nothing is open.
func ReadTabOpenItem(dir, sessionID string) (*TabOpenItem, bool) {
	if dir == "" || sessionID == "" {
		return nil, false
	}
	body, err := os.ReadFile(filepath.Join(dir, sessionID+tabOpenSuffix))
	if err != nil {
		return nil, false
	}
	var item TabOpenItem
	if err := json.Unmarshal(body, &item); err != nil {
		return nil, false
	}
	return &item, true
}

// ReadTabLastClose returns the last close line, or nil when none was written.
func ReadTabLastClose(dir, sessionID string) (*TabCloseLine, bool) {
	if dir == "" || sessionID == "" {
		return nil, false
	}
	data, err := readFileTail(filepath.Join(dir, sessionID+tabEventsSuffix), tabStateTailBytes)
	if err != nil {
		return nil, false
	}
	// Scan from the end for the newest closed line and then for the last open
	// line carrying its item id: decoding the whole 256 KB tail on every refresh
	// (ReadTabLastClose 0.24 s on the v0.587.0 v16b profile) read every line to
	// find one close and its open. Both scans stop at the first match, so the
	// usual tail costs one or two decodes; a line that does not decode is skipped
	// exactly as the forward scan skipped it.
	last, ok := lastTabEventLine(data, func(event tabEventLine) bool {
		return event.Type != "open" && event.ClosedBy != ""
	})
	if !ok {
		return nil, false
	}
	open, _ := lastTabEventLine(data, func(event tabEventLine) bool {
		return event.Type == "open" && event.ItemID == last.ItemID
	})
	closeLine := &TabCloseLine{ItemID: last.ItemID, ClosedBy: last.ClosedBy}
	closeLine.QuestionID = tabQuestionIDForOpen(sessionID, open)
	if closeLine.QuestionID == "" {
		closeLine.QuestionID = last.ItemID
	}
	return closeLine, true
}

// ReadTabQuestionState walks the events tail back to the newest question open
// line and decides whether a legitimate ending came after it.
//
// A machine message that starts a turn leaves the question open: a system
// envelope's local-only close (`UserPromptSubmit` with `forward: false`), or a
// `Stop`'s supersede over an `idle` row whose turn a machine message started.
// Idle rows and further machine messages that follow it change nothing. A
// legitimate ending ends it: an operator prompt (a `UserPromptSubmit` close
// whose prompt was classified operator), a newer question opened over it, a
// tool-event close, a delivered answer (which arrives as an operator prompt),
// `SessionEnd`, or an expired item. A close whose prompt is undecidable — no
// transcript reach to its entry — does not end the question either.
//
// `promptKindAt` classifies the prompt at a close's timestamp; nil treats every
// prompt as operator, keeping the pre-fix behaviour.
func ReadTabQuestionState(
	dir, sessionID string,
	promptKindAt PromptKindFunc,
) TabQuestionState {
	if dir == "" || sessionID == "" {
		return TabQuestionState{}
	}
	data, err := readFileTail(filepath.Join(dir, sessionID+tabEventsSuffix), tabStateTailBytes)
	if err != nil {
		return TabQuestionState{}
	}
	// Walk backwards from the end to the newest question open line, decoding
	// only the lines after it; the rest of the tail is never decoded.
	newer, q, ok := tabNewestQuestionOpenLine(data)
	if !ok {
		return TabQuestionState{}
	}
	state := TabQuestionState{Found: true, Open: tabOpenItemFromLine(q)}
	kindByItem := make(map[string]string, len(newer))
	for _, event := range newer {
		if event.Type == "open" {
			kindByItem[event.ItemID] = event.Kind
		}
	}
	// newer is newest-first; replay it oldest-first to see what happened after q.
	for i := len(newer) - 1; i >= 0; i-- {
		event := newer[i]
		if event.Type == "open" {
			if tabEventIsQuestion(event.Kind) {
				// A newer question opened over it: the newer one is the open question.
				state.Open = tabOpenItemFromLine(event)
				state.Closed = nil
				return state
			}
			continue // an idle row or another non-question item changes nothing
		}
		if event.ClosedBy == "" {
			continue
		}
		if event.ItemID == q.ItemID {
			if !tabCloseEndsQuestion(event, q, kindByItem, promptKindAt) {
				continue // a machine-message or undecidable close: the question stays open
			}
			if event.ClosedBy == "SupersededByNewItem" &&
				tabEventIsQuestion(kindByItem[event.SupersededBy]) {
				// The newer question's open line follows; keep walking to it.
				continue
			}
			state.Open = nil
			state.Closed = tabEndingCloseFor(sessionID, q, event)
			return state
		}
		// A close of another item (an idle row, or an earlier item): an operator
		// prompt or the session end ends the open question too.
		switch {
		case event.ClosedBy == "SessionEnd":
			state.Open = nil
			state.Closed = tabEndingCloseFor(sessionID, q, event)
			return state
		case event.ClosedBy == "UserPromptSubmit" && !tabCloseIsLocalOnly(event) &&
			tabPromptKindAt(promptKindAt, q.Transcript, event.TS, TabPromptAtClose) == TabPromptOperator:
			state.Open = nil
			state.Closed = tabEndingCloseFor(sessionID, q, event)
			return state
		}
	}
	return state
}

// tabEventIsQuestion reports whether an open line's kind is a question the
// record carries (a closer/choice question or a permission gate).
func tabEventIsQuestion(kind string) bool {
	return kind == "question" || kind == "permission"
}

// tabCloseIsLocalOnly reports whether a close is the hook's local-only close for
// a system envelope (`UserPromptSubmit` with `forward: false`): the local feed
// clears while the board item stays open.
func tabCloseIsLocalOnly(event tabEventLine) bool {
	return event.Forward != nil && !*event.Forward
}

// tabCloseEndsQuestion reports whether a close line for the question itself is
// a legitimate ending rather than a machine-message close.
func tabCloseEndsQuestion(
	event tabEventLine,
	q tabEventLine,
	kindByItem map[string]string,
	promptKindAt PromptKindFunc,
) bool {
	switch event.ClosedBy {
	case "SessionEnd", "Expired", "ReapedStale",
		"PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionDenied":
		return true
	case "UserPromptSubmit":
		if tabCloseIsLocalOnly(event) {
			return false
		}
		return tabPromptKindAt(promptKindAt, q.Transcript, event.TS, TabPromptAtClose) ==
			TabPromptOperator
	case "SupersededByNewItem":
		if tabEventIsQuestion(kindByItem[event.SupersededBy]) {
			return true // a newer question replaces it
		}
		// Superseded by an idle row: the turn that ended superseded it. Its close
		// is the Stop, at the end of the turn, so the turn-starting prompt lies
		// at or before the close.
		return tabPromptKindAt(promptKindAt, q.Transcript, event.TS, TabPromptBeforeClose) ==
			TabPromptOperator
	default:
		return true
	}
}

// tabPromptKindAt classifies the prompt at a close's timestamp; a nil func or
// an unknown timestamp reads as an operator prompt (pre-fix behaviour).
func tabPromptKindAt(
	promptKindAt PromptKindFunc,
	transcript string,
	ts float64,
	shape TabPromptShape,
) TabPromptKind {
	if promptKindAt == nil || ts == 0 {
		return TabPromptOperator
	}
	return promptKindAt(transcript, time.Unix(0, int64(ts*float64(time.Second))).UTC(), shape)
}

// tabEndingCloseFor names the close that ended q, with q's question id so the
// controller closes the right card.
func tabEndingCloseFor(sessionID string, q tabEventLine, event tabEventLine) *TabCloseLine {
	questionID := tabQuestionIDForOpen(sessionID, q)
	if questionID == "" {
		questionID = q.ItemID
	}
	return &TabCloseLine{
		ItemID:     q.ItemID,
		ClosedBy:   event.ClosedBy,
		QuestionID: questionID,
	}
}

// tabOpenItemFromLine rebuilds an open item from its event-log open line, so a
// question kept open across a machine message carries the same fields the
// `<sid>.open.json` file would have carried.
func tabOpenItemFromLine(line tabEventLine) *TabOpenItem {
	if line.ItemID == "" {
		return nil
	}
	return &TabOpenItem{
		ItemID:     line.ItemID,
		Kind:       line.Kind,
		Detail:     line.Detail,
		ToolName:   line.ToolName,
		ToolUseID:  line.ToolUseID,
		Event:      line.Event,
		Options:    line.Options,
		Questions:  line.Questions,
		TS:         line.TS,
		Transcript: line.Transcript,
	}
}

// tabNewestQuestionOpenLine walks the tail backwards from the end, decoding
// lines until it reaches the newest question open line. It returns the decoded
// lines newer than it (newest first) and the open line itself.
func tabNewestQuestionOpenLine(data []byte) ([]tabEventLine, tabEventLine, bool) {
	pos := len(data)
	var newer []tabEventLine
	for pos > 0 {
		start := bytes.LastIndexByte(data[:pos], '\n')
		line := bytes.TrimSpace(data[start+1 : pos])
		pos = start
		if len(line) == 0 {
			continue
		}
		var event tabEventLine
		if err := json.Unmarshal(line, &event); err != nil {
			continue
		}
		if event.Type == "open" && tabEventIsQuestion(event.Kind) {
			return newer, event, true
		}
		newer = append(newer, event)
	}
	return nil, tabEventLine{}, false
}

// lastTabEventLine scans data's lines from the end and returns the newest line
// that decodes and matches. Lines are taken as byte slices, not copied into a
// string.
func lastTabEventLine(data []byte, match func(tabEventLine) bool) (tabEventLine, bool) {
	pos := len(data)
	for pos > 0 {
		start := bytes.LastIndexByte(data[:pos], '\n')
		line := bytes.TrimSpace(data[start+1 : pos])
		pos = start
		if len(line) == 0 {
			continue
		}
		var event tabEventLine
		if err := json.Unmarshal(line, &event); err != nil {
			continue
		}
		if match(event) {
			return event, true
		}
	}
	return tabEventLine{}, false
}

// tabQuestionIDForOpen derives the record's stable id from an open line.
func tabQuestionIDForOpen(sessionID string, open tabEventLine) string {
	if open.ToolUseID != "" {
		return open.ToolUseID
	}
	if open.Kind == "question" && open.Event == "Stop" {
		return tabCloserID(sessionID, open.TS)
	}
	return open.ItemID
}

// tabCloserID synthesises the stable id a closer's record carries.
//
// ⚠️ The contract's id table writes this as `<session_id>:closer:<turn-key>`,
// where the turn key is the transcript entry id of the assistant message that
// ended the turn. The hook carries no transcript entry id, so the open item's
// own `ts` is the turn key: it is written once when the closer opens and never
// rewritten, which is exactly the stability the id table requires.
func tabCloserID(sessionID string, turnKey float64) string {
	return sessionID + ":closer:" + strconv.FormatFloat(turnKey, 'f', 6, 64)
}

// TabRecordInputs is what one record is derived from.
type TabRecordInputs struct {
	// Heartbeat is the activity hook's file, nil when absent.
	Heartbeat *TabHeartbeat
	// Open is the open question, nil when nothing is open.
	Open *TabOpenItem
	// Close is the last close line, nil when nothing has closed.
	Close *TabCloseLine
	// WasTracked reports whether this writer saw the session's heartbeat file
	// before. It is what turns an absent file into `exited` rather than
	// `starting`: the file is removed by SessionEnd, and only a session we had
	// already seen can have had it removed.
	WasTracked bool
	// Role is the spawn ledger's role word for this session (`agent`, `human`,
	// `manager`), empty when the ledger has no row for it. It is translated by
	// `ObservedRoleFor`, the same mapping the headless writer uses, so the
	// record carries one role vocabulary for both session types.
	Role string
	// Owner is the session record's owner value (`goal:<title>`, `topic:<title>`,
	// `fleet` or `operator`), resolved from the spawn directory, the spawn
	// ledger, or the manager page stamps and fleet-manager registration.
	Owner string
	// Question is the question state derived from the events log (see
	// ReadTabQuestionState). When nil or not Found the record falls back to the
	// open item and the last close line.
	Question *TabQuestionState
	// HookHeld reports whether a live PermissionRequest hook invocation holds
	// the open permission prompt. It is what tells the record the prompt's
	// channel is `hook-permission` rather than `pane`: the board can release a
	// held prompt through the hook's claim, and must not lose that control.
	HookHeld bool
}

// BuildTabObservedRecord derives a tab's record from the hook files.
//
// It is a pure function of its inputs so a test can drive the files and assert
// the record without a store, a clock or a network — the same property
// `buildObservedRecord` has for a headless child.
func BuildTabObservedRecord(sessionID string, in TabRecordInputs) ObservedRecord {
	question := tabQuestionFor(sessionID, in.Open, in.HookHeld)
	closed := in.Close
	if in.Question != nil && in.Question.Found {
		// The events-log walk knows whether the newest question was legitimately
		// ended: a machine-message close keeps it open, and an ending after it
		// names the close that ended it.
		question = tabQuestionFor(sessionID, in.Question.Open, in.HookHeld)
		closed = in.Question.Closed
	}
	record := ObservedRecord{
		SessionID:   sessionID,
		Role:        ObservedRoleFor(in.Role),
		Owner:       in.Owner,
		SessionType: ObservedSessionTypeFor("tab"),
		Activity:    tabActivityFor(in, question),
		Question:    question,
	}
	// `closed` and an open question never travel together: the record answers
	// "what is open now" first, and the last close is what a session with nothing
	// open carries.
	if question == nil && closed != nil {
		record.Closed = &ObservedClosed{
			QuestionID: closed.QuestionID,
			By:         tabClosedByFor(closed.ClosedBy),
		}
	}
	return record
}

// tabActivityFor derives the activity word.
//
// ⚠️ A permission or choice prompt forces `busy` even when the activity file
// says otherwise: a session parked on a prompt is inside its turn, and a park is
// `busy` plus a `question`, never an activity of its own. A CLOSER does not: it
// is minted at Stop, after the turn ended, so the activity file's `idle` stands
// and the closer is the question beside it.
func tabActivityFor(in TabRecordInputs, question *ObservedQuestion) ObservedActivity {
	if in.Heartbeat != nil {
		if activity := tabActivityForState(in.Heartbeat.State); activity != "" {
			if question != nil && question.Kind != ObservedQuestionCloser &&
				activity != ObservedActivityExited {
				return ObservedActivityBusy
			}
			return activity
		}
		// The file is present but its word is unrecognised. Only SessionEnd removes
		// the file, so a present file proves the session is alive — this is never
		// `exited`. `busy` is the live word that does not claim a finished turn.
		return ObservedActivityBusy
	}
	if in.WasTracked {
		return ObservedActivityExited
	}
	if question != nil {
		return ObservedActivityBusy
	}
	return ObservedActivityStarting
}

// tabActivityForState translates the hook's activity word.
func tabActivityForState(state string) ObservedActivity {
	switch state {
	case "busy":
		return ObservedActivityBusy
	case "waiting-on-operator":
		// A session blocked on a prompt is inside a turn, so it is `busy`; the
		// open question is `question.id`, not an activity value.
		return ObservedActivityBusy
	case "idle":
		return ObservedActivityIdle
	default:
		return ""
	}
}

// tabQuestionFor derives the open question, or nil when nothing is open.
//
// A permission prompt a live PermissionRequest hook holds has channel
// `hook-permission`: the board can release it through the hook's claim. Every
// other tab question — a permission prompt no hook holds, a choice, a closer —
// is answered in the pane and carries `pane`.
func tabQuestionFor(sessionID string, open *TabOpenItem, hookHeld bool) *ObservedQuestion {
	if open == nil {
		return nil
	}
	kind, ok := tabQuestionKind(open)
	if !ok {
		return nil
	}
	channel := ObservedChannelPane
	if kind == ObservedQuestionPermission && hookHeld {
		channel = ObservedChannelHookPermission
	}
	question := &ObservedQuestion{Kind: kind, Channel: channel}
	switch {
	case open.ToolUseID != "":
		question.ID = open.ToolUseID
	case kind == ObservedQuestionCloser:
		question.ID = tabCloserID(sessionID, open.TS)
	case open.ItemID != "":
		// The harness omitted the tool-use id (the permission payload commonly
		// does). The item id is a content hash, but it is stable while the
		// question is open and it is the only id there is.
		question.ID = open.ItemID
	}
	question.Text = open.Detail
	question.Options = tabOptionLabels(open)
	if open.TS > 0 {
		openedAt := time.Unix(0, int64(open.TS*float64(time.Second))).UTC()
		question.OpenedAt = &openedAt
	}
	return question
}

// tabQuestionKind maps the open item onto the record's question kind.
//
// The hook writes one `question` kind for both an AskUserQuestion and a closer;
// the only discriminator is the event that opened it — a closer is minted on
// Stop, everything else is a choice.
func tabQuestionKind(open *TabOpenItem) (ObservedQuestionKind, bool) {
	switch open.Kind {
	case "permission":
		return ObservedQuestionPermission, true
	case "question":
		if open.Event == "Stop" {
			return ObservedQuestionCloser, true
		}
		return ObservedQuestionChoice, true
	default:
		// `idle` and an empty kind are not questions: the hook records a turn
		// end and a deliberate non-ask that way.
		return "", false
	}
}

// tabOptionLabels returns the choices the open item offers.
func tabOptionLabels(open *TabOpenItem) []string {
	options := open.Options
	if len(options) == 0 && len(open.Questions) > 0 {
		options = open.Questions[0].Options
	}
	labels := make([]string, 0, len(options))
	for _, option := range options {
		if option.Label == "" {
			continue
		}
		labels = append(labels, option.Label)
	}
	return labels
}

// tabClosedByFor translates the hook's close event onto the record's cause.
//
// ⚠️ The contract's vocabulary is `pane`, `moved-on`, `replaced`, `exit` (or an
// action id). The hook records the EVENT that closed the item, so each event is
// mapped onto the cause it represents for a tab, where every answer is typed
// into the pane.
func tabClosedByFor(closedBy string) string {
	switch closedBy {
	case "SupersededByNewItem":
		return "replaced"
	case "SessionEnd":
		return "exit"
	case "UserPromptSubmit":
		// The next turn is a closer's only session-side close signal.
		return "moved-on"
	case "PreToolUse", "PostToolUse", "PostToolUseFailure":
		return "pane"
	default:
		return "pane"
	}
}

// readFileTail returns the last limit bytes of path, dropping a leading partial
// line when the file was truncated.
func readFileTail(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	offset := int64(0)
	if info.Size() > limit {
		offset = info.Size() - limit
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		if index := bytes.IndexByte(data, '\n'); index >= 0 {
			data = data[index+1:]
		}
	}
	return data, nil
}
