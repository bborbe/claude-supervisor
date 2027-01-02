// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"strconv"
	"strings"
)

// Open kinds.
const (
	OpenKindTask  = "task"
	OpenKindGoal  = "goal"
	OpenKindTopic = "topic"
)

// Open branches.
const (
	OpenBranchJump    = "jump"
	OpenBranchLive    = "live"
	OpenBranchResume  = "resume"
	OpenBranchCreate  = "create"
	OpenBranchYours   = "yours"
	OpenBranchRefused = "refused"
	// OpenBranchInProgress is the verdict the request faces return when the row
	// is still being opened after OpenRequestBudget: the work continues in the
	// daemon, so the row is neither opened nor refused yet.
	OpenBranchInProgress = "in-progress"
)

// Open paths.
const (
	OpenPathHeadless = "headless"
	OpenPathTab      = "tab"
	OpenPathNone     = "none"
)

// Where a verdict's role came from.
const (
	OpenRoleSourceOnDisk    = "on-disk"
	OpenRoleSourceDefaulted = "defaulted"
	OpenRoleSourceKind      = "kind"
)

// OpenModeNoteNormalised is the non-empty mode_note value a normalised row
// reports. OpenModeNoteOverridePrefix is the other one: an explicit override
// records the requested mode after it.
const OpenModeNoteNormalised = "normalised interactive->headless"

// OpenModeNoteOverridePrefix prefixes the mode_note value an explicit mode
// override records; the requested mode follows it.
const OpenModeNoteOverridePrefix = "override -> "

// The open verdict's own mode_source values. They are NOT the spawn ledger's
// mode_source (argument|env|config|default) and not the restart verdict's
// (carried|override) — three fields share the name and mean different things.
const (
	OpenVerdictModeSourceRow      = "row"
	OpenVerdictModeSourceOverride = "override"
)

// Open refusal reasons.
const (
	OpenReasonMissingRow          = "missing-row"
	OpenReasonRowUnreadable       = "row-unreadable"
	OpenReasonDaemonUnreadable    = "daemon-unreadable"
	OpenReasonUndecidableRole     = "undecidable-role"
	OpenReasonManagerModeHeadless = "manager-mode-headless"
	OpenReasonBackgroundSession   = "bg-session"
	OpenReasonOverrideConflict    = "override-conflict"
	OpenReasonOverrideUnsupported = "override-unsupported-kind"
	OpenReasonTruncatedID         = "truncated-id"
	OpenReasonLivenessUnreadable  = "liveness-unreadable"
	OpenReasonAnswerPath          = "answer-path"
	OpenReasonRoleMapKeyMissing   = "role-map-key-missing"
	OpenReasonHoldWindow          = "hold-window"
	OpenReasonGoalLoopUnsupported = "goal-loop-unsupported"
	OpenReasonTargetUnsupported   = "target-unsupported"
	OpenReasonInFlight            = "in-flight"
	OpenReasonSpawnRefused        = "spawn-refused"
	OpenReasonVaultMismatch       = "vault-mismatch"
	OpenReasonNoCallerSession     = "no-caller-session"
	OpenReasonParked              = "parked"
	OpenReasonStartFailed         = "start-failed"
	// OpenReasonForeignAssignee refuses a page whose recorded session ran on
	// another machine and whose assignee is not the current user.
	OpenReasonForeignAssignee = "foreign-assignee"
	// OpenReasonJobRunning refuses a page a cluster job is still working on.
	OpenReasonJobRunning = "job-running"
	// OpenReasonOwnerUnreadable refuses a page whose owner could not be read.
	OpenReasonOwnerUnreadable = "owner-unreadable"
	// OpenReasonPageFinished is the tick's refusal of a `completed` or `aborted`
	// page. Only the daemon's own open is refused with it, never a caller's.
	OpenReasonPageFinished = "page-finished"
)

// OpenWindowKeyHold is the role-map key no open may ever land in.
const OpenWindowKeyHold = "Hold"

// OpenAnswerPathRemedy is the role-aware remedy of role-mode matrix
// § Answer-path remedy for an agent row. It never says "open interactive":
// that is the tab Rule 2 forbids an agent.
const OpenAnswerPathRemedy = "arm this session's manager loop and re-run"

