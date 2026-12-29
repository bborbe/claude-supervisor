// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"net/http"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Route is one session sub-action: its name, the handler that serves it, and the
// invariants every session route must satisfy.
//
// The table is the single dispatch source. Session looks a row up by action, and
// the parity test drives the same slice, so a route cannot be served without
// being asserted. Keeping the applicability of each invariant as row data rather
// than as prose makes an omission an edit to one list, visible at the point it
// happens rather than at review.
type Route struct {
	// Action is the path segment after /api/1.0/sessions/{id}/.
	Action string

	// Handle serves one request, with the session id already parsed out of the
	// path. Each row closes over the collaborators the daemon wires once.
	Handle func(
		ctx context.Context,
		resp http.ResponseWriter,
		req *http.Request,
		id string,
		requestID string,
	)

	// NeedsSequencer marks a row that cannot run without a sequencer: with a nil
	// one it must answer 503, never panic and never hang.
	NeedsSequencer bool

	// SequencerFree says why a row does not need a sequencer. Every row with
	// NeedsSequencer false carries one, so "false" is a decision rather than an
	// oversight.
	SequencerFree string

	// MultiStep marks a row that can run a multi-step macro, so a run that stops
	// early must be reported through the response's own partial and steps fields
	// rather than as a bare success.
	MultiStep bool
}

// SessionExtras carries the collaborators the activity, pane and jump routes
// need — including the batched activity read, which shares them with the
// per-session route. A zero value leaves those routes answering 503, so a caller
// that serves only the child actions (a test, or an embedder) need not wire them.
type SessionExtras struct {
	// Registry reads Claude Code's session registry, the source of a session's
	// pid, cwd, name and registry-file location.
	Registry pkg.SessionRegistry
	// Supervisor is the child table, used as the cwd fallback for a session the
	// registry does not list (a headless child this daemon spawned).
	Supervisor pkg.Supervisor
	// Transcripts reads a session's transcript file, the source of its mtime.
	Transcripts pkg.TranscriptReader
	// Joiner resolves a pid to its WezTerm pane.
	Joiner pkg.PaneJoiner
	// Tabs focuses a pane on a jump.
	Tabs pkg.TabClient
	// OtherTerminal focuses the tab of a session no WezTerm pane shows. Nil leaves
	// such a jump at its no-pane answer.
	OtherTerminal pkg.OtherTerminal
	// SessionTabs opens and closes the tab of a running session on an attach or a
	// detach. Nil makes both routes answer 503.
	SessionTabs pkg.SessionTabs
	// PS reads the process table for the resume evidence's process-holder
	// check. Nil degrades local_process to unknown.
	PS pkg.PsReader
	// Ledger reads one session's spawn-ledger row for the resume evidence's
	// origin. Nil leaves origin to this host's own records.
	Ledger pkg.LedgerLookup
	// ProjectsDir overrides the harness projects directory the resume evidence
	// scans for transcripts; empty means pkg.DefaultProjectsDir().
	ProjectsDir string
	// TranscriptLister overrides the filesystem lister the resume evidence scan
	// uses; nil means the filesystem.
	TranscriptLister pkg.TranscriptLister
	// TabInbox is the inbox of sessions the supervisor does not hold. Nil leaves
	// the inbox route to the supervisor's children.
	TabInbox pkg.TabInbox
	// TypingTurns lends the lock of a tab session to a caller that presses keys in
	// it. Nil answers 503.
	TypingTurns pkg.TypingTurns
}

// firstGuard is the guard a caller wired, or the zero guard when it wired none.
//
// The zero guard refuses a permission answer rather than letting an unclassified
// gate through — the fail-closed default the guard itself documents — so a caller
// that omits the argument gets a refusal, never an unchecked answer.
func firstGuard(guards []pkg.PermissionTierGuard) pkg.PermissionTierGuard {
	if len(guards) > 0 {
		return guards[0]
	}
	return pkg.PermissionTierGuard{}
}

// Routes builds the session action table.
//
// It is a function rather than a package variable because each row closes over
// the collaborators the daemon wires once — the supervisor, the sequencer and
// the session locks — which differ per process, not per request.
//
// guards is optional so a caller that answers no permission park (every existing
// spec, and any embedder that serves only reads) needs no probe wiring. A caller
// that passes none gets the zero guard, which refuses a permission answer rather
// than letting an unclassified gate through — the fail-closed default the guard
// itself documents.
func Routes(
	supervisor pkg.Supervisor,
	sequencer pkg.Sequencer,
	locks *pkg.SessionLocks,
	extras SessionExtras,
	guards ...pkg.PermissionTierGuard,
) []Route {
	routes := childRoutes(supervisor, sequencer, locks, firstGuard(guards))
	routes = append(routes, inboxRoute(sessionInbox{supervisor: supervisor, tabs: extras.TabInbox}))
	routes = append(routes, typingTurnRoute(extras.TypingTurns))
	return append(routes, sessionReadRoutes(extras)...)
}

