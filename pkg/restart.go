// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
)

// ToolRestartSession is the roster face's restart verb.
//
// It replaces `scripts/restart-worker.py`: kill one session's pid and resume the
// same session id, in the mode it had or in the one the caller names. It lives
// here rather than in the plugin because the ledger write, the caps and the
// guards are the wrapper's, and a shell path that writes none of them cannot be
// counted.
const ToolRestartSession ToolName = "restart_session"

// The values `mode` accepts on restart_session.
const (
	// RestartModeCarried keeps the session's recorded mode (the default).
	RestartModeCarried = "carried"
	// RestartModeHeadless resumes the session as a headless child.
	RestartModeHeadless = "headless"
	// RestartModeInteractive resumes the session as a tab.
	RestartModeInteractive = "interactive"
)

// Restart refusal tokens, ported from `scripts/restart-worker.py`.
//
// Each is the first word of the refusal's message, so a caller can branch on it
// without parsing prose. `headless-target` is deliberately absent: this verb
// restarts a headless session, which is the capability the old refusal stood in
// for.
const (
	RestartRefusalUnknownSessionID = "unknown-session-id"
	RestartRefusalAmbiguousPID     = "ambiguous-pid"
	RestartRefusalBusyTarget       = "busy-target"
	RestartRefusalHeldSession      = "held-session"
	RestartRefusalRoleUndetermined = "role-undetermined"
	RestartRefusalKillNotConfirmed = "kill-not-confirmed"
	// RestartRefusalOverrideNotPermitted refuses a mode override from a caller
	// that is neither the operator's own route nor a manager/human session.
	RestartRefusalOverrideNotPermitted = "override-not-permitted"
	// RestartRefusalNotAbsent refuses an absent resume of a session the registry
	// still names — it has a process, so the live path applies.
	RestartRefusalNotAbsent = "not-absent"
	// RestartRefusalNoTaskAnchor refuses a resume whose opening turn had to be
	// composed from the session's own task, and no task claims it. An unanchored
	// resume spends a spawn slot to produce a session that drives nothing, so
	// refusing is the safe direction — and the token names WHY, which the generic
	// promptless refusal cannot.
	RestartRefusalNoTaskAnchor = "no-task-anchor"
	// RestartRefusalTaskHandedOff refuses a resume whose session's task has moved
	// to a successor: restarting would put a second worker on a row this session
	// no longer owns.
	RestartRefusalTaskHandedOff = "task-handed-off"
	// RestartRefusalLauncherUnresolved refuses a manager whose launcher cannot be
	// resolved, before the kill, so it never comes back on another model.
	RestartRefusalLauncherUnresolved = "launcher-unresolved"
)

// The two mode_source values a restart row carries, so a reader can tell a mode
// the session already had from one the operator overrode.
const (
	RestartModeSourceCarried  = "carried"
	RestartModeSourceOverride = "override"
)

// restartKillTimeout bounds the wait for a SIGTERMed pid to disappear.
const restartKillTimeout = 10 * time.Second

// restartSessionArgs is every argument restart_session accepts.
type restartSessionArgs struct {
	SessionID string `json:"session_id"`
	// Mode is carried (default), headless or interactive. headless/interactive
	// OVERRIDE Rule 2 deliberately: an explicit operator restart may pull a
	// headless worker into a tab, or the reverse, and the ledger records the
	// override so the census stays honest about it.
	Mode   string `json:"mode"`
	Prompt string `json:"prompt"`
	Reason string `json:"reason"`
	// AllowBusyLapse lifts busy-target for the one caller that resumes a session
	// mid-turn by design. It lifts nothing else.
	AllowBusyLapse bool `json:"allow_busy_lapse"`
	// OperatorNamed is the caller's assertion that the operator named this task by
	// hand — the exemption that lets a restart open between the soft and hard caps.
	OperatorNamed bool `json:"operator_named"`
	// Absent resumes a session that has NO live process: no registry entry, no pid
	// to kill. The ledger row supplies its role, cwd and label. This is the
	// fleet-keeper's `--absent` path, which the kill+resume verb cannot otherwise
	// serve. ⚠️ It is verified against the registry: a session the registry still
	// names is refused `not-absent`, so the flag cannot bypass busy-target or the
	// hold.
	Absent bool `json:"absent"`
}