// openRemedies is the remedy every refusal carries, keyed by its reason token.
//
// Kept beside the tokens so a new reason cannot land without one. The
// answer-path entry is the only one that is role-aware, and it never suggests
// opening a tab for an agent (role-mode matrix § Answer-path remedy).
var openRemedies = map[string]string{
	OpenReasonMissingRow:          "check the page title, kind and vault, then re-run",
	OpenReasonRowUnreadable:       "fix the page or its vault, then re-run",
	OpenReasonDaemonUnreadable:    "restore the daemon's read access to its vault (macOS Full-Disk-Access), then re-run",
	OpenReasonUndecidableRole:     "set role to agent, human or manager on the task, then re-run",
	OpenReasonManagerModeHeadless: "remove mode: headless from the page — a manager opens as a tab — then re-run",
	OpenReasonBackgroundSession:   "stop the background session with `claude stop <id>`, then re-run open to start it as a tab",
	OpenReasonOverrideConflict:    "pass exactly one of --interactive or --headless, then re-run",
	OpenReasonOverrideUnsupported: "the override opens task rows only — a goal or topic page opens as a tab",
	OpenReasonTruncatedID:         "write the full 36-character claude_session_id on the page, or clear it, then re-run",
	OpenReasonLivenessUnreadable:  "re-run once the session registry is readable",
	OpenReasonAnswerPath:          OpenAnswerPathRemedy,
	OpenReasonRoleMapKeyMissing:   "add the key with a window_id to the WezTerm role map, then re-run",
	OpenReasonHoldWindow:          "point the key at its own window in the WezTerm role map, then re-run",
	OpenReasonGoalLoopUnsupported: "the open endpoint does not port goal_loop rows; open this row by hand",
	OpenReasonTargetUnsupported:   "the open endpoint opens local rows only; spawn this row on its target with spawn_agent",
	OpenReasonInFlight:            "wait for the other open of this row to finish, then re-run",
	OpenReasonSpawnRefused:        "read the message, clear what refused (a slot, the launcher or the task state), then re-run",
	OpenReasonVaultMismatch:       "open the row through a daemon serving its own vault family, then re-run",
	OpenReasonNoCallerSession:     "pass this session's id in the X-Claude-Code-Session-Id header, then re-run",
	OpenReasonParked:              "wait for the park to clear, or post an attention card for the operator to answer (attention-ask post), then re-run",
	OpenReasonStartFailed:         "the tab is open but its first turn never ran — re-send the start command into that pane, or open the row again",
	OpenReasonForeignAssignee: "ask the assignee, or post an attention card for the operator to answer this row " +
		"(attention-ask post) and re-run with force and that card",
	OpenReasonJobRunning:      "wait for the cluster job to end (it clears current_job), then re-run",
	OpenReasonOwnerUnreadable: "make `vault-cli <kind> get` for this page and `vault-cli config current-user` work, then re-run",
	OpenReasonPageFinished:    "nothing to do: the page is finished; open it by hand with /supervisor:open, or set its status back to in_progress",
}

// openFlagTruthy is the supervisor's strict YAML-boolean predicate, mirrored
// from pkg/sweepgate/task.go `operatorFlagged` and claude-supervisor
// `commands/open.md` § Gate 3. Nothing wider is accepted: a `1` is not a flag.
var openFlagTruthy = map[string]bool{
	"true": true, "True": true, "TRUE": true,
	"yes": true, "Yes": true, "YES": true,
	"on": true, "On": true, "ON": true, "y": true, "Y": true,
}

// OpenRow is one row of an open request.
type OpenRow struct {
	Kind      string `json:"kind"`
	Vault     string `json:"vault"`
	Name      string `json:"name"`
	FirstStep string `json:"first_step"`
	// Force opens a parked row anyway. It is per-row and explicit: a caller must
	// ask for it by name, and the open records the override. A caller may force
	// only when the row carries the operator's flag that keeps it running or when
	// OperatorCard names an attention card the operator answered for this exact
	// row; no caller-supplied session identity is trusted.
	Force bool `json:"force,omitempty"`
	// OperatorCard is the attention card id the caller claims the operator
	// answered for this row. It is not taken on trust: the executor reads the
	// card from the attention store and accepts it only when it was answered by
	// the operator and names this row.
	OperatorCard string `json:"operator_card,omitempty"`
	// Interactive and Headless are the caller's explicit mode override. Exactly
	// one may be set; both is a refusal (override-conflict) and neither means no
	// override. They are two booleans rather than one string so the endpoint can
	// refuse the both-set case itself, which a single value could never carry.
	Interactive bool `json:"interactive,omitempty"`
	Headless    bool `json:"headless,omitempty"`
	// Page, when set, is the row's page as the caller already read it — the
	// flagged tick fills it from its own row so the executor does not list the
	// vault again. Nil makes the executor read the page through vault-api.
	Page *OpenPage `json:"-"`
}

