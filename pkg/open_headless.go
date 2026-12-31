// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// startHeadless runs the guards of the in-process headless spawn — the
// terminal-task resume guard, the promptless-resume refusal, the caps and
// start rate — then spawns with the launcher's model and MCP configs, sends
// the opening turn (stopping the child if that fails) and files the ledger
// row. spawn_agent and the open endpoint both call it, so neither carries a
// second copy of a guard.
//
// probeAnswerPath decides whether this call also runs the answer-path guard.
// spawn_agent passes true: it is the live path, and until this parameter existed
// it carried no guard at all. The open endpoint passes false because it already
// ran the same probe in `openExecutor.answerPathProbe` before calling
// SpawnOpenHeadless, and its tick mode has no caller session to probe — probing
// again here would double the subprocess on the request path and refuse every
// tick-mode spawn.
func (s *RosterToolServer) startHeadless(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	resolution SpawnModeResolution,
	probeAnswerPath bool,
) (*Session, string, string, error) {
	if s.Supervisor == nil {
		return nil, "", "", errors.Errorf(ctx, "spawn_agent is not wired")
	}
	reservation := ""
	if !body.PreflightDone {
		preflightReservation, preflightErr := s.headlessPreflight(
			ctx, body, sessionID, probeAnswerPath,
		)
		if preflightErr != nil {
			return nil, "", "", preflightErr
		}
		reservation = preflightReservation
	}
	// Released on EVERY path out of this function that does not produce a session —
	// the cwd resolution below, the spawn, the opening turn, the resume wait. An
	// explicit release on the spawn error alone left the other three leaking a cap
	// slot for the whole window, which is the failure this defer exists to close.
	spawned := false
	defer func() {
		if !spawned {
			releaseReservation(s.Caps, reservation)
		}
	}()
	cwd, err := s.headlessCwd(ctx, body)
	if err != nil {
		return nil, "", "", err
	}
	mode, modeSource := s.headlessSpawnPermissionMode(ctx, body)
	// The record carries the vault the spawn actually runs in, not just the one
	// the caller typed: a cwd-only spawn names no vault, and without resolving it
	// here a seibert worker would be filed under the primary family's state root.
	vaultName := strings.TrimSpace(body.Vault)
	if vaultName == "" {
		if vault, vaultErr := s.vaultFor(ctx, body, cwd); vaultErr == nil && vault != nil {
			vaultName = vault.Name
		}
	}
	options := s.headlessSpawnOptions(ctx, body, cwd, mode, vaultName, sessionID)
	if strings.TrimSpace(body.Resume) != "" {
		options = s.applyRecordedResumeConfig(ctx, body, options)
	}
	// A resume whose mode fell back to the default (a lookup failure or a missing
	// row) must not write that fallback over the recorded mode: the patch names
	// permission_mode only when the mode was actually resolved from the row or
	// explicitly requested.
	patchPermissionMode := mode
	if strings.TrimSpace(body.Resume) != "" && modeSource == PermissionModeSourceDefault {
		patchPermissionMode = ""
	}
	session, err := s.Supervisor.Spawn(ctx, options)
	if err != nil {
		// The spawn produced no session, so nothing will ever release the admission
		// reservation.
		releaseReservation(s.Caps, reservation)
		// A resume that fails HERE reached the row and could not start it — the row
		// itself is unreachable, not the guard. Code it so the caller can tell this
		// apart from ResumeCodePathBroken, which never touches the row.
		if strings.TrimSpace(body.Resume) != "" {
			return nil, "", "", resumeFailure(
				ResumeCodeRowUnreachable,
				errors.Wrapf(ctx, err, "spawn agent failed"),
			)
		}
		return nil, "", "", errors.Wrapf(ctx, err, "spawn agent failed")
	}
	if body.Prompt != "" {
		if err := s.Supervisor.Send(ctx, session.ID, body.Prompt); err != nil {
			// The child is live by now and holds stdin. A spawn that throws here
			// leaves an idle process behind that looks exactly like a thinking
			// worker, so it is stopped rather than orphaned.
			_ = s.Supervisor.Stop(context.Background(), session.ID)
			return nil, "", "", errors.Wrapf(ctx, err, "deliver opening turn failed")
		}
	}
	// A resume that returns before the child has acted reports a success the
	// caller cannot tell from a delivered instruction. Wait for the first acted
	// turn (or the exit) so a child that dies first is reported as the failure it
	// is — see awaitOpeningTurn.
	if strings.TrimSpace(body.Resume) != "" {
		if err := awaitOpeningTurn(
			ctx,
			session.ID,
			s.Supervisor.Get,
			resumeOpeningTurnBound,
			resumeOpeningTurnPoll,
		); err != nil {
			return nil, "", "", err
		}
	}
	// Bound before the ledger row is filed, so the census releases the reservation
	// on the first pass that sees this session live instead of counting it twice.
	// ⚠️ `spawned` must be set BEFORE this point: the deferred release above fires
	// on every return, and without this line it would delete the reservation on the
	// success path too — silently disabling the admission protection this row adds.
	spawned = true
	bindReservation(s.Caps, reservation, session.ID)
	s.recordSpawn(ctx, session, sessionID, body, resolution.Source, mode, patchPermissionMode, options)
	return session, mode, modeSource, nil
}