// restartSession restarts one existing session id.
//
// The order is the Python script's: resolve the target, run every refusal before
// the first side effect, kill, then resume. The resume itself goes through
// startHeadless (which files the ledger row, enforces the caps and writes
// resumed_from) or the tab spawner (which files its own row), so neither a
// second kill mechanism nor a second ledger writer exists here.
func (s *RosterToolServer) restartSession(
	ctx context.Context,
	args json.RawMessage,
	callerSessionID string,
) (string, error) {
	var body restartSessionArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	sessionID := strings.TrimSpace(body.SessionID)
	if sessionID == "" {
		return "", errors.Errorf(ctx, "session_id is required")
	}
	if !body.Absent && s.Registry == nil {
		return "", errors.Errorf(ctx, "restart_session is not wired: this daemon has no session registry")
	}
	plan, err := s.restartPlanFor(ctx, body, sessionID, callerSessionID)
	if err != nil {
		return "", err
	}
	if plan.launcher, plan.launcherSource, err = s.restartLauncher(ctx, plan, sessionID); err != nil {
		return "", err
	}
	// Every resume precondition runs BEFORE the kill: a refused resume must never
	// leave the target dead. The headless preflight also reserves the start slot,
	// and startHeadless skips its own run because PreflightDone is set.
	reservation, err := s.restartPreflight(ctx, body, plan, sessionID, callerSessionID)
	if err != nil {
		return "", err
	}
	// An absent session has no process to kill; every other target is killed here.
	// A dtach-wrapped target's socket is resolved BEFORE the kill — the pid's
	// parent chain is gone once claude exits — and the resume waits for the
	// socket to disappear: a surviving socket makes `cc-sessions --attach` attach
	// the new tab to the dying session instead of starting a fresh one.
	if !body.Absent {
		dtachSocket := ""
		if socket, sockErr := DtachSocketForPID(ctx, plan.entry.PID); sockErr == nil {
			dtachSocket = socket
		}
		if err := s.killRestartTarget(ctx, plan.entry.PID); err != nil {
			releaseReservation(s.Caps, reservation)
			return "", err
		}
		if dtachSocket != "" {
			if err := s.waitDtachSocketGone(ctx, dtachSocket, restartKillTimeout); err != nil {
				releaseReservation(s.Caps, reservation)
				return "", err
			}
		}
	}
	// Bound only AFTER the kill: before it the target is still live, so the census
	// would drop the reservation immediately and leave the restart unprotected.
	// From here until the resumed session is live, the reservation is what counts it.
	bindReservation(s.Caps, reservation, sessionID)
	// A resume that fails leaves a reservation bound to a session that will never be
	// live, so it would hold a cap slot for the whole window. Release it here.
	if plan.mode == SpawnModeInteractive {
		out, err := s.resumeTabRestart(ctx, body, sessionID, plan, callerSessionID)
		if err != nil {
			releaseReservation(s.Caps, reservation)
			return "", err
		}
		return out, nil
	}
	out, err := s.resumeHeadlessRestart(ctx, body, sessionID, plan, callerSessionID)
	if err != nil {
		releaseReservation(s.Caps, reservation)
		return "", err
	}
	return out, nil
}

// restartLauncher resolves the launcher the resumed session runs from the page
// that claims it, so a restart keeps the model an open would have chosen.
//
// A manager whose launcher cannot be resolved is refused while it is still alive:
// falling back to the worker chain is what put a `manager_launcher:` manager on
// the vault's worker model (2026-12-21). A worker keeps that chain — it is its own
// default — and the returned source says why the page did not decide.
func (s *RosterToolServer) restartLauncher(
	ctx context.Context,
	plan restartPlan,
	sessionID string,
) (string, string, error) {
	if s.ResumeLauncher == nil {
		return "", "", nil
	}
	launcher, source, err := s.ResumeLauncher(ctx, sessionID, plan.cwd, plan.role)
	runnable := ResolveLauncherPath
	if plan.mode == SpawnModeHeadless {
		runnable = ExecLauncherPath
	}
	if err == nil && runnable(launcher) == "" {
		err = errors.Errorf(ctx, "launcher %s (%s) cannot be executed for a %s session", launcher, source, plan.mode)
	}
	if err == nil {
		return launcher, source, nil
	}
	if plan.role == RoleManager {
		return "", "", restartRefusal(
			ctx, RestartRefusalLauncherUnresolved, sessionID,
			"the launcher this manager's page names could not be resolved: "+err.Error(),
		)
	}
	return "", "worker chain, the page did not decide: " + err.Error(), nil
}