// OpenVerdict is the one answer an open returns per row.
//
// Field set and token values: docs/open-endpoint.md § Verdict. An empty
// string means "not decided for this row" (a row refused at the page read
// has no role yet); window_id is null unless the row opened, or will open,
// a tab.
type OpenVerdict struct {
	Kind       string `json:"kind"`
	Vault      string `json:"vault"`
	Name       string `json:"name"`
	Role       string `json:"role"`
	RoleSource string `json:"role_source"`
	Mode       string `json:"mode"`
	ModeNote   string `json:"mode_note"`
	// ModeSource says what decided Mode: "row" when the row's role/mode did,
	// "override" when the caller's flag did. It is the open verdict's own field,
	// distinct from the spawn ledger's and the restart verdict's mode_source.
	ModeSource string `json:"mode_source"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	WindowKey  string `json:"window_key"`
	WindowID   *int   `json:"window_id"`
	SessionID  string `json:"session_id"`
	PaneID     string `json:"pane_id"`
	// StartFailed reports that the tab opened but its start command never reached
	// the pane, so the row is not "opened" — it failed to start. It is set on a
	// tab resume or create whose start command did not land; a live/jump row never
	// sends one.
	StartFailed bool `json:"start_failed"`
	// Bind is the endpoint's own record of the task bind it performed, or null
	// on a row that binds nothing (tab, refused, no task). It is the only
	// evidence that distinguishes the endpoint's write from a spawned child
	// stamping itself through /vault-cli:work-on-task.
	Bind    *OpenBind `json:"bind"`
	Reason  string    `json:"reason"`
	Remedy  string    `json:"remedy"`
	Message string    `json:"message"`
	// Caller, Force and Park are log-only provenance: the calling session id
	// ("tick" for the daemon's own open, "-" when the caller passed none), the
	// row's force flag, and the park marker the row carried. They ride the log
	// line, never the JSON response, so an operator or an audit can tell who
	// forced an open over which park.
	Caller string `json:"-"`
	Force  bool   `json:"-"`
	Park   string `json:"-"`
}

// OpenRefusal is one named refusal: its reason token, the detail, the remedy.
type OpenRefusal struct {
	Reason  string
	Message string
	Remedy  string
}

// OpenPage is what the executor read for one row's page.
type OpenPage struct {
	// Found is false when no page of the row's kind exists in the vault.
	Found bool
	// ReadErr is set when a page exists but could not be read.
	ReadErr error
	// Path is the page's absolute path; set when Found.
	Path string
	// Fields are the page's top-level frontmatter scalars.
	Fields map[string]string
}

// OpenLiveEntry is one live session-registry entry.
type OpenLiveEntry struct {
	PID       int
	SessionID string
	Name      string
	// Kind is the registry's session kind: "bg" for a Claude Code background
	// session (no WezTerm pane), empty when the entry is older than the field.
	Kind string
}

// OpenRowFacts is everything DecideOpen reads for one row.
type OpenRowFacts struct {
	Row  OpenRow
	Page OpenPage
	// Live is the registry's live set; LiveErr is set when it could not be read.
	Live    []OpenLiveEntry
	LiveErr error
	// PaneFor returns the WezTerm pane a live pid is attached to, or "" for
	// none. It is consulted only for a human or manager row that matched a live
	// entry; nil means no pane is known for any pid.
	PaneFor func(pid int) string
	// Park is the subject's park state; ParkErr is set when it could not be
	// read (the guard fails closed).
	Park    OpenPark
	ParkErr error
	// OperatorCardAnswered reports that the attention card named on the row was
	// answered by the operator and names this exact row. It is decided by the
	// executor against the attention store, never taken from the request.
	OperatorCardAnswered bool
	// TranscriptExists reports whether a recorded session id has a transcript on
	// disk. Nil means "assume it exists" — the historical behaviour: a recorded
	// id with no live entry is always resumed.
	TranscriptExists func(sessionID string) bool
	// ForeignWork reads who the page belongs to and whether a cluster job is on
	// it. It is asked only before a recorded id is abandoned; nil leaves the
	// guard off, which is only correct in a test that does not exercise it.
	ForeignWork func() (OpenForeignWork, error)
	// TakeoverApproved reports whether the operator answered the attention card
	// named on the row for this exact row. It is asked only for a forced open of
	// a page assigned to someone else; nil means no.
	TakeoverApproved func() bool
}

// OpenDecision is DecideOpen's answer: the verdict so far plus what the
// executor needs to finish the open.
type OpenDecision struct {
	Verdict OpenVerdict
	// Resume is the recorded session id a resume continues; empty otherwise.
	Resume string
	// StaleSessionID is a recorded session id abandoned because it has no
	// transcript: the open creates a fresh session and the page bind replaces
	// this exact id with the new one, so the next tick sees the live session
	// instead of the dead id.
	StaleSessionID string
	// StaleSessionHost is where StaleSessionID was created; empty means unknown.
	StaleSessionHost string
	// Shipping reports a task's `shipping: true`.
	Shipping bool
	// OperatorNamed reports `flag: true` set by an opening actor.
	OperatorNamed bool
	// WriteRole and WriteMode are the task values to write back with
	// `vault-cli task set`; empty means no write.
	WriteRole string
	WriteMode string
	// EffectiveRole is the role routing and both role guards use when a caller
	// overrode the mode: "human" for --interactive, "agent" for --headless.
	// Verdict.Role keeps the row-derived role, so the verdict stays attributable.
	// Empty means no override — use Verdict.Role.
	EffectiveRole string
	// ParkOverride is the park a `force` open overrode; nil otherwise. The
	// executor records it in the verdict message and one log line.
	ParkOverride *OpenPark
	// TakeoverFrom is the assignee whose page an approved `force` open takes
	// over; empty otherwise. The executor records it in the verdict message and
	// one log line.
	TakeoverFrom string
}

// OpenWindow is the WezTerm window a tab row resolved to.
type OpenWindow struct {
	Key  string
	ID   int
	Chip string
}

// refuse turns the verdict into a named refusal.
//
// It leaves Path, Role, Mode and WindowKey as they were, so a refusal decided
// after the path is known still reports it (an agent refused `answer-path`
// logs `path=headless`).
func (v *OpenVerdict) refuse(refusal OpenRefusal) {
	v.Branch = OpenBranchRefused
	v.Reason = refusal.Reason
	v.Message = refusal.Message
	v.Remedy = refusal.Remedy
	if v.Remedy == "" {
		v.Remedy = openRemedies[refusal.Reason]
	}
	v.WindowID = nil
}

// DecideOpen turns one row's facts into its verdict and the hints the
// executor needs.
//
// It does no file, exec, registry or role-map read itself: it only calls the
// lazy lookups in facts, and only on the branch that needs them. The first
// match wins, in the order docs/open-endpoint.md § Decision order gives. A
// refusal at any step clears the write-back hints, because a refused row is
// never written (spec DB7).
func DecideOpen(facts OpenRowFacts) OpenDecision {
	decision := OpenDecision{Verdict: OpenVerdict{
		Kind:  facts.Row.Kind,
		Vault: facts.Row.Vault,
		Name:  facts.Row.Name,
		Path:  OpenPathNone,
	}}
	if !decideOpenPage(&decision, facts) {
		return decision
	}
	if !decideOpenPark(&decision, facts) {
		return decision
	}
	if !decideOpenRole(&decision, facts) {
		return decision
	}
	if !decideOpenOverride(&decision, facts) {
		return decision
	}
	// A `yours` row opens nothing — unless the caller overrode the mode, which is
	// exactly the case the flag exists for (a task row declaring role: manager).
	if decision.Verdict.Branch == OpenBranchYours && decision.EffectiveRole == "" {
		return decision
	}
	// The override sets Mode itself; running decideOpenMode would overwrite it and
	// re-arm the write-back this feature exists to prevent.
	if decision.EffectiveRole == "" {
		if !decideOpenMode(&decision, facts) {
			return decision
		}
	}
	if !unportedOpenFields(&decision, facts) {
		return decision
	}
	if !decideOpenSession(&decision, facts) {
		return decision
	}
	decideOpenBranch(&decision, facts)
	return decision
}

// decideOpenPage implements § Decision order item 1.
func decideOpenPage(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	kind := verdict.Kind
	if kind != OpenKindTask && kind != OpenKindGoal && kind != OpenKindTopic {
		return refuseOpen(decision, OpenReasonMissingRow,
			fmt.Sprintf("unknown kind %q", kind))
	}
	if !facts.Page.Found && facts.Page.ReadErr == nil {
		return refuseOpen(decision, OpenReasonMissingRow,
			fmt.Sprintf("no %s page named %q in vault %q", kind, verdict.Name, verdict.Vault))
	}
	if facts.Page.ReadErr != nil {
		return refuseOpen(decision, OpenReasonRowUnreadable,
			fmt.Sprintf("read %s page %q failed: %v", kind, verdict.Name, facts.Page.ReadErr))
	}
	return true
}

// decideOpenPark refuses a parked subject before any role, mode or branch
// decision — so no spawn or resume can happen behind a park.
//
// A subject carrying an unexpired `.sleeping`, a future `defer_date`, or a
// stand-down (`running: false` not lifted by the operator's flag) is parked.
// `force: true` on the row overrides the park ONLY when the row carries the
// operator's authority: the operator flag that keeps it running
// (FlagKeepsRunning) or an attention card the operator answered for this exact
// row. No caller-supplied session identity is trusted. A bare force is refused,
// and the refusal names the card route instead of advising force. An unreadable
// marker refuses too: the guard fails closed.
func decideOpenPark(decision *OpenDecision, facts OpenRowFacts) bool {
	if facts.ParkErr != nil {
		return refuseOpen(decision, OpenReasonParked,
			fmt.Sprintf("read park state for %q failed: %v", facts.Row.Name, facts.ParkErr))
	}
	park := facts.Park
	if park.Kind == "" {
		return true
	}
	if facts.Row.Force {
		if openForceAuthorized(facts) {
			decision.ParkOverride = &park
			return true
		}
		return refuseOpen(decision, OpenReasonParked, fmt.Sprintf(
			"%q is parked: %s %s — an agent's force is not operator authority; "+
				"post an attention card for the operator to answer this row (attention-ask post), "+
				"or have the operator flag or open it",
			facts.Row.Name, park.Marker, park.Instant,
		))
	}
	return refuseOpen(decision, OpenReasonParked, fmt.Sprintf(
		"%q is parked: %s %s — wait for the park to clear, or post an attention card "+
			"for the operator to answer this row (attention-ask post)",
		facts.Row.Name, park.Marker, park.Instant,
	))
}

// openForceAuthorized reports whether a `force: true` open may override the
// park. Only the operator's authority counts:
//   - the row's operator flag that keeps it running (FlagKeepsRunning);
//   - an attention card the operator answered for this exact row.
//
// A caller's claim in the request is never proof, and the calling session id
// arrives in an unauthenticated header, so no caller-supplied identity is
// trusted — the operator's own Start works because it writes `running: true`,
// which lifts the stand-down before the open.
func openForceAuthorized(facts OpenRowFacts) bool {
	if flagKeepsRunning(facts.Page.Fields) {
		return true
	}
	return facts.OperatorCardAnswered
}

// decideOpenRole implements § Decision order item 2.
//
// A task `role: manager` is the operator's own session: it is reported as
// `yours` and nothing else is decided, so the caller can return without
// opening anything.
func decideOpenRole(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	switch verdict.Kind {
	case OpenKindGoal, OpenKindTopic:
		verdict.Role = RoleManager
		verdict.RoleSource = OpenRoleSourceKind
		return true
	case OpenKindTask:
		return decideOpenTaskRole(decision, facts)
	default:
		return false
	}
}

func decideOpenTaskRole(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	role := strings.TrimSpace(facts.Page.Fields["role"])
	switch role {
	case "":
		verdict.Role = RoleAgent
		verdict.RoleSource = OpenRoleSourceDefaulted
		decision.WriteRole = RoleAgent
	case RoleAgent, RoleHuman:
		verdict.Role = role
		verdict.RoleSource = OpenRoleSourceOnDisk
	case RoleManager:
		verdict.Role = RoleManager
		verdict.RoleSource = OpenRoleSourceOnDisk
		verdict.Branch = OpenBranchYours
		verdict.Path = OpenPathNone
	default:
		return refuseOpen(decision, OpenReasonUndecidableRole,
			fmt.Sprintf("task role %q is not agent, human or manager", role))
	}
	return true
}

// decideOpenMode implements § Decision order item 3, role-mode matrix Rule 2.
func decideOpenMode(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	stored := strings.TrimSpace(facts.Page.Fields["mode"])
	switch verdict.Role {
	case RoleAgent:
		decideAgentMode(decision, stored)
		return true
	case RoleHuman:
		verdict.Mode = SpawnModeInteractive
		if stored == "" {
			decision.WriteMode = SpawnModeInteractive
		}
		return true
	case RoleManager:
		return decideManagerMode(decision, stored)
	default:
		return false
	}
}

// decideOpenOverride applies a caller's explicit mode override.
//
// It sets EffectiveRole — the role routing (openPathFor) and both role guards
// use — while Verdict.Role keeps the row-derived role, so the verdict and the
// ledger can still tell an override from a row-derived mode. It writes nothing:
// WriteMode and WriteRole are cleared, because the page must stay unchanged.
// That clear is load-bearing — decideAgentMode and decideOpenMode both arm a
// write-back, and leaving one armed stamps `mode:` onto the row.
func decideOpenOverride(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	interactive := facts.Row.Interactive
	headless := facts.Row.Headless
	if !interactive && !headless {
		verdict.ModeSource = OpenVerdictModeSourceRow
		return true
	}
	if interactive && headless {
		return refuseOpen(decision, OpenReasonOverrideConflict,
			"both --interactive and --headless were requested; they are mutually exclusive")
	}
	if verdict.Kind != OpenKindTask {
		return refuseOpen(decision, OpenReasonOverrideUnsupported,
			fmt.Sprintf(
				"%s page %q cannot take a mode override; a manager page opens as a tab",
				verdict.Kind, verdict.Name,
			))
	}
	mode, role := SpawnModeHeadless, RoleAgent
	if interactive {
		mode, role = SpawnModeInteractive, RoleHuman
	}
	decision.EffectiveRole = role
	verdict.Mode = mode
	verdict.ModeSource = OpenVerdictModeSourceOverride
	verdict.ModeNote = OpenModeNoteOverridePrefix + mode
	decision.WriteMode = ""
	decision.WriteRole = ""
	return true
}

// decideAgentMode forces an agent headless and records the write-back the
// executor needs. A stored `interactive` is normalised and reported; any other
// unrecognised value is overwritten without the note, which names only the
// interactive case.
func decideAgentMode(decision *OpenDecision, stored string) {
	verdict := &decision.Verdict
	verdict.Mode = SpawnModeHeadless
	switch stored {
	case SpawnModeHeadless:
		// Already correct: no write.
	case SpawnModeInteractive:
		verdict.ModeNote = OpenModeNoteNormalised
		decision.WriteMode = SpawnModeHeadless
	case "":
		decision.WriteMode = SpawnModeHeadless
	default:
		decision.WriteMode = SpawnModeHeadless
	}
}

// decideManagerMode forces a goal or topic manager interactive and refuses a
// page that declares itself headless. Goal and topic rows never write back.
func decideManagerMode(decision *OpenDecision, stored string) bool {
	verdict := &decision.Verdict
	verdict.Mode = SpawnModeInteractive
	if verdict.Kind != OpenKindGoal && verdict.Kind != OpenKindTopic {
		return true
	}
	if stored == SpawnModeHeadless {
		return refuseOpen(decision, OpenReasonManagerModeHeadless,
			fmt.Sprintf(
				"%s page %q declares mode: headless, but a manager opens as a tab (role-mode matrix Rule 2)",
				verdict.Kind, verdict.Name,
			))
	}
	return true
}

// unportedOpenFields implements § Decision order item 4.
//
// OperatorNamed is read for every kind: a goal or topic manager's cap check
// reads it too. Shipping is a task-only fact.
func unportedOpenFields(decision *OpenDecision, facts OpenRowFacts) bool {
	verdict := &decision.Verdict
	decision.OperatorNamed = operatorNamed(facts.Page.Fields)
	if verdict.Kind != OpenKindTask {
		return true
	}
	if strings.TrimSpace(facts.Page.Fields["goal_loop"]) == "true" {
		return refuseOpen(decision, OpenReasonGoalLoopUnsupported,
			fmt.Sprintf("task %q carries goal_loop: true, which the open endpoint does not port",
				verdict.Name))
	}
	target := strings.TrimSpace(facts.Page.Fields["target"])
	if target != "" && target != "local" {
		return refuseOpen(decision, OpenReasonTargetUnsupported,
			fmt.Sprintf("task %q targets %q; the open endpoint opens local rows only",
				verdict.Name, target))
	}
	decision.Shipping = strings.TrimSpace(facts.Page.Fields["shipping"]) == "true"
	return true
}

// operatorNamed is OperatorFlagged for a page read as text fields: the strict
// YAML-boolean spellings, and the provenance rule OperatorFlagged applies.
func operatorNamed(fields map[string]string) bool {
	setBy := strings.Trim(strings.TrimSpace(fields["flag_set_by"]), `'"`)
	return OperatorFlagged(openFlagTruthy[strings.TrimSpace(fields["flag"])], setBy)
}

