// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// This file is the session page's wire contract: tygo generates
// frontend/src/types.ts from it (`make types`). Keep it to JSON types only.

// RunningSessionType is what kind of process a running session is.
type RunningSessionType string

const (
	// RunningSessionInteractive is a session with a terminal UI.
	RunningSessionInteractive RunningSessionType = "interactive"
	// RunningSessionHeadless is a session driven without a terminal.
	RunningSessionHeadless RunningSessionType = "headless"
	// RunningSessionBackground is a session moved to the background.
	RunningSessionBackground RunningSessionType = "background"
)

// RunningSessionTab is where a running session shows.
type RunningSessionTab string

const (
	// RunningSessionTabOpen — a WezTerm tab shows the session.
	RunningSessionTabOpen RunningSessionTab = "open"
	// RunningSessionTabNone — no terminal shows the session.
	RunningSessionTabNone RunningSessionTab = "none"
	// RunningSessionTabElsewhere — a terminal that is not WezTerm shows it.
	RunningSessionTabElsewhere RunningSessionTab = "elsewhere"
	// RunningSessionTabUnknown — the pane list could not be read.
	RunningSessionTabUnknown RunningSessionTab = "unknown"
)

// RunningSessionPage is the vault page that names a session as its own.
type RunningSessionPage struct {
	Vault string `json:"vault"`
	// Kind is task, goal or topic.
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

// RunningSession is one running Claude Code session.
type RunningSession struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Type   RunningSessionType `json:"type"`
	Status string             `json:"status"`
	Cwd    string             `json:"cwd"`
	Tab    RunningSessionTab  `json:"tab"`
	// CanShow, CanAttach and CanDetach say which button works right now: focus
	// the open tab, open a new one, or close the tab and keep the session.
	CanShow   bool `json:"can_show"`
	CanAttach bool `json:"can_attach"`
	CanDetach bool `json:"can_detach"`
	// Page is absent for a session no vault page names.
	Page *RunningSessionPage `json:"page,omitempty"`
}

// RunningSessionList is the body of GET /api/1.0/running-sessions.
type RunningSessionList struct {
	Sessions []RunningSession `json:"sessions"`
	// Warnings names each source that could not be read; the sessions are listed
	// anyway, without what that source would have added.
	Warnings []string `json:"warnings"`
}