// restartPlan is everything the refusals resolved, before any side effect.
type restartPlan struct {
	entry      RegistryEntry
	row        *LedgerRow
	role       string
	label      string
	cwd        string
	mode       string
	modeSource string
	prompt     string
	// launcher is the script the resumed session runs and launcherSource the rule
	// that chose it. An empty launcher leaves the vault's worker chain to decide,
	// and launcherSource then says why.
	launcher       string
	launcherSource string
	// promptRefusal is the token explaining WHY the opening turn could not be
	// composed, empty when it could. It is consulted only where the prompt is
	// REQUIRED: an interactive resume may legitimately carry no opening turn, so
	// an unanchored one is refused only when its mode demands the turn.
	promptRefusal string
}

// planRestart runs every refusal before the first side effect and returns the
// resolved target.
func (s *RosterToolServer) planRestart(
	ctx context.Context,
	body restartSessionArgs,
	sessionID string,
	callerSessionID string,
) (restartPlan, error) {
	entries, err := freshEntries(ctx, s.Registry)
	if err != nil {
		return restartPlan{}, errors.Wrapf(ctx, err, "read the session registry failed")
	}
	entry, refusal := ResolveRestartTarget(sessionID, entries)
	if refusal != "" {
		return restartPlan{}, restartRefusal(
			ctx, refusal, sessionID, "the session registry does not resolve the id",
		)
	}
	if entry.Status != "idle" && !body.AllowBusyLapse {
		return restartPlan{}, restartRefusal(
			ctx, RestartRefusalBusyTarget, sessionID,
			"the target is mid-turn (status "+entry.Status+"); a mid-turn kill loses the in-flight work",
		)
	}
	if refusal, holdErr := s.restartHoldRefusal(ctx, sessionID); holdErr != nil {
		return restartPlan{}, holdErr
	} else if refusal != "" {
		return restartPlan{}, restartRefusal(
			ctx, refusal, sessionID, "the session is held, and only the operator releases a hold",
		)
	}
	row, err := s.restartLedgerRow(ctx, sessionID)
	if err != nil {
		return restartPlan{}, err
	}
	role, label, cwd := restartRowFields(entry, row)
	if row == nil {
		return restartPlan{}, restartRefusal(
			ctx, RestartRefusalRoleUndetermined, sessionID,
			"no spawn-ledger row could be read, so the session's role is unknown; fail closed "+
				"rather than guess worker or manager",
		)
	}
	// ⚠️ An EMPTY role is the spawn default — an ordinary worker — so it defaults to
	// agent. Only the ledger's own record is consulted; a caller-named role would let
	// an agent mint a manager, which is the defect the absent path already refuses.
	if role == "" {
		role = RoleAgent
	}
	mode, modeSource, err := resolveRestartMode(ctx, body.Mode, restartRowMode(row), role)
	if err != nil {
		return restartPlan{}, err
	}
	// A mode OVERRIDE is an operator act. The MCP face is reachable by any local
	// session, so the override is gated on the CALLER: the operator's own route
	// (no session header) or a manager/human session. A carried restart keeps the
	// recorded mode and needs no gate — it cannot change what the session is.
	if modeSource == RestartModeSourceOverride && !s.callerMayOverride(ctx, callerSessionID) {
		return restartPlan{}, restartRefusal(
			ctx, RestartRefusalOverrideNotPermitted, sessionID,
			"a mode override is an operator act: the caller is neither the operator's route "+
				"nor a manager/human session",
		)
	}
	// No stale-load-path refusal here. It refused a freshly-started session — the
	// session's start is newer than every load-path candidate, so "nothing would load
	// differently" — which blocked the operator or manager from restarting a session
	// that had just started without first touching the launcher (2026-12-20). A
	// restart is also a recovery and a reload of runtime state, not only a way to pick
	// up newer code, so the load-path comparison no longer refuses a restart.
	plan := restartPlan{
		entry: entry, row: row, role: role, label: label, cwd: cwd,
		mode: mode, modeSource: modeSource,
	}
	plan.prompt, plan.promptRefusal = s.restartPrompt(ctx, body, plan)
	if mode == SpawnModeHeadless && plan.prompt == "" {
		if plan.promptRefusal != "" {
			return restartPlan{}, restartRefusal(
				ctx, plan.promptRefusal, sessionID, restartPromptRefusalDetail(plan.promptRefusal),
			)
		}
		return restartPlan{}, errors.Errorf(
			ctx,
			"restart_session of a headless session requires `prompt` — a headless resume carries no "+
				"opening turn, so the child would close one empty turn and be reaped without doing any work",
		)
	}
	return plan, nil
}

// restartPlanFor dispatches to the live or the absent planner.
func (s *RosterToolServer) restartPlanFor(
	ctx context.Context,
	body restartSessionArgs,
	sessionID string,
	callerSessionID string,
) (restartPlan, error) {
	if body.Absent {
		return s.planAbsentRestart(ctx, body, sessionID, callerSessionID)
	}
	return s.planRestart(ctx, body, sessionID, callerSessionID)
}