// decideOpenSession implements § Decision order item 5.
func decideOpenSession(decision *OpenDecision, facts OpenRowFacts) bool {
	recorded := strings.TrimSpace(facts.Page.Fields["claude_session_id"])
	if recorded != "" && !uuidPattern.MatchString(recorded) {
		return refuseOpen(decision, OpenReasonTruncatedID,
			fmt.Sprintf("recorded claude_session_id %q is not a full 36-character UUID", recorded))
	}
	if facts.LiveErr != nil {
		return refuseOpen(decision, OpenReasonLivenessUnreadable,
			fmt.Sprintf("session registry unreadable: %v", facts.LiveErr))
	}
	return true
}

// decideOpenBranch implements § Decision order item 6, then chooses the path.
func decideOpenBranch(decision *OpenDecision, facts OpenRowFacts) {
	verdict := &decision.Verdict
	recorded := strings.TrimSpace(facts.Page.Fields["claude_session_id"])
	switch {
	case recorded != "":
		decideRecordedBranch(decision, facts, recorded)
	case verdict.Kind == OpenKindGoal || verdict.Kind == OpenKindTopic:
		decideManagerBranch(decision, facts)
	default:
		verdict.Branch = OpenBranchCreate
	}
	routingRole := verdict.Role
	if decision.EffectiveRole != "" {
		routingRole = decision.EffectiveRole
	}
	verdict.Path = openPathFor(routingRole, verdict.Branch)
}