// childRoutes is the table of actions served against one child.
func childRoutes(
	supervisor pkg.Supervisor,
	sequencer pkg.Sequencer,
	locks *pkg.SessionLocks,
	guard pkg.PermissionTierGuard,
) []Route {
	return []Route{
		{
			Action: "answer",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleAnswer(ctx, resp, req, supervisor, guard, id)
			},
			// An answer resolves a request the child already registered. It writes
			// to the child's pending gate, not to a turn, so it starts no macro.
			SequencerFree: "resolves a request the child already registered; runs no turn",
		},
		{
			Action: "message",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleMessage(ctx, resp, req, supervisor, locks, id)
			},
			// One turn, serialized by the session lock. Starting a macro would need
			// the sequencer's step-by-step reporting, which a single turn has not.
			SequencerFree: "a single turn, serialized by the session lock; starts no macro",
		},
		{
			Action: "question",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, requestID string,
			) {
				handleQuestion(ctx, resp, req, supervisor, id, requestID)
			},
			// Registers, polls or forgets a pending request. None of the three runs
			// a turn on the child.
			SequencerFree: "registers, polls or forgets a pending request; runs no turn",
		},
		{
			Action: "events",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleEvents(ctx, resp, req, supervisor, id)
			},
			// The stream only subscribes: it writes to the caller and never to the
			// child, so there is nothing for a sequencer to advance.
			SequencerFree: "subscribes only; writes to the caller, never to the child",
		},
		{
			Action: "commands",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleCommands(ctx, resp, req, sequencer, id)
			},
			NeedsSequencer: true,
			MultiStep:      true,
		},
		{
			Action: "model",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleModel(ctx, resp, req, supervisor, sequencer, id)
			},
			NeedsSequencer: true,
			MultiStep:      true,
		},
		{
			Action: "permission-mode",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handlePermissionMode(ctx, resp, req, supervisor, locks, id)
			},
			// The mode travels as the SDK's own control request rather than as a
			// turn, so the session lock serializes it and no macro runs.
			SequencerFree: "control request, serialized by the session lock; runs no macro",
		},
	}
}

// sessionReadRoutes is the per-session read surface the board uses instead of
// its own filesystem reads: activity, pane resolve, jump, attach and detach.
func sessionReadRoutes(extras SessionExtras) []Route {
	return []Route{
		{
			Action: "activity",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleActivity(ctx, resp, req, id, extras)
			},
			// Reads the registry and the transcript file; runs no turn on the child.
			SequencerFree: "reads the registry and the transcript file; runs no turn",
		},
		{
			Action: "pane",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handlePane(ctx, resp, req, id, extras)
			},
			// Reads the registry and wezterm's pane list; runs no turn.
			SequencerFree: "reads the registry and wezterm's pane list; runs no turn",
		},
		{
			Action: "jump",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleJump(ctx, resp, req, id, extras)
			},
			// Focuses an existing pane; writes to wezterm, never to the child.
			SequencerFree: "focuses an existing pane; writes to wezterm, never to the child",
		},
		{
			Action: "attach",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleAttach(ctx, resp, req, id, extras)
			},
			// Opens or focuses a tab on the session's dtach socket; runs no turn.
			SequencerFree: "opens or focuses a wezterm tab; writes nothing to the child",
		},
		{
			Action: "detach",
			Handle: func(
				ctx context.Context, resp http.ResponseWriter, req *http.Request,
				id string, _ string,
			) {
				handleDetach(ctx, resp, req, id, extras)
			},
			// Closes a dtach client's tab; the session behind it keeps running.
			SequencerFree: "closes a wezterm tab; writes nothing to the child",
		},
	}
}

// inboxRoute is the inbox row of the session action table. It stands apart from
// childRoutes because it also serves sessions that are no child of the supervisor.
func inboxRoute(inbox sessionInbox) Route {
	return Route{
		Action: "inbox",
		Handle: func(
			ctx context.Context, resp http.ResponseWriter, req *http.Request,
			id string, _ string,
		) {
			handleInbox(ctx, resp, req, inbox, id)
		},
		// The route never writes a turn itself, which is why it takes no lock
		// here: the supervisor writes the item at a turn boundary, the tab inbox
		// types it into a free input box, and both take the session lock for it.
		SequencerFree: "records an item and lists them; the inbox delivers it " +
			"later, on its own, and respects the session lock there",
	}
}