// planAbsentRestart plans a resume of a session with NO live process.
//
// There is no registry entry and no pid: the spawn ledger's row supplies the
// role, cwd and label, and the caller supplies the opening turn. This is the
// fleet-keeper's `--absent` path, which the kill+resume verb cannot serve.
func (s *RosterToolServer) planAbsentRestart(
	ctx context.Context,
	body restartSessionArgs,
	sessionID string,
	callerSessionID string,
) (restartPlan, error) {
	// ⚠️ Absence is VERIFIED, never trusted: a session the registry still names has
	// a process, so the absent path would bypass busy-target and the kill-confirmation.
	// The registry is the same authority the live path uses. The hold is NOT implied by
	// absence — a held session can have exited and left no registry entry — so it is
	// checked separately below rather than assumed.
	if s.Registry != nil {
		entries, err := freshEntries(ctx, s.Registry)
		if err != nil {
			return restartPlan{}, errors.Wrapf(ctx, err, "read the session registry failed")
		}
		for _, entry := range entries {
			if entry.SessionID == sessionID {
				return restartPlan{}, restartRefusal(
					ctx, RestartRefusalNotAbsent, sessionID,
					"the registry still names the session, so it is not absent — use a live "+
						"restart, which kills the pid and checks busy/hold first",
				)
			}
		}
	}
	// ⚠️ The hold applies to THIS path too: absence proves there is no live process,
	// not that the session is unheld. A held session that has exited leaves no registry
	// entry, so without this check `absent: true` would resume exactly the session the
	// operator's hold exists to keep down — the one bypass this path must not offer.
	if refusal, holdErr := s.restartHoldRefusal(ctx, sessionID); holdErr != nil {
		return restartPlan{}, holdErr
	} else if refusal != "" {
		return restartPlan{}, restartRefusal(
			ctx, refusal, sessionID, "the session is held, and only the operator releases a hold",
		)
	}
	row, err := s.restartLedgerRow(ctx, sessionID)
	if err != nil {
		return restartPlan{}, err
	}
	if row == nil {
		return restartPlan{}, restartRefusal(
			ctx, RestartRefusalUnknownSessionID, sessionID,
			"absent resume: the spawn ledger holds no row for the session, so its cwd and role "+
				"cannot be resolved",
		)
	}
	// The role is the LEDGER's, never the caller's: a caller-named role would let an
	// agent session mint a manager by asking for one.
	role := strings.TrimSpace(row.Role)
	// An empty role is the spawn default — an ordinary worker, never a caller's word.
	if role == "" {
		role = RoleAgent
	}
	cwd := strings.TrimSpace(row.Cwd)
	if cwd == "" {
		return restartPlan{}, errors.Errorf(
			ctx, "absent resume of %s: its ledger row carries no cwd, so the child has no working directory", sessionID,
		)
	}
	mode, modeSource, err := resolveRestartMode(ctx, body.Mode, strings.TrimSpace(row.Mode), role)
	if err != nil {
		return restartPlan{}, err
	}
	if modeSource == RestartModeSourceOverride && !s.callerMayOverride(ctx, callerSessionID) {
		return restartPlan{}, restartRefusal(
			ctx, RestartRefusalOverrideNotPermitted, sessionID,
			"a mode override is an operator act: the caller is neither the operator's route "+
				"nor a manager/human session",
		)
	}
	plan := restartPlan{
		row: row, role: role, label: strings.TrimSpace(row.Label), cwd: cwd,
		mode: mode, modeSource: modeSource,
	}
	plan.prompt, plan.promptRefusal = s.restartPrompt(ctx, body, plan)
	if plan.prompt == "" {
		if plan.promptRefusal != "" {
			return restartPlan{}, restartRefusal(
				ctx, plan.promptRefusal, sessionID, restartPromptRefusalDetail(plan.promptRefusal),
			)
		}
		return restartPlan{}, errors.Errorf(
			ctx,
			"absent resume of %s requires `prompt` — a resumed child carries no opening turn, so it "+
				"would close one empty turn and be reaped without doing any work",
			sessionID,
		)
	}
	return plan, nil
}

