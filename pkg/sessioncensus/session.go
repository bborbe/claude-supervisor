// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

// Anchor is the page whose frontmatter names a session, as a reader resolved
// it. PageType is `task`, `goal` or `topic`.
type Anchor struct {
	PageType string
	Role     string
	Mode     string
	// Title is the page's title, which the parked reason names so a reader
	// can open the page the entry points at.
	Title string
	// Status is the page's `status`. A `hold` page parks its session.
	Status string
	// DeferDate is the page's `defer_date` as served (a bare ISO date or the
	// RFC3339 form vault-cli normalises to). Only its date part is compared.
	DeferDate string
}

// Input is one live session as the readers found it.
type Input struct {
	SessionID    string
	Name         string
	Entrypoint   string
	Anchor       *Anchor
	OutputTokens int
}

// Session is one session's classification plus the facts the counters and the
// token family need.
type Session struct {
	SessionID    string
	Kind         string
	Mode         string
	Role         string
	TaskMode     string
	OutputTokens int
	// DefaultedKind is true when no anchor page and no manager name
	// classified this session, so Kind came from the documented default.
	DefaultedKind bool
	// DefaultedMode is true when the registry entry carried no entrypoint.
	DefaultedMode bool
	// InvalidEntrypoint is true when the entrypoint was present but outside
	// {cli, sdk-cli}.
	InvalidEntrypoint bool
	// InvalidManagerHeadless is true when a manager (by name or by a
	// goal/topic anchor) resolved onto a headless session.
	InvalidManagerHeadless bool
	// ManagerNamed is true when the registry NAME resolved to a manager.
	ManagerNamed bool
}

// Classify resolves one session. It is pure: no clock, no I/O, no error.
//
// The order is the Python's, and it is load-bearing:
//
//	mode first, because a manager that landed headless is an invalid row that
//	still carries role=manager; then the name; then the anchor; then the
//	manager/headless contradiction, which changes kind but never role.
func Classify(in Input, subjects map[string]bool) Session {
	session := Session{SessionID: in.SessionID, OutputTokens: in.OutputTokens}
	classifyMode(in.Entrypoint, &session)
	named := ManagerNameResolves(in.Name, subjects)
	if named {
		session.ManagerNamed = true
	}
	isManager := named ||
		(in.Anchor != nil && (in.Anchor.PageType == "goal" || in.Anchor.PageType == "topic"))
	switch {
	case isManager:
		session.Kind = KindManager
		session.Role = RoleManager
		session.TaskMode = TaskModeUnknown
	case in.Anchor == nil:
		session.Kind = KindWorker
		session.Role = RoleUnknown
		session.TaskMode = TaskModeUnknown
		session.DefaultedKind = true
	default:
		session.Kind = KindWorker
		session.Role = classifyRole(in.Anchor.Role)
		session.TaskMode = classifyTaskMode(in.Anchor.Mode)
	}
	if session.Kind == KindManager && session.Mode == ModeHeadless {
		session.Kind = KindInvalid
		session.InvalidManagerHeadless = true
	}
	return session
}

// classifyMode resolves the entrypoint onto the mode enum and records whether
// the value was defaulted or invalid.
func classifyMode(entrypoint string, session *Session) {
	switch entrypoint {
	case "":
		session.Mode = ModeHeadless
		session.DefaultedMode = true
	case "cli":
		session.Mode = ModeInteractive
	case "sdk-cli":
		session.Mode = ModeHeadless
	default:
		session.Mode = ModeInvalid
		session.InvalidEntrypoint = true
	}
}

// classifyRole folds an anchor's role onto the role enum, defaulting to
// unknown rather than to a guess.
func classifyRole(role string) string {
	switch role {
	case RoleManager, RoleAgent, RoleHuman:
		return role
	default:
		return RoleUnknown
	}
}

// classifyTaskMode folds an anchor's mode onto the task_mode enum. A
// `non_interactive` task is a headless one.
func classifyTaskMode(mode string) string {
	switch mode {
	case "interactive":
		return TaskModeInteractive
	case "headless", "non_interactive":
		return TaskModeHeadless
	default:
		return TaskModeUnknown
	}
}
