// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

// The closed label vocabulary the census renders. A session that cannot be
// classified is rendered `invalid` on the axis that failed, never `unknown`.
const (
	// KindManager is a session whose registry name or anchor page resolves to a
	// manager.
	KindManager = "manager"
	// KindWorker is a session that is not a manager.
	KindWorker = "worker"
	// KindInvalid is a manager that resolved onto a headless session — a
	// combination that cannot exist, rendered so the contradiction is countable.
	KindInvalid = "invalid"

	// ModeInteractive is a session started from the `cli` entrypoint.
	ModeInteractive = "interactive"
	// ModeHeadless is a session started from `sdk-cli`, or one whose entrypoint
	// was absent and took the documented default.
	ModeHeadless = "headless"
	// ModeInvalid is a session whose entrypoint was present but unrecognised.
	ModeInvalid = "invalid"

	// RoleManager is the role of a manager session.
	RoleManager = "manager"
	// RoleAgent is the role of an agent-owned task session.
	RoleAgent = "agent"
	// RoleHuman is the operator's own workspace.
	RoleHuman = "human"
	// RoleUnknown is the fold for an absent or unrecognised role. It is the only
	// non-defaulted fallback: role never defaults.
	RoleUnknown = "unknown"

	// TaskModeInteractive is a task page whose `mode` is `interactive`.
	TaskModeInteractive = "interactive"
	// TaskModeHeadless is a task page whose `mode` is `headless` or
	// `non_interactive`.
	TaskModeHeadless = "headless"
	// TaskModeUnknown is the fold for an absent or unrecognised task mode.
	TaskModeUnknown = "unknown"

	// AxisKind and AxisMode are the two `axis` label values on
	// claude_session_census_defaulted_sessions. There is no `role` or
	// `task_mode` axis: those two fold to `unknown` instead of defaulting.
	AxisKind = "kind"
	AxisMode = "mode"

	// ReasonEntrypoint and ReasonManagerHeadless are the ONLY two values of
	// the `reason` label. An unrecognised role or task_mode never produces a
	// third: it folds to `unknown`.
	ReasonEntrypoint      = "entrypoint"
	ReasonManagerHeadless = "manager_headless"
)

// Kinds is the closed set of `kind` label values, in the order the Python's
// tuple declared them. It is the renderer's validation set: no member may be
// added without a test change.
var Kinds = []string{KindManager, KindWorker, KindInvalid}

// Modes is the closed set of `mode` label values, in declaration order.
var Modes = []string{ModeInteractive, ModeHeadless, ModeInvalid}

// Roles is the closed set of `role` label values, in declaration order.
var Roles = []string{RoleManager, RoleAgent, RoleHuman, RoleUnknown}

// TaskModes is the closed set of `task_mode` label values, in declaration order.
var TaskModes = []string{TaskModeInteractive, TaskModeHeadless, TaskModeUnknown}

// InEnum reports whether value is a member of allowed. It is the single guard
// the renderer uses to refuse a label the dashboard does not know.
func InEnum(value string, allowed []string) bool {
	for _, member := range allowed {
		if value == member {
			return true
		}
	}
	return false
}