// restartPrompt returns the opening turn a resumed session works, plus the token
// explaining why it could not be composed when it could not.
//
// The caller's prompt wins. Otherwise an agent session's own task supplies the
// work-on command — the wrapper can resolve it by session id, which is the join
// the caller would otherwise have to perform. A manager's prompt names its
// subject, which only the caller can resolve, so an empty caller prompt on a
// manager returns no token and is refused by the headless check rather than
// guessed.
//
// ⚠️ A refusal here is not a guess suppressed — it is the composition failing
// closed. `no-task-anchor` and `task-handed-off` are the two ways an agent's task
// join comes back empty for a reason that matters: nothing claims the session, or
// a successor does. Both were caller-side refusals while the prompt was a caller
// input; the composition moved into this verb, so the refusals moved with it.
func (s *RosterToolServer) restartPrompt(
	ctx context.Context,
	body restartSessionArgs,
	plan restartPlan,
) (string, string) {
	if strings.TrimSpace(body.Prompt) != "" {
		return body.Prompt, ""
	}
	if plan.role != RoleAgent || s.Vaults == nil {
		return "", ""
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		// An unreadable vault list is "could not be resolved", never "resolves to
		// nothing": the safe direction is to withhold the resume, not to invent an
		// unanchored one.
		return "", RestartRefusalNoTaskAnchor
	}
	ref, err := TaskBySessionIDWithIndex(ctx, s.VaultAPI, vaults, s.TaskIndex, body.SessionID)
	if err != nil {
		// An unreadable index is "could not be resolved", never "resolves to
		// nothing": the safe direction is to withhold the resume, not to invent an
		// unanchored one.
		return "", RestartRefusalNoTaskAnchor
	}
	if ref != nil && strings.TrimSpace(ref.Title) != "" {
		return `/vault-cli:work-on-task "` + ref.Title + `"`, ""
	}
	handedOff, err := TaskHandedOffBySessionID(ctx, s.VaultAPI, vaults, body.SessionID)
	if err != nil {
		return "", RestartRefusalNoTaskAnchor
	}
	if handedOff {
		return "", RestartRefusalTaskHandedOff
	}
	return "", RestartRefusalNoTaskAnchor
}

// restartPromptRefusalDetail is the prose a prompt-composition refusal carries.
//
// It names the consequence rather than restating the token: both refusals exist
// because the alternative is a live session driving nothing, or two sessions
// driving one row.
func restartPromptRefusalDetail(token string) string {
	switch token {
	case RestartRefusalTaskHandedOff:
		return "the session's task has been handed to a successor, so a resumed session would be a " +
			"second worker on a row it no longer owns; the opening turn cannot be composed from it"
	case RestartRefusalNoTaskAnchor:
		return "no task claims this session (absent or unreadable), so a resumed session could not be " +
			"bound to its own work; refusing rather than starting an unanchored worker"
	default:
		return "the opening turn could not be composed from the session's own task"
	}
}

// restartPreflight runs every resume precondition BEFORE the kill, so a refused
// resume leaves the target alive.
func (s *RosterToolServer) restartPreflight(
	ctx context.Context,
	body restartSessionArgs,
	plan restartPlan,
	sessionID string,
	callerSessionID string,
) (string, error) {
	if plan.mode == SpawnModeInteractive {
		if s.Spawner == nil {
			return "", errors.Errorf(ctx, "restart_session cannot resume interactive: this daemon has no tab spawner")
		}
		reservation, err := s.enforceCaps(ctx, spawnAgentArgs{
			OperatorNamed: body.OperatorNamed,
			// The target is still live at preflight and about to be killed and
			// replaced by the resumed session: it must not occupy the last slot
			// against itself (cap 10/10 with the target counted refused the restart).
			ExcludeFromCensus: sessionID,
		}, SpawnModeInteractive)
		if err != nil {
			return "", err
		}
		// ⚠️ NOT released here. `RosterToolServer.Spawner` is a `tabSpawner`, which
		// runs no caps guard of its own, so releasing this reservation leaves the
		// interactive restart window completely uncounted. The caller binds it after
		// the kill, exactly as it does for the headless branch.
		if err := s.refuseUnresolvableTabTarget(ctx, plan.cwd); err != nil {
			releaseReservation(s.Caps, reservation)
			return "", err
		}
		// The spawner's own refusals, asked of the spawner with the exact request the
		// resume will send. Re-deriving them here is what let a Rule 2 refusal the
		// override did not reach fire only after the kill (2026-12-27).
		if err := s.Spawner.Preflight(ctx, restartTabRequest(sessionID, plan, callerSessionID)); err != nil {
			releaseReservation(s.Caps, reservation)
			return "", errors.Wrapf(ctx, err, "resume tab refused before the kill")
		}
		return reservation, nil
	}
	reservation, err := s.headlessPreflight(ctx, spawnAgentArgs{
		Resume:             sessionID,
		Cwd:                plan.cwd,
		Label:              plan.label,
		Role:               plan.role,
		Prompt:             plan.prompt,
		OperatorNamed:      body.OperatorNamed,
		AllowRule2Override: true,
		ExcludeFromCensus:  sessionID,
	}, callerSessionID, false)
	if err != nil {
		return "", err
	}
	// ⚠️ NOT bound here. Binding before the kill binds to a session that is still
	// LIVE, so the census drops the reservation on its very next pass and the
	// restart window is unprotected. The caller binds it after the kill.
	return reservation, nil
}