// decideRecordedBranch picks jump, live or resume from the recorded id.
//
// PaneFor is consulted only for a human or manager row: an agent never gets a
// tab, so its pane is not a fact this decision has any use for.
func decideRecordedBranch(decision *OpenDecision, facts OpenRowFacts, recorded string) {
	verdict := &decision.Verdict
	entry, found := liveEntryBySession(facts.Live, recorded)
	if !found {
		if facts.TranscriptExists != nil && !facts.TranscriptExists(recorded) {
			decideStaleBranch(decision, facts, recorded)
			return
		}
		verdict.Branch = OpenBranchResume
		verdict.SessionID = recorded
		decision.Resume = recorded
		return
	}
	verdict.SessionID = recorded
	pane := ""
	if verdict.Role == RoleHuman || verdict.Role == RoleManager {
		pane = paneForPID(facts.PaneFor, entry.PID)
	}
	if pane != "" {
		verdict.Branch = OpenBranchJump
		verdict.PaneID = pane
		return
	}
	if (verdict.Role == RoleHuman || verdict.Role == RoleManager) && entry.Kind == "bg" {
		// ⚠️ A Claude Code background (`bg`) session holds a pty from the harness's
		// bg-pty-host, not a WezTerm pane, so the sweep gate's pane wake can never
		// reach it. Refused rather than reported live: a manager left live with no
		// pane silently loses its only wake source.
		refuseOpen(decision, OpenReasonBackgroundSession, fmt.Sprintf(
			"session %s is a Claude Code background (bg) session — it has no WezTerm pane, so the sweep gate cannot wake it",
			entry.SessionID))
		return
	}
	verdict.Branch = OpenBranchLive
}