// applyRecordedResumeConfig replaces the derived defaults a resume computed with
// the configuration its spawn-ledger row recorded, unless the request named the
// field explicitly.
//
// `headlessSpawnOptions` always resolves a launcher, model and vault from the
// task page or the vault, and those non-empty values would otherwise win over
// the recorded row in `Spawn`'s fill (which only fills unset fields). A resume
// therefore prefers the recorded value over the derived default; an explicit
// request value (the caller's model, policy, allowed_tools, task or vault, or a
// restart's page-resolved launcher) stays the later decision.
func (s *RosterToolServer) applyRecordedResumeConfig(
	ctx context.Context,
	body spawnAgentArgs,
	options SpawnOptions,
) SpawnOptions {
	if s.LedgerLookup == nil {
		return options
	}
	row, err := s.LedgerLookup.Lookup(ctx, body.Resume)
	if err != nil {
		log.Printf(
			"WARNING: resume of %s: spawn-ledger lookup failed (%v) — using resolved defaults",
			shortSessionID(body.Resume), err,
		)
		return options
	}
	if row == nil {
		return options
	}
	if len(body.AllowedTools) == 0 && len(row.AllowedTools) > 0 {
		options.AllowedTools = append([]string(nil), row.AllowedTools...)
	}
	if strings.TrimSpace(body.Launcher) == "" && row.Launcher != "" {
		if validated := ExecLauncherPath(row.Launcher); validated != "" {
			options.Launcher = validated
			// The recorded launcher brings its own model unless the request named one.
			if strings.TrimSpace(body.Model) == "" {
				options.Model = row.Model
			}
			options.MCPConfigs = nil
		} else {
			log.Printf(
				"WARNING: resume of %s: recorded launcher %q is not an executable launcher — ignoring it",
				shortSessionID(body.Resume), row.Launcher,
			)
		}
	} else if strings.TrimSpace(body.Model) == "" && row.Model != "" {
		options.Model = row.Model
	}
	if strings.TrimSpace(body.Policy) == "" && row.Policy != "" {
		options.Policy = row.Policy
	}
	if strings.TrimSpace(body.Vault) == "" && row.Vault != "" {
		// ⚠️ The vault-family guard ran on the REQUEST's vault, so a recorded
		// vault from another family would bypass it if adopted unchecked. Validate
		// the recorded vault with the same guard before applying it.
		if err := RefuseForeignVault(ctx, s.OwnVault, row.Vault, ""); err != nil {
			log.Printf(
				"WARNING: resume of %s: recorded vault %q is outside this daemon's family — ignoring it",
				shortSessionID(body.Resume), row.Vault,
			)
		} else {
			options.Vault = row.Vault
		}
	}
	return options
}