// refuseUnresolvableTabTarget resolves the vault a tab restart would open in, so
// an unresolvable target refuses before the kill rather than after it.
func (s *RosterToolServer) refuseUnresolvableTabTarget(ctx context.Context, cwd string) error {
	if s.Vaults == nil {
		return nil
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return errors.Wrapf(ctx, err, "read the vault list failed")
	}
	serverCwd, _ := os.Getwd()
	if _, err := ResolveWorkerTarget(ctx, vaults, cwd, "", serverCwd); err != nil {
		return err
	}
	return nil
}

// callerMayOverride reports whether the caller may cross Rule 2 with a mode flag:
// the operator's own route (empty caller), or a manager/human session. An unknown
// caller, or an agent session, may not.
func (s *RosterToolServer) callerMayOverride(ctx context.Context, callerSessionID string) bool {
	if strings.TrimSpace(callerSessionID) == "" {
		return true
	}
	row, err := s.restartLedgerRow(ctx, callerSessionID)
	if err != nil || row == nil {
		return false
	}
	role := strings.TrimSpace(row.Role)
	return role == RoleManager || role == "human"
}

// restartRowFields reads the role, label and cwd a restart targets, preferring
// the live registry entry's cwd over the spawn-ledger row's.
//
// The ledger row records the cwd the session was SPAWNED in, which goes stale
// when that directory moves (the 2026-12-22 Documents move left every pre-move
// row naming an old root); the live registry entry records the session's
// current cwd, and that is what the launcher must resolve against. The ledger
// cwd is the fallback only when the registry entry carries none.
func restartRowFields(entry RegistryEntry, row *LedgerRow) (string, string, string) {
	role, label := "", ""
	cwd := strings.TrimSpace(entry.Cwd)
	if row == nil {
		return role, label, cwd
	}
	role = strings.TrimSpace(row.Role)
	label = strings.TrimSpace(row.Label)
	if cwd == "" {
		cwd = strings.TrimSpace(row.Cwd)
	}
	return role, label, cwd
}

// restartRowMode returns the recorded mode, or "" when no row carries one.
func restartRowMode(row *LedgerRow) string {
	if row == nil {
		return ""
	}
	return strings.TrimSpace(row.Mode)
}

// restartRefusal builds one refusal whose first word is the stable token.
//
// It wraps ErrRestartRefused, so the HTTP route answers 400 and the caller sees the
// token instead of a bare 500.
func restartRefusal(ctx context.Context, token, sessionID, detail string) error {
	return errors.Wrapf(ctx, ErrRestartRefused, "%s: session %s — %s", token, sessionID, detail)
}

// ResolveRestartTarget picks the one registry entry for a session id.
//
// The refusal tokens are the Python script's: no entry is unknown-session-id,
// more than one is ambiguous-pid. A single entry is returned.
//
// Exported because the CLOSE path resolves its target the same way and must not
// carry a second copy: two resolutions of "which entry owns this id" is exactly
// how a close and a restart would disagree about their subject.
func ResolveRestartTarget(
	sessionID string,
	entries []RegistryEntry,
) (RegistryEntry, string) {
	var matches []RegistryEntry
	for _, entry := range entries {
		if entry.SessionID == sessionID {
			matches = append(matches, entry)
		}
	}
	switch len(matches) {
	case 0:
		return RegistryEntry{}, RestartRefusalUnknownSessionID
	case 1:
		if matches[0].PID <= 0 {
			return RegistryEntry{}, RestartRefusalAmbiguousPID
		}
		return matches[0], ""
	default:
		return RegistryEntry{}, RestartRefusalAmbiguousPID
	}
}

// restartHoldRefusal reports the held-session token when the session is held or
// its heldness cannot be read.
func (s *RosterToolServer) restartHoldRefusal(
	ctx context.Context,
	sessionID string,
) (string, error) {
	if s.Hold == nil {
		return "", nil
	}
	state, err := s.Hold(ctx, sessionID)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "hold check %s failed", sessionID)
	}
	if state == HoldHeld || state == HoldUnknown {
		return RestartRefusalHeldSession, nil
	}
	return "", nil
}