// decideStaleBranch handles a recorded id that is not live and has no transcript
// on this machine.
//
// Such an id can never resume here: `claude --resume` exits at once with "No
// conversation found with session ID" (measured 2026-12-31: goal 51fda443 stayed
// manager-less through five opens). The row is treated as never-opened and
// created fresh; the page bind replaces the stale id with the new session's, so
// the next open sees the live one.
//
// A missing transcript also means the session ran somewhere else, so the guard
// runs first: a colleague's page or a running cluster job is refused.
func decideStaleBranch(decision *OpenDecision, facts OpenRowFacts, recorded string) {
	verdict := &decision.Verdict
	// A goal or topic may already have a live manager answering to its manager
	// name while its page still carries a stale recorded id (the page bind failed
	// or was skipped when that manager opened): jump to it rather than creating a
	// duplicate.
	if verdict.Kind == OpenKindGoal || verdict.Kind == OpenKindTopic {
		if _, found := liveEntryByManagerName(facts.Live, verdict.Name, verdict.Kind); found {
			decideManagerBranch(decision, facts)
			return
		}
	}
	if !allowForeignWork(decision, facts) {
		return
	}
	verdict.Branch = OpenBranchCreate
	decision.StaleSessionID = recorded
}

// allowForeignWork refuses a row whose recorded session belongs to someone else
// or to a cluster job that still runs, and reports whether the open may go on.
//
// A running job is refused without an override: two sessions on one task is never
// what a takeover means, and the job ends on its own. A foreign assignee can be
// taken over only by a forced open whose card the operator answered. A failed
// read refuses too: the guard fails closed.
func allowForeignWork(decision *OpenDecision, facts OpenRowFacts) bool {
	if facts.ForeignWork == nil {
		return true
	}
	name := facts.Row.Name
	work, err := facts.ForeignWork()
	if err != nil {
		return refuseOpen(decision, OpenReasonOwnerUnreadable, fmt.Sprintf(
			"its session ran on another machine, and reading who %q belongs to failed: %v", name, err))
	}
	if work.CurrentJob != "" {
		return refuseOpen(decision, OpenReasonJobRunning, fmt.Sprintf(
			"cluster job %s is still working on %q (session created on %s)",
			work.CurrentJob, name, sessionOrigin(work.SessionHost)))
	}
	decision.StaleSessionHost = work.SessionHost
	if !work.assignedElsewhere() {
		return true
	}
	if facts.Row.Force && facts.TakeoverApproved != nil && facts.TakeoverApproved() {
		decision.TakeoverFrom = work.Assignee
		return true
	}
	return refuseOpen(decision, OpenReasonForeignAssignee, fmt.Sprintf(
		"%q is assigned to %s and its session was created on %s — taking it over "+
			"needs the operator's answer on an attention card",
		name, work.Assignee, sessionOrigin(work.SessionHost)))
}

