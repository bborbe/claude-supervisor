// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// KillSwitchEnv turns the router off without unloading the hook. A switched-off hook records
// its own line, so it stays distinguishable from a dead one.
const KillSwitchEnv = "SUPERVISOR_WORKER_QUESTION_ROUTING"

// ToolName is the only tool this router acts on.
const ToolName = "AskUserQuestion"

// RelayPrefix is what the worker's own rules read as a manager's answer.
const RelayPrefix = "Manager answer, via supervisor: "

// ExitDeny is the hook exit code that blocks the modal and hands the deny text to the model.
const ExitDeny = 2

// ExitAllow is every fail-open path: the operator's own modal renders exactly as it does today.
// ⚠️ The timeout refusal is the ONE exception: a question nobody answered inside the poll budget
// returns ExitDeny (see TimeoutRefusalMessage) — silence is never consent.
const ExitAllow = 0

// Deps are the seams the router needs, injected so every arm is testable without a store, a
// subprocess or a clock.
//
// ⚠️ **Every seam failure fails open.** A store that is down, an unreadable ledger, a session
// with no covering manager, a wizard, a kill switch, a parse error — each must end in ExitAllow.
// A hook that failed closed on any of these would block every `AskUserQuestion` in every session
// that loads the plugin, which is the one outcome worse than the defect. The ONE path that fails
// closed is the timeout: a card that was posted and stayed unanswered past the poll budget
// refuses the question (ExitDeny) rather than letting the modal render as though the operator
// had answered it.
type Deps struct {
	// Env reads an environment variable.
	Env func(string) string
	// Now is the clock.
	Now func() time.Time
	// Stdin is the hook payload.
	Stdin io.Reader
	// Stderr receives the relay text on a deny.
	Stderr io.Writer
	// LoadLedger returns the spawn ledger, and false when the store could not be read.
	LoadLedger func() (map[string]LedgerRecord, bool)
	// SessionID resolves the calling session from the payload.
	SessionID func(payload map[string]any) string
	// PostCard posts the question as an attention card and returns its item id.
	PostCard func(sessionID, question string, options []string, toolUseID string, ttl time.Duration) (itemID, why string)
	// Poll waits for the answer, returning the terminal state it ended on.
	Poll func(itemID string, deadline time.Time) (answer, answerer, terminal string)
	// WriteMarker records who answered.
	WriteMarker func(sessionID, answerer string) bool
	// Record appends one audit line. Never changes the verdict.
	Record func(entry map[string]any)
}

// Main runs the router and returns the hook's exit code.
//
// The decision ladder is ordered so that every refusal is cheap and silent: kill switch, wrong
// tool, no session, invalid id, not a worker, not a single question, no options, card failed.
// Two arms produce ExitDeny: a card that was posted AND answered with a label the question
// itself declared (the relay), and a card that was posted and NOT answered inside the poll
// budget (the timeout refusal — silence never becomes consent).
func Main(ctx context.Context, deps Deps) int {
	_ = ctx
	base := map[string]any{"ts": nowStamp(deps), "tool": ToolName}

	if strings.EqualFold(strings.TrimSpace(deps.Env(KillSwitchEnv)), "off") {
		// ⚠️ **The kill-switch line is NOT the `base` shape.** The Python emits exactly
		// `{ts, session_id, decision, reason}` here — no `tool` — because it fires before the
		// session is known. Emitting `base` instead adds a `tool` key and drops `session_id`,
		// so a reader diffing the two forms sees a different record for the same arm.
		deps.Record(map[string]any{
			"ts":         nowStamp(deps),
			"session_id": nil,
			"decision":   "allow",
			"reason":     "kill-switch",
		})
		return ExitAllow
	}

	payload, ok := readPayload(deps.Stdin)
	if !ok {
		return ExitAllow
	}
	if name, _ := payload["tool_name"].(string); name != ToolName {
		return ExitAllow
	}

	sessionID := deps.SessionID(payload)
	base["session_id"] = nilIfEmpty(sessionID)
	if sessionID == "" {
		deps.Record(withDecision(base, "allow", "no-session", nil))
		return ExitAllow
	}
	if !ValidSessionID(sessionID) {
		// The id names a file under the state dir and the marker dir; a value that is not an
		// id-shaped token is never used to build one.
		deps.Record(withDecision(base, "allow", "invalid-session-id", nil))
		return ExitAllow
	}

	ledger, ledgerOK := deps.LoadLedger()
	if verdict, reason := Classify(sessionID, ledger, ledgerOK, deps.Env("CLAUDE_CODE_ENTRYPOINT")); verdict != VerdictWorker {
		deps.Record(withDecision(base, "allow", reason, nil))
		return ExitAllow
	}

	toolInput, _ := payload["tool_input"].(map[string]any)
	questions := QuestionsOf(toolInput)
	if len(questions) != 1 {
		// A wizard (or an unreadable payload) is a handover, never a relay target.
		deps.Record(withDecision(base, "allow", "not-a-single-question", map[string]any{"count": len(questions)}))
		return ExitAllow
	}
	q := questions[0]
	if len(q.Options) == 0 || q.Question == "" {
		deps.Record(withDecision(base, "allow", "no-options", nil))
		return ExitAllow
	}

	timeout := timeoutOf(deps.Env)
	toolUseID, _ := payload["tool_use_id"].(string)
	itemID, why := deps.PostCard(sessionID, q.Question, q.Options, toolUseID, timeout)
	if itemID == "" {
		deps.Record(withDecision(base, "allow", "post-failed", map[string]any{"why": why}))
		return ExitAllow
	}

	answer, answerer, terminal := deps.Poll(itemID, deps.Now().Add(timeout))
	picked := PickOptions(answer, q.Options, q.Multi)
	if len(picked) == 0 {
		return noAnswer(deps, base, itemID, terminal, answer, answerer, timeout)
	}

	option := strings.Join(picked, ", ")
	deps.WriteMarker(sessionID, answerer)
	deps.Record(withDecision(base, "deny", "manager-answered", map[string]any{
		"item_id": itemID, "answer": answer, "option": option,
		"options": picked, "multi": q.Multi, "answerer": answerer,
	}))
	if deps.Stderr != nil {
		_, _ = io.WriteString(deps.Stderr, RelayPrefix+option)
	}
	return ExitDeny
}