// headlessSpawnOptions builds the options a headless child is started with.
//
// With a resolved launcher the child is exec'd THROUGH that script: the model is
// only the caller's explicit `model` (the launcher picks its own otherwise) and
// no launcher MCP config is passed, because the script brings its own. Without
// one, the options are exactly what they were before the launcher branch
// existed — the parsed model and MCP configs on a bare `claude`.
//
// The caller's `env` reaches the child here as it does on the tab and A2A paths:
// launcherEnv merges it with CC_PERMISSION_MODE (always) and CC_MODEL (explicit
// model only), so a caller's CC_EFFORT override reaches the launcher's
// `--effort "${CC_EFFORT:-high}"`. Dropping it made `spawn_agent env:` a silent
// no-op for every headless worker.
func (s *RosterToolServer) headlessSpawnOptions(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
	mode string,
	vaultName string,
	spawnerSessionIDs ...string,
) SpawnOptions {
	spawnerSessionID := ""
	if len(spawnerSessionIDs) > 0 {
		spawnerSessionID = spawnerSessionIDs[0]
	}
	options := SpawnOptions{
		Cwd:              cwd,
		PermissionMode:   mode,
		AllowedTools:     body.AllowedTools,
		Label:            body.Label,
		Role:             RoleOrDefault(body.Role),
		Vault:            vaultName,
		Policy:           body.Policy,
		Resume:           body.Resume,
		Env:              body.Env,
		SpawnerSessionID: spawnerSessionID,
	}
	if launcher := s.headlessLauncher(ctx, body, cwd); launcher != "" {
		options.Launcher = launcher
		options.Model = strings.TrimSpace(body.Model)
		return options
	}
	options.Model = s.headlessModel(ctx, body, cwd)
	options.MCPConfigs = s.headlessMCPConfigs(ctx, body, cwd)
	return options
}

// resumeOpeningTurnBound bounds how long a resume waits for its child's first
// acted turn.
//
// The measured failure this catches kills the child 2–6 s after the resume, and a
// healthy resume reaches its first assistant message within seconds, so the bound
// is reached only by a child that is alive and has produced nothing — a resume
// that is broken anyway. It is the page's "first minute": a death anywhere in it
// is reported, and a child still alive at the bound is not dead.
//
// A var rather than a const because the suite shortens it (pkg_suite_test.go): a
// fake supervisor never reports an acted turn, so the real bound would hold every
// resume-path spec for a full minute without exercising anything the value
// protects. The wait's own behaviour is asserted with explicit bounds in
// resume_turn_test.go.
var resumeOpeningTurnBound = 60 * time.Second

// resumeOpeningTurnPoll is how often the wait re-reads the child.
const resumeOpeningTurnPoll = 100 * time.Millisecond

// awaitOpeningTurn waits until the child has produced its first assistant turn,
// or has exited, or the bound expires.
//
// A child that EXITS before any assistant turn is a resume that was never
// delivered: the caller's prompt was written, the child consumed something else
// (a replayed background-task notification is the measured case) and the process
// did not survive it. It is reported as a resume failure naming the notification
// when the child's own stream carried one. A child that is merely still alive at
// the bound is not a failure — nothing has been shown to be wrong with it.
//
// `get` is the supervisor's own session read, passed in so the wait can be tested
// without a live child.
func awaitOpeningTurn(
	ctx context.Context,
	id string,
	get func(context.Context, string) (*Session, error),
	bound time.Duration,
	poll time.Duration,
) error {
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	first, err := get(ctx, id)
	if err != nil {
		// A read failure must neither fail a resume that may be fine nor hold the
		// caller for the whole bound.
		log.Printf("resume opening turn: read of %s failed, not waiting: %v", id, err)
		return nil
	}
	if verdict := openingTurnVerdict(ctx, first, id); verdict != nil {
		return verdict
	}
	if first != nil && (first.State == StateExited || first.AssistantTurns > 0) {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			// The caller is gone; the child keeps running and nothing is claimed.
			return nil
		case <-deadline.C:
			// Still alive, nothing produced: not shown to be dead.
			return nil
		case <-ticker.C:
		}
		session, readErr := get(ctx, id)
		if readErr != nil {
			return nil
		}
		if verdict := openingTurnVerdict(ctx, session, id); verdict != nil {
			return verdict
		}
		if session != nil && (session.State == StateExited || session.AssistantTurns > 0) {
			return nil
		}
	}
}