// decideManagerBranch handles a goal or topic with no recorded id: a live
// entry named after this subject is the manager already running for this row.
func decideManagerBranch(decision *OpenDecision, facts OpenRowFacts) {
	verdict := &decision.Verdict
	entry, found := liveEntryByManagerName(facts.Live, verdict.Name, verdict.Kind)
	if !found {
		verdict.Branch = OpenBranchCreate
		return
	}
	verdict.SessionID = entry.SessionID
	if pane := paneForPID(facts.PaneFor, entry.PID); pane != "" {
		verdict.Branch = OpenBranchJump
		verdict.PaneID = pane
		return
	}
	if entry.Kind == "bg" {
		refuseOpen(decision, OpenReasonBackgroundSession, fmt.Sprintf(
			"session %s is a Claude Code background (bg) session — it has no WezTerm pane, so the sweep gate cannot wake it",
			entry.SessionID))
		return
	}
	verdict.Branch = OpenBranchLive
}

// liveEntryByManagerName returns the live entry for the manager of subject at
// kind, trying every name form a live manager may carry: the tier-qualified
// name first, then the legacy bare `<Subject> Manager` a manager opened before
// the rename still answers to. A lookup that knew only the new form would open
// a second manager for the same subject.
func liveEntryByManagerName(
	live []OpenLiveEntry,
	subject string,
	kind string,
) (OpenLiveEntry, bool) {
	for _, candidate := range ManagerNameCandidates(subject, kind) {
		if entry, found := liveEntryByName(live, candidate); found {
			return entry, true
		}
	}
	return OpenLiveEntry{}, false
}

// liveEntryBySession returns the live entry for a recorded session id.
func liveEntryBySession(live []OpenLiveEntry, sessionID string) (OpenLiveEntry, bool) {
	for _, entry := range live {
		if entry.SessionID == sessionID {
			return entry, true
		}
	}
	return OpenLiveEntry{}, false
}

// liveEntryByName returns the live entry whose tab title matches, ignoring
// case and surrounding whitespace.
func liveEntryByName(live []OpenLiveEntry, name string) (OpenLiveEntry, bool) {
	for _, entry := range live {
		if strings.EqualFold(strings.TrimSpace(entry.Name), name) {
			return entry, true
		}
	}
	return OpenLiveEntry{}, false
}

// paneForPID asks the caller's pane lookup, treating a nil lookup as no pane.
func paneForPID(paneFor func(int) string, pid int) string {
	if paneFor == nil {
		return ""
	}
	return paneFor(pid)
}