// noAnswer handles a poll that produced no pickable option and returns the hook's exit code.
//
// ⚠️ **The timeout is the one arm that fails closed.** The card was posted and nobody answered
// inside the poll budget (1020 s, the full route to the operator). Allowing the modal here would
// let the worker's question proceed as though it had been answered — the action it may not take
// alone. The question is REFUSED instead, and the refusal names the timeout so the worker can
// route it again. `no_covering_manager` stays the reason so the coverage-gap count still sees
// this arm; the decision field is what changed (deny, not allow).
//
// Every other non-answer (the store's own terminals — declined / hidden / failed — or an answer
// that named no option) still fails open: the modal renders untouched. An answer that named no
// option is a DIFFERENT defect — a manager answered, but unusably — and is named apart so it
// cannot hide inside the coverage count.
func noAnswer(
	deps Deps,
	base map[string]any,
	itemID, terminal, answer, answerer string,
	timeout time.Duration,
) int {
	if terminal == "timeout" {
		deps.Record(withDecision(base, "deny", "no_covering_manager", map[string]any{
			"item_id": itemID, "terminal": terminal, "answer": answer, "answerer": answerer,
		}))
		if deps.Stderr != nil {
			_, _ = io.WriteString(deps.Stderr, TimeoutRefusalMessage(timeout))
		}
		return ExitDeny
	}
	reason := terminal
	if terminal == "answered" {
		reason = "answer-named-no-option"
	}
	deps.Record(withDecision(base, "allow", reason, map[string]any{
		"item_id": itemID, "terminal": terminal, "answer": answer, "answerer": answerer,
	}))
	return ExitAllow
}

// TimeoutRefusalMessage is the deny text a worker reads when its question went unanswered past
// the poll budget. It mirrors the headless park's timeout denial (`pkg/supervisor.go`
// timeoutDenialMessage) so a worker meets the same wording on both paths.
//
// ⚠️ It is NOT a relay: it carries no option and no RelayPrefix, so the worker's own rules
// cannot read it as an answer — silence is a refusal, never consent.
func TimeoutRefusalMessage(hold time.Duration) string {
	return fmt.Sprintf(
		"claude-wrapper: the question was escalated to your manager and not answered within %s; "+
			"nothing was authorised. Route it to your manager (SendMessage) or have the manager "+
			"answer the card, then retry.",
		hold,
	)
}

// withDecision merges the decision and reason onto the base entry, then the extras.
func withDecision(base map[string]any, decision, reason string, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra)+2)
	for k, v := range base {
		out[k] = v
	}
	out["decision"] = decision
	out["reason"] = reason
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// readPayload decodes the hook's stdin into a map.
func readPayload(stdin io.Reader) (map[string]any, bool) {
	if stdin == nil {
		return nil, false
	}
	var payload map[string]any
	if err := json.NewDecoder(stdin).Decode(&payload); err != nil {
		return nil, false
	}
	if payload == nil {
		return nil, false
	}
	return payload, true
}

// nilIfEmpty renders an empty session id as JSON null, matching the Python's `or None`.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nowStamp is the audit line's timestamp.
//
// ⚠️ **The format is Python's `datetime.isoformat()`, not Go's `RFC3339`.** `isoformat` keeps
// six fractional digits and spells UTC as `+00:00`; `time.RFC3339` drops the fraction and writes
// `Z`. The two are the same instant but not the same bytes, and these lines are diffed against
// the Python's.
func nowStamp(deps Deps) string {
	if deps.Now == nil {
		return ""
	}
	return deps.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")
}

// DefaultTimeout is the poll budget the manifest allows.
//
// ⚠️ **1020 s is not a local choice:** it is `worker_question_seconds` in
// `attention-controller`'s `pkg/windows/windows.json`, the single definition of every escalation
// delay and channel window. Rule R17 requires a question's channel to outlast the card's route
// to the operator (goal → topic → fleet → operator = 120 + 300 + 600 s). A budget below it
// abandons the worker's question before the operator can ever see it. Change it in the
// definition, not here.
const DefaultTimeout = 1020 * time.Second

// ManifestTimeout is what `hooks/hooks.json` declares for this hook.
const ManifestTimeout = 1100 * time.Second

// OverheadBudget bounds everything before the poll loop: the ledger read, the card post and the
// loop's own last subprocess call.
const OverheadBudget = 80 * time.Second

// MaxBudget is the ceiling the poll budget is clamped to, so the hook finishes INSIDE its
// manifest timeout — a call the harness kills at its timeout returns no verdict at all, which is
// worse than an allowed modal.
const MaxBudget = ManifestTimeout - OverheadBudget

// timeoutOf reads the poll budget from the environment, clamped so the hook cannot overrun.
func timeoutOf(env func(string) string) time.Duration {
	raw := strings.TrimSpace(env("SUPERVISOR_WORKER_QUESTION_TIMEOUT_S"))
	if raw == "" {
		return DefaultTimeout
	}
	seconds, err := time.ParseDuration(raw + "s")
	if err != nil || seconds <= 0 {
		return DefaultTimeout
	}
	if seconds > MaxBudget {
		return MaxBudget
	}
	return seconds
}