// openingTurnVerdict returns the resume failure for a child that exited before
// acting, or nil when it acted or is still running.
func openingTurnVerdict(ctx context.Context, session *Session, id string) error {
	if session == nil {
		return nil
	}
	if session.State != StateExited || session.AssistantTurns > 0 {
		return nil
	}
	return resumeFailure(
		ResumeCodeExitedBeforeTurn,
		errors.Errorf(
			ctx,
			"resumed session %s exited before acting on its opening turn — the "+
				"resume was not delivered.%s Re-run the resume.",
			id,
			notificationClause(session.ResumeNotification),
		),
	)
}

// notificationClause names the replayed notification only when the child's own
// stream carried one, so a death with no notification is not misattributed.
func notificationClause(seen bool) string {
	if !seen {
		return ""
	}
	return " A background-task notification left by the previous session was replayed " +
		"first (reason unfinished_at_resume) and the process did not survive it."
}

// headlessPreflightGuards runs every guard of a headless spawn, in the order a
// refusal must fire. The caps are asked by headlessPreflight, after these.
//
// It is separate from startHeadless so a restart can run it BEFORE killing the
// target: a refused resume must not leave a dead session behind. startHeadless
// skips it when spawnAgentArgs.PreflightDone is set, so the slot is reserved once.
func (s *RosterToolServer) headlessPreflightGuards(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	probeAnswerPath bool,
) error {
	if s.Supervisor == nil {
		return errors.Errorf(ctx, "spawn_agent is not wired")
	}
	// The caller's env reaches the child on this path now, so it is validated
	// here as the tab path validates its pane env: a reserved carrier the wrapper
	// owns is refused, never silently overridden. CC_EFFORT is the one allowed
	// exception (see ValidateHeadlessEnv).
	if err := ValidateHeadlessEnv(ctx, body.Env); err != nil {
		return err
	}
	// Role-mode matrix Rule 2: a manager is interactive always. Refused first, before
	// any guard that costs a subprocess and before any side effect — a headless
	// manager is unreachable by the pane wake and does no manager work while reading
	// as alive. This covers both a fresh spawn and a resume, since a resume is a
	// headless-capable spawn_agent call.
	//
	// ⚠️ A resume often carries no `role` (the keep-alive path-A call passes only the
	// session id), so the request's role alone would let a manager resume headless.
	// The role is then read from the session's own spawn-ledger row, which recorded
	// what the original spawn ran under.
	if !body.AllowRule2Override {
		if err := RefuseManagerHeadless(ctx, s.roleForHeadlessSpawn(ctx, body), true); err != nil {
			return err
		}
	}
	cwd, err := s.headlessCwd(ctx, body)
	if err != nil {
		return err
	}
	// The vault-family guard, after the cwd resolves and before any side effect:
	// a spawn or resume whose vault is outside this daemon's family would be held
	// by a daemon whose manager never queries its parks. Covers spawn_agent and the
	// open endpoint's SpawnOpenHeadless, which both call this.
	if err := s.refuseForeignVault(ctx, body, cwd); err != nil {
		return err
	}
	// Terminal first: a resume of a finished task must say so, not send the caller
	// away to add a prompt and then refuse them for the task state on the retry.
	// The vault scan this costs is paid only on a refusal path.
	if err := s.refuseTerminalResume(ctx, body, cwd); err != nil {
		return err
	}
	if err := refusePromptlessResume(ctx, body); err != nil {
		return err
	}
	// The answer-path guard, after every free refusal and before any side effect.
	// A headless worker's permission gates park with the spawning session and no
	// other session can release them, so a spawner whose probe reads non-OK must
	// not open one — its first park would die on the 15-minute deny.
	if probeAnswerPath {
		if refusal := s.answerPathRefusal(sessionID); refusal != "" {
			return refuseUnansweredSpawn(ctx, refusal)
		}
	}
	return nil
}