// openPathFor is the ONLY place the path is chosen. Routing follows the
// resolved role, never the stored mode (role-mode matrix Rule 2).
func openPathFor(role, branch string) string {
	switch branch {
	case OpenBranchResume, OpenBranchCreate:
		switch role {
		case RoleAgent:
			return OpenPathHeadless
		case RoleHuman, RoleManager:
			return OpenPathTab
		}
	}
	return OpenPathNone
}

// refuseOpen records a refusal and clears the write-back hints.
func refuseOpen(decision *OpenDecision, reason, message string) bool {
	decision.Verdict.refuse(OpenRefusal{Reason: reason, Message: message})
	decision.WriteRole = ""
	decision.WriteMode = ""
	return false
}

// ResolveOpenWindow resolves the window a tab row opens in, per the window half
// of § Decision order item 7.
//
// It is pure. A missing or broken map, a missing key or window id refuses and
// names the key; a window equal to Hold's refuses. It never substitutes another
// key or window (spec Non-goals: no fallback window).
func ResolveOpenWindow(
	role string,
	kind string,
	vault string,
	entries map[string]RoleMapEntry,
	readErr error,
) (OpenWindow, *OpenRefusal) {
	key, ok := rolePurposes[role]
	if !ok {
		return OpenWindow{}, newOpenRefusal(OpenReasonSpawnRefused, agentTabRefusal)
	}
	if readErr != nil {
		return OpenWindow{}, newOpenRefusal(
			OpenReasonRoleMapKeyMissing,
			fmt.Sprintf("role map unreadable, so key %q cannot be resolved: %v", key, readErr),
		)
	}
	entry, ok := entries[key]
	if !ok {
		return OpenWindow{}, newOpenRefusal(
			OpenReasonRoleMapKeyMissing,
			fmt.Sprintf("role map has no %q key", key),
		)
	}
	if entry.WindowID == nil {
		return OpenWindow{}, newOpenRefusal(
			OpenReasonRoleMapKeyMissing,
			fmt.Sprintf("role map key %q has no window_id", key),
		)
	}
	if hold, ok := entries[OpenWindowKeyHold]; ok &&
		hold.WindowID != nil && *hold.WindowID == *entry.WindowID {
		return OpenWindow{}, newOpenRefusal(
			OpenReasonHoldWindow,
			fmt.Sprintf(
				"role map key %q names window %d, which is Hold.window_id — nothing opens in Hold",
				key, *entry.WindowID,
			),
		)
	}
	return OpenWindow{Key: key, ID: *entry.WindowID, Chip: openWindowChip(role, kind, key, entry, vault)}, nil
}

// openWindowChip returns the `/color` argument for a resolved tab.
//
// A manager's chip follows its kind — topic managers are pink, goal and every
// other manager stay orange (ManagerChip); the Managers entry's own chip is not
// read. A human takes the vault family's chip through ChipForRole, falling back
// to the Direct entry's chip.
func openWindowChip(role, kind, key string, entry RoleMapEntry, vault string) string {
	if role != RoleHuman {
		return ManagerChip(kind)
	}
	entryChip := ""
	if entry.Chip != nil {
		entryChip = *entry.Chip
	}
	return ChipForRole(&RoleResolution{Role: RoleHuman, Purpose: key, Chip: entryChip}, vault)
}

// newOpenRefusal builds a refusal carrying the reason's remedy.
func newOpenRefusal(reason, message string) *OpenRefusal {
	return &OpenRefusal{Reason: reason, Message: message, Remedy: openRemedies[reason]}
}

// FormatOpenLogLine renders the one log line § Verdict prescribes.
//
// Empty Role, Mode, Branch or Path render as `-`; a nil WindowID renders
// `none`; an empty Reason renders `-`. One line, no trailing newline.
func FormatOpenLogLine(verdict OpenVerdict) string {
	window := "none"
	if verdict.WindowID != nil {
		window = strconv.Itoa(*verdict.WindowID)
	}
	line := fmt.Sprintf(
		"open: row=%s/%s/%s role=%s mode=%s branch=%s path=%s window=%s reason=%s "+
			"caller=%s force=%t park=%s",
		verdict.Vault,
		verdict.Kind,
		verdict.Name,
		dashIfEmpty(verdict.Role),
		dashIfEmpty(verdict.Mode),
		dashIfEmpty(verdict.Branch),
		dashIfEmpty(verdict.Path),
		window,
		dashIfEmpty(verdict.Reason),
		dashIfEmpty(verdict.Caller),
		verdict.Force,
		dashIfEmpty(verdict.Park),
	)
	// `bind=<action>:<sid>` is the endpoint's own record of the page write it
	// performed, and it NAMES the session. Without it a tick-driven open leaves no
	// artifact a reader can check, so a criterion requiring the endpoint's bind
	// could only be satisfied by a hand-run POST /api/1.0/open — never by the tick
	// whose behaviour it is meant to certify.
	if verdict.Bind != nil {
		line += fmt.Sprintf(
			" bind=%s:%s",
			dashIfEmpty(verdict.Bind.Action),
			dashIfEmpty(verdict.Bind.SessionID),
		)
	}
	return line
}

// dashIfEmpty renders an undecided field as the log line's placeholder.
func dashIfEmpty(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