// restartLedgerRow returns the spawn-ledger row for a session, or nil.
func (s *RosterToolServer) restartLedgerRow(
	ctx context.Context,
	sessionID string,
) (*LedgerRow, error) {
	if s.Ledger == nil {
		return nil, nil
	}
	rows, err := s.Ledger.Rows(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read the spawn ledger failed")
	}
	for index := range rows {
		if rows[index].SessionID == sessionID {
			return &rows[index], nil
		}
	}
	return nil, nil
}

// resolveRestartMode turns the requested mode into the resolved mode and its
// ledger source.
//
// `carried` (and an empty mode) keeps the row's recorded mode, falling back to
// the role's Rule 2 mode when the row carries none. An explicit headless or
// interactive is an override: the ledger records `override`, never the policy
// mode, so a census can tell a tab Rule 2 would not have opened.
func resolveRestartMode(
	ctx context.Context,
	requested string,
	recorded string,
	role string,
) (string, string, error) {
	requested = strings.TrimSpace(requested)
	switch requested {
	case "", RestartModeCarried:
		if recorded == SpawnModeHeadless || recorded == SpawnModeInteractive {
			return recorded, RestartModeSourceCarried, nil
		}
		if role == RoleManager || role == "human" {
			return SpawnModeInteractive, RestartModeSourceCarried, nil
		}
		return SpawnModeHeadless, RestartModeSourceCarried, nil
	case RestartModeHeadless:
		return SpawnModeHeadless, RestartModeSourceOverride, nil
	case RestartModeInteractive:
		return SpawnModeInteractive, RestartModeSourceOverride, nil
	default:
		return "", "", errors.Errorf(
			ctx, "mode %q is not a restart mode — use carried, headless or interactive", requested,
		)
	}
}

// killRestartTarget SIGTERMs the pid and waits for it to disappear.
//
// SIGTERM, not SIGKILL: the Python script's choice, and the reason its refusal
// list can say a mid-turn kill loses in-flight work. A pid that outlives the
// bound is reported rather than SIGKILLed — a process that ignored SIGTERM is a
// fact the caller must see.
func (s *RosterToolServer) killRestartTarget(ctx context.Context, pid int) error {
	kill := s.KillProcess
	if kill == nil {
		kill = func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
	}
	if err := kill(pid); err != nil {
		return errors.Wrapf(ctx, err, "kill pid %d failed", pid)
	}
	if s.waitPIDGone(ctx, pid, restartKillTimeout) {
		return nil
	}
	return restartRefusal(
		ctx, RestartRefusalKillNotConfirmed, "",
		"pid "+itoa(pid)+" did not exit within the bound after SIGTERM",
	)
}

// waitPIDGone polls until the pid is gone, or the timeout elapses.
//
// The clock is the daemon's injected one, never time.Now: the repo's time rule
// (and its test clock) owns every read of "now", including a poll's deadline.
func (s *RosterToolServer) waitPIDGone(
	ctx context.Context,
	pid int,
	timeout time.Duration,
) bool {
	now := s.currentDateTime()
	deadline := now.Now().Time().Add(timeout)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			return true
		}
		if now.Now().Time().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// waitDtachSocketGone polls until the dtach socket is gone, or the timeout