// headlessPreflight runs the guards and then the caps, returning the admission
// reservation the caller binds to the session it spawns.
//
// Split this way because the caps are the only part that returns a reservation,
// and every refusal above them must keep its plain error shape.
func (s *RosterToolServer) headlessPreflight(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	probeAnswerPath bool,
) (string, error) {
	if err := s.headlessPreflightGuards(ctx, body, sessionID, probeAnswerPath); err != nil {
		return "", err
	}
	return s.enforceCaps(ctx, body, SpawnModeHeadless)
}

// refuseForeignVault refuses a headless spawn or resume whose vault is outside
// this daemon's vault family.
//
// It resolves the target vault the same way the spawn does — the named vault,
// else the cwd — so the guard and the spawn cannot disagree about which vault the
// worker would run in. A daemon whose own vault is unknown has the guard
// disabled (DaemonVault.Enabled is false), which is the only safe default for a
// daemon started without naming a vault.
func (s *RosterToolServer) refuseForeignVault(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
) error {
	if !s.OwnVault.Enabled() {
		return nil
	}
	vault, err := s.vaultFor(ctx, body, cwd)
	if err != nil {
		return err
	}
	if vault == nil {
		return errors.Wrapf(
			ctx,
			ErrForeignVault,
			"this daemon serves vault %q but the spawn's vault could not be resolved "+
				"to compare — refusing rather than spawning into an unknown vault",
			s.OwnVault.Name,
		)
	}
	return RefuseForeignVault(ctx, s.OwnVault, vault.Name, vault.Path)
}

// roleForHeadlessSpawn resolves the role a headless spawn runs under: the
// request's own role when it names one, else the role the resumed session's
// spawn-ledger row recorded.
//
// An unreadable ledger or no matching row returns the request's role unchanged
// (possibly empty, which RefuseManagerHeadless reads as agent) — the ledger is
// an extra signal for a role-less resume, never a new refusal path of its own.
func (s *RosterToolServer) roleForHeadlessSpawn(
	ctx context.Context,
	body spawnAgentArgs,
) string {
	role := strings.TrimSpace(body.Role)
	if role != "" || strings.TrimSpace(body.Resume) == "" || s.Ledger == nil {
		return role
	}
	rows, err := s.Ledger.Rows(ctx)
	if err != nil {
		return role
	}
	for _, row := range rows {
		if row.SessionID == body.Resume && strings.TrimSpace(row.Role) != "" {
			return strings.TrimSpace(row.Role)
		}
	}
	return role
}

// OpenHeadlessRequest is one agent row the open executor starts or resumes.
type OpenHeadlessRequest struct {
	Vault  string
	Task   string
	Resume string
	// ReplaceSessionID is the recorded session id the decision abandoned as
	// having no transcript: the bind overwrites this exact id with the new
	// session's, so the next tick sees the live worker instead of the dead id.
	ReplaceSessionID string
	// Prompt is the opening turn: `<first_step>\n\n/vault-cli:work-on-task "<task>"`.
	Prompt          string
	Shipping        bool
	OperatorNamed   bool
	CallerSessionID string
	// ModeSource is the ledger's `mode_source` for a FRESH spawn of this row:
	// `open` for a request-mode open, `flagged-tick` for the daemon's tick.
	//
	// ⚠️ It is a field rather than the hardcoded `OpenModeSource` it replaced.
	// With one constant, every tick spawn was filed under `open`, so the bucket
	// could not distinguish a manager's `/supervisor:open` from the daemon's
	// reopen — and a population analysis over it attributed the tick's
	// empty-spawner rows to the request path. Empty keeps the historical
	// `open`, so a caller that does not name one is unchanged.
	ModeSource string
}

