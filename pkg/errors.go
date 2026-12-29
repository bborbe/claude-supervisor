// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import stderrors "errors"

// Sentinel errors the handlers map onto HTTP status codes.
//
// stdlib errors.New rather than libborbe's context-taking constructor: these
// are package-level values created once at init, where there is no request to
// take a context from. Call sites wrap them with libborbe's errors.Wrapf and
// the real ctx, which is where the context belongs.
var (
	// errOpenRequestBudgetExpired is the internal signal the open request budget
	// waiter returns when OpenRequestBudget elapses before the executor finished.
	// It never reaches a caller: openWithBudget maps it to the in-progress
	// verdicts and lets the executor keep opening the rows in the daemon.
	errOpenRequestBudgetExpired = stderrors.New("open request budget expired")
	// ErrSessionNotFound is returned for an id the supervisor does not hold.
	ErrSessionNotFound = stderrors.New("session not found")
	// ErrLedgerRowAbsent is returned when a ledger patch names a session the
	// store has no row for.
	//
	// It is a sentinel rather than a bare 404 string because the caller's correct
	// answer differs from a transport failure: an absent row is expected for a
	// child adopted without a spawn row, and it is logged rather than retried,
	// while any other failure is a store problem worth a WARNING.
	ErrLedgerRowAbsent = stderrors.New("session ledger row absent")
	// ErrSessionExited is returned when the child has already left.
	ErrSessionExited = stderrors.New("session exited")
	// ErrSessionLive is returned when a resume targets a conversation whose
	// child is still running, or is already being resumed.
	ErrSessionLive = stderrors.New("session still running")
	// ErrAnswerUnsupported is returned when a session declares no answer control.
	ErrAnswerUnsupported = stderrors.New("answer not supported")
	// ErrAnswerShapeMismatch is returned when an answer's shape does not match
	// the pending request it is aimed at — a selection aimed at a permission
	// request, or a behavior aimed at a question. It is deliberately distinct
	// from ErrAnswerUnsupported, which stays the unknown-or-already-answered
	// case, so a caller can tell "wrong answer for this request" (422) from
	// "no such request" (409).
	ErrAnswerShapeMismatch = stderrors.New("answer shape mismatch")
	// ErrInvalidSpawnOptions is returned when the caller's spawn options cannot
	// be expressed as a child command, so the request is refused before any child
	// or temp file exists.
	ErrInvalidSpawnOptions = stderrors.New("invalid spawn options")
	// ErrInvalidSessionChange is returned when a change to a running session is
	// refused before anything is written — an unknown permission mode, an empty
	// or malformed model name.
	//
	// It is a separate sentinel from ErrInvalidSpawnOptions on purpose: the two
	// describe different moments, and a caller that reads "invalid spawn
	// options" from a change call is being told about a spawn that never
	// happened.
	ErrInvalidSessionChange = stderrors.New("invalid session change")
	// ErrUnknownMacro is returned for a macro name the wrapper does not define.
	ErrUnknownMacro = stderrors.New("unknown macro")
	// ErrSlashCommandNotAllowed is returned when run_slash_command is asked for
	// a command outside its fixed allowlist.
	ErrSlashCommandNotAllowed = stderrors.New("slash command not allowlisted")
	// ErrSlashCommandNeedsSessions is returned when a fleet run is asked to
	// deliver `/effort`, `/model`, `/color` or `/rename` without naming the
	// sessions. Nothing is delivered.
	ErrSlashCommandNeedsSessions = stderrors.New("slash command needs named sessions")
	// ErrFleetGoalShape is returned when the fleet goal verb is given both input
	// shapes or neither. Nothing is delivered.
	ErrFleetGoalShape = stderrors.New("fleet goal needs exactly one of condition or sessions")
	// ErrInvalidInboxRequest is returned when an inbox item is refused before
	// anything is recorded — an empty text, a negative expiry.
	ErrInvalidInboxRequest = stderrors.New("invalid inbox request")
	// ErrInboxFull is returned when a child already holds InboxMaxPending
	// unsettled inbox items. Nothing is recorded; the caller may retry once
	// earlier items have settled.
	ErrInboxFull = stderrors.New("inbox full")
	// ErrConfirmationRequired is returned when a macro contains a
	// production-touching step and the caller supplied no confirmation.
	ErrConfirmationRequired = stderrors.New("confirmation required")
	// ErrSessionNotIdle is returned when a sequence is asked to start on a
	// child that is mid-turn, where the in-flight turn's close would be read as
	// the first step's.
	ErrSessionNotIdle = stderrors.New("session not idle")
	// ErrTypingTurnTaken means another writer is typing into the session.
	ErrTypingTurnTaken = stderrors.New("typing turn taken")
	// ErrMissingSessionHeader is returned when a roster call arrives without the
	// X-Claude-Code-Session-Id header.
	//
	// It is never defaulted to a placeholder: every roster answer is attributed to
	// the calling session, so an un-attributed call would be recorded against a
	// session that does not exist — a ledger row that reads as evidence and names
	// nobody.
	ErrMissingSessionHeader = stderrors.New("missing X-Claude-Code-Session-Id header")
	// ErrSessionRequired is the PER-CALL refusal: a tool that records its caller
	// was asked to run without one.
	//
	// It carries the `missing_session_header` code the transport used to answer
	// with, so a client that matched on the code still can — but it fails the one
	// call instead of the whole MCP handshake. Failing the handshake took every
	// tool down, `tools/list` included, and `tools/list` needs no session at all.
	ErrSessionRequired = stderrors.New(
		"missing_session_header: " + ErrMissingSessionHeader.Error() +
			" — a roster call is attributed to the calling session, so it is refused rather than defaulted",
	)
	// ErrAgentNotOwned is returned when stop_agent names a session this daemon
	// did not spawn.
	//
	// The wrapper holds the child's stdin, which is what lets it answer and stop
	// it; a session spawned elsewhere has no such handle here, so a stop would be
	// a signal sent by a process that does not own the process it is killing.
	ErrAgentNotOwned = stderrors.New("agent is not a child of this wrapper")
	// ErrAgentNotFound is returned for an agent id no roster row carries.
	ErrAgentNotFound = stderrors.New("agent not found")
	// ErrStreamGap is returned when a stream resume point is no longer retained.
	//
	// It exists so a reconnect cannot silently substitute a different point: a
	// client that asked to continue from event 120 and was quietly handed the last
	// 4096 events would see a stream with an invisible hole, which is the failure
	// this whole stream exists to make impossible.
	ErrStreamGap = stderrors.New("stream resume point is no longer retained")
	// ErrUnknownRole is returned when a spawn names a role that is not
	// manager, agent or human.
	//
	// It refuses rather than defaulting: a worker opened in the wrong window with
	// the wrong colour is discovered only by noticing it, so a guess here trades a
	// refusal the caller can read for a defect they must spot.
	ErrUnknownRole = stderrors.New("unknown role")
	// ErrAgentTab is returned when a tab spawn's role resolves to agent.
	//
	// Role-mode matrix Rule 2: an agent is headless always. The refusal is a
	// refusal, never a silent conversion to headless — a caller that still asks
	// for agent tabs must see the mistake rather than have it hidden.
	ErrAgentTab = stderrors.New("agent tab refused")
	// ErrManagerHeadless is returned when a headless spawn's role resolves to
	// manager.
	//
	// Role-mode matrix Rule 2: a manager is interactive always. A headless manager
	// has no tab, no pane and no jump link — the board renders it Live and offers
	// nothing to click — and the pane wake cannot reach it, so its loop is never
	// armed. Measured 2026-11-19: `attention-controller-census-manager-mode` found live
	// headless managers carrying goal session ids. Refused rather than converted, so a
	// caller that asks for one sees the mistake.
	ErrManagerHeadless = stderrors.New("manager headless refused")
	// ErrUnknownVault is returned when a spawn names a vault the vault-cli config
	// does not list, or names neither a vault nor a cwd.
	ErrUnknownVault = stderrors.New("unknown vault")
	// ErrInvalidOpenRequest is returned when an open request is malformed: not
	// JSON, empty rows, an unknown kind, an empty or unsafe name, an empty or
	// unconfigured vault. Nothing has been opened when it is returned.
	ErrInvalidOpenRequest = stderrors.New("invalid open request")
	// ErrInvalidManagerRequest is returned when a manager request — a drive — is
	// malformed: not JSON, or naming no session. Nothing has been typed when it is
	// returned.
	ErrInvalidManagerRequest = stderrors.New("invalid manager request")
	// ErrInvalidStopRequest is returned when a stop request is malformed: not
	// JSON, an unknown kind, an empty or unsafe vault or name. Nothing has been
	// written when it is returned.
	ErrInvalidStopRequest = stderrors.New("invalid stop request")
	// ErrInvalidReconcileRequest is returned when a reconcile request is
	// malformed: not JSON, an unknown kind, an empty or unsafe vault or name.
	// Nothing has been read or written when it is returned.
	ErrInvalidReconcileRequest = stderrors.New("invalid reconcile request")
	// ErrInvalidRowStateRequest is returned when a row-state request is
	// malformed: an unknown kind, or an empty or unsafe vault or name. Nothing
	// has been read when it is returned.
	ErrInvalidRowStateRequest = stderrors.New("invalid row-state request")
	// ErrInvalidTerminateRequest is returned when a terminate request is
	// malformed: not JSON, or naming neither a session id nor a name. Nothing has
	// been signalled when it is returned.
	ErrInvalidTerminateRequest = stderrors.New("invalid terminate request")
	// ErrRestartRefused is the sentinel a restart_session refusal wraps, so the HTTP
	// route answers 400 with the refusal token in the body instead of a 500 that
	// hides the cause behind "daemon returned 500".
	ErrRestartRefused = stderrors.New("restart refused")
	// ErrNoLauncher is returned when a vault or cwd resolves to no launcher.
	//
	// Never defaulted to the bare `claude` binary: that routes around the router
	// env, the MCP config and the model selection every cc-* script carries.
	ErrNoLauncher = stderrors.New("no launcher")
	// ErrTaskTerminal is returned when a resume targets a conversation whose task
	// is already `completed` or `aborted`.
	//
	// A resume that reopens finished work silently undoes the close that reclaimed
	// its spawn slot, so the refusal is the close's counterpart rather than a
	// nicety — and it is a sentinel so a caller can tell it from a transport
	// failure that happened to mention a task.
	ErrTaskTerminal = stderrors.New("task-terminal")
	// ErrForeignVault is returned when an open or a spawn targets a vault outside
	// the daemon's own vault family.
	//
	// A daemon serves one vault family; a row from another family's vault would
	// resume its worker under a daemon whose manager never queries its parks, so
	// the worker's prompt has no answer path and it exits having done nothing. It
	// is a sentinel so a caller can tell this refusal from a transport failure that
	// happened to name a vault.
	ErrForeignVault = stderrors.New("foreign vault")
	// ErrResumeWithoutPrompt is returned when a headless resume carries no
	// opening turn.
	//
	// Such a resume spawns a child with nothing to do: it closes one empty turn
	// and the reaper stops it, so the caller is told the resume started and no
	// work is done. Measured 2026-11-16 — six of twelve flagged resumes returned
	// `state: starting`, each with a "turn closed with nothing pending" line and
	// an unchanged task file. A sentinel so a caller can tell this refusal from a
	// transport failure that happened to mention a prompt.
	ErrResumeWithoutPrompt = stderrors.New("resume-without-prompt")
	// ErrSendTimeout is returned when a line written to a child's stdin is not
	// taken within the write deadline — the child is not draining its stdin.
	//
	// It is a refusal rather than a wait. The write used to have no deadline, and
	// the flagged tick reaches it synchronously, so one child that stopped reading
	// wedged the tick for every row behind it — measured 2026-11-26: the tick
	// goroutine sat 67 minutes in `(*child).send` while the daemon stayed up. A
	// sentinel so a caller can tell a deaf child from a transport failure.
	ErrSendTimeout = stderrors.New("send-timeout")
	// ErrPaneNotFound is returned when a pane id does not resolve to a live
	// WezTerm pane. A pane id is a lease, not an identifier — WezTerm renumbers and
	// reuses it — so a stale id is refused rather than handed to the terminal. A
	// sentinel so a caller can tell "the pane is gone" (404) from "the mux could
	// not be read" (500), which are different facts.
	ErrPaneNotFound = stderrors.New("pane not found")
)