// elapses. The resume must not spawn while the dead session's socket is still on
// disk: `cc-sessions --attach` would find it and attach the new tab to the dying
// session instead of starting a fresh one.
func (s *RosterToolServer) waitDtachSocketGone(
	ctx context.Context,
	socket string,
	timeout time.Duration,
) error {
	now := s.currentDateTime()
	deadline := now.Now().Time().Add(timeout)
	for {
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return nil
		}
		if now.Now().Time().After(deadline) {
			return restartRefusal(
				ctx, RestartRefusalKillNotConfirmed, "",
				"dtach socket "+socket+" still present after the kill",
			)
		}
		select {
		case <-ctx.Done():
			return errors.Wrap(ctx, ctx.Err(), "waiting for dtach socket to disappear")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// itoa is strconv.Itoa without the import at every call site.
func itoa(value int) string {
	return strconv.Itoa(value)
}

// resumeHeadlessRestart resumes the killed session as an in-process headless
// child, reusing startHeadless so the ledger row, the caps and the terminal-task
// guard have one implementation.
func (s *RosterToolServer) resumeHeadlessRestart(
	ctx context.Context,
	body restartSessionArgs,
	sessionID string,
	plan restartPlan,
	callerSessionID string,
) (string, error) {
	arguments := spawnAgentArgs{
		Resume:             sessionID,
		Cwd:                plan.cwd,
		Label:              plan.label,
		Role:               plan.role,
		Prompt:             plan.prompt,
		OperatorNamed:      body.OperatorNamed,
		AllowRule2Override: true,
		// The preflight already ran (before the kill), so the slot is reserved and
		// the guards are not re-run here.
		PreflightDone: true,
		Launcher:      plan.launcher,
	}
	launcher := s.headlessLauncher(ctx, arguments, plan.cwd)
	session, mode, permissionSource, err := s.startHeadless(ctx, arguments, callerSessionID, SpawnModeResolution{
		Mode:   SpawnModeHeadless,
		Source: plan.modeSource,
	}, false)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resume headless failed")
	}
	return marshalJSON(ctx, map[string]any{
		"session_id":      session.ID,
		"resumed_from":    sessionID,
		"mode":            mode,
		"mode_source":     plan.modeSource,
		"permission_mode": permissionSource,
		"launcher":        launcher,
		"launcher_source": plan.launcherSource,
		"reason":          body.Reason,
		"state":           string(session.State),
	})
}

// restartTabRequest builds the tab spawn a restart resumes with. The preflight and
// the resume both send it, so what was checked is what runs.
//
// The tab spawner's Rule 2 refusal is lifted by AllowAgentTab, which ONLY this
// path sets: an explicit operator restart may pull an agent session into a tab,
// and the ledger records the override so the tab is visible as one Rule 2 would
// not have opened.
func restartTabRequest(sessionID string, plan restartPlan, callerSessionID string) TabSpawnRequest {
	return TabSpawnRequest{
		Resume:           sessionID,
		Prompt:           plan.prompt,
		Label:            plan.label,
		Cwd:              plan.cwd,
		Role:             plan.role,
		SpawnerSessionID: callerSessionID,
		ModeSource:       plan.modeSource,
		Launcher:         plan.launcher,
		LauncherSource:   plan.launcherSource,
		AllowAgentTab:    true,
	}
}

// resumeTabRestart resumes the killed session in a WezTerm tab.
func (s *RosterToolServer) resumeTabRestart(
	ctx context.Context,
	body restartSessionArgs,
	sessionID string,
	plan restartPlan,
	callerSessionID string,
) (string, error) {
	// The spawner-nil and cap checks already ran in restartPreflight, before the
	// kill; re-checking the wiring here is a cheap guard, never a second cap slot.
	if s.Spawner == nil {
		return "", errors.Errorf(ctx, "restart_session cannot resume interactive: this daemon has no tab spawner")
	}
	result, err := s.Spawner.Spawn(ctx, restartTabRequest(sessionID, plan, callerSessionID))
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resume tab failed")
	}
	source := plan.launcherSource
	if source == "" {
		source = result.Source
	}
	return marshalJSON(ctx, map[string]any{
		"launcher":        result.Launcher,
		"launcher_source": source,
		"session_id":      result.SessionID,
		"resumed_from":    sessionID,
		"mode":            SpawnModeInteractive,
		"mode_source":     plan.modeSource,
		"pane_id":         result.PaneID,
		"tab_name":        result.TabName,
		"reason":          body.Reason,
	})
}

// restartSessionToolDefinition describes restart_session to an MCP client.
func restartSessionToolDefinition() any {
	return toolDef(ToolRestartSession,
		"Restart ONE existing session id: kill its pid and resume the same conversation. "+
			"`mode` is `carried` (default), `headless` or `interactive`; headless/interactive "+
			"is an explicit OPERATOR OVERRIDE of Rule 2 (an agent may be pulled into a tab, or "+
			"the reverse) and the ledger records `mode_source: override`. A headless resume "+
			"requires `prompt` — the opening turn the resumed session works. Refusals carry a "+
			"stable token as their first word: unknown-session-id, ambiguous-pid, busy-target, "+
			"held-session, role-undetermined. The resume writes a ledger row "+
			"with `resumed_from`, so the session is counted.",
		map[string]any{
			"session_id": stringProp("the session id to restart"),
			"mode": map[string]any{
				"type":        "string",
				"enum":        []string{RestartModeCarried, RestartModeHeadless, RestartModeInteractive},
				"description": "carried keeps the session's mode; headless/interactive override Rule 2 explicitly",
			},
			"prompt":           stringProp("the opening turn the resumed session works; required for headless"),
			"reason":           stringProp("why the restart was requested, recorded in the reply"),
			"allow_busy_lapse": boolProp("lift busy-target for the one caller that resumes mid-turn by design"),
			"operator_named":   boolProp("the operator named this task by hand — the soft-to-hard cap exemption"),
		},
		"session_id")
}