// OpenBind action tokens. They are part of the verdict contract documented in
// docs/open-endpoint.md § Verdict, so both bind call sites read them from here
// rather than spelling the literals twice.
const (
	OpenBindStamped  = "stamped"
	OpenBindAppended = "appended"
	OpenBindFailed   = "failed"
)

// OpenBind is the open endpoint's own record of the task bind it performed:
// which task, which session, and whether the task was stamped (no prior owner)
// or the session only appended to metrics_sessions (a claude_session_id was
// already there). It is returned to the caller so the endpoint's write is
// OBSERVABLE — without it, a task file cannot distinguish the endpoint's bind
// from a spawned child that runs /vault-cli:work-on-task and stamps itself.
type OpenBind struct {
	Task      string `json:"task"`
	SessionID string `json:"session_id"`
	Action    string `json:"action"`
	Error     string `json:"error,omitempty"`
}

// OpenHeadlessSpawner starts or resumes an agent row headless and reports the
// bind it performed. A nil *OpenBind means no task was named, so nothing was
// written.
type OpenHeadlessSpawner interface {
	SpawnOpenHeadless(
		ctx context.Context,
		request OpenHeadlessRequest,
	) (*Session, *OpenBind, error)
}

// SpawnOpenHeadless is the open endpoint's agent path: spawn_agent's own
// headless spawn with role agent, the task as label, and the caller's
// `mode_source` (open for a request, flagged-tick for the daemon's tick).
//
// ⚠️ It BINDS the spawned session to the task it names, exactly as spawn_agent
// does. Until 2026-11-22 this path called startHeadless and returned without
// binding, so five workers opened through it on v0.63.1 got no
// claude_session_id and a manager had to stamp them by hand. The bind is wired
// to both call sites of startHeadless now; a bind failure is reported on the
// bind, never as a failed open, because the child is already live.
func (s *RosterToolServer) SpawnOpenHeadless(
	ctx context.Context,
	request OpenHeadlessRequest,
) (*Session, *OpenBind, error) {
	// A RESUME reads the recorded configuration from the spawn ledger; the task
	// page's `shipping` flag is a spawn default, not a later explicit choice, and
	// must not revert a mode the session was switched to.
	shipping := request.Shipping
	if strings.TrimSpace(request.Resume) != "" {
		shipping = false
	}
	session, _, _, err := s.startHeadless(ctx, spawnAgentArgs{
		Vault:         request.Vault,
		Task:          request.Task,
		Label:         request.Task,
		Role:          RoleAgent,
		Resume:        request.Resume,
		Prompt:        request.Prompt,
		Shipping:      shipping,
		OperatorNamed: request.OperatorNamed,
	}, request.CallerSessionID, SpawnModeResolution{
		Mode:   SpawnModeHeadless,
		Source: openModeSourceOr(request.ModeSource),
	}, false)
	if err != nil {
		return nil, nil, err
	}
	return session, s.bindOpenSession(ctx, request, session.ID), nil
}

// bindOpenSession performs the same ownership-honouring bind spawn_agent does
// and reports it as an OpenBind. It shares bindSpawnedTask with the MCP path so
// the ownership rule has one implementation; only the reporting shape differs.
func (s *RosterToolServer) bindOpenSession(
	ctx context.Context,
	request OpenHeadlessRequest,
	sessionID string,
) *OpenBind {
	// Trim once and use it for both the guard and the report, so the name
	// reported is the name the bind actually touched.
	task := strings.TrimSpace(request.Task)
	if task == "" {
		return nil
	}
	bind := &OpenBind{Task: task, SessionID: sessionID}
	action, err := s.bindSpawnedTask(ctx, spawnAgentArgs{
		Vault: request.Vault,
		Task:  task,
	}, sessionID, request.ReplaceSessionID)
	if err != nil {
		log.Printf(
			"WARNING: open bind of task %q to session %s failed: %v",
			task,
			sessionID,
			err,
		)
		bind.Action = OpenBindFailed
		bind.Error = err.Error()
		return bind
	}
	bind.Action = action
	return bind
}
