// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg/a2a"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// SessionHeader is the header a calling session identifies itself with.
//
// It is supplied by a `headersHelper` on the client's `type: http` entry, which
// walks to the calling `claude` process and reads its session id from the
// registry. Without it a roster call cannot be attributed, and an unattributed
// call is refused rather than defaulted — a default would record the call
// against a session that does not exist.
const SessionHeader = "X-Claude-Code-Session-Id"

// maxAwaitPermission bounds how long await_permission holds a request open.
const maxAwaitPermission = 5 * time.Minute

// Roster tool names, as they appear to an MCP client.
const (
	ToolSpawnAgent             ToolName = "spawn_agent"
	ToolSendAgentMessage       ToolName = "send_agent_message"
	ToolRunSlashCommand        ToolName = "run_slash_command"
	ToolSetGoal                ToolName = "set_goal"
	ToolListAgents             ToolName = "list_agents"
	ToolAgentStatus            ToolName = "agent_status"
	ToolStopAgent              ToolName = "stop_agent"
	ToolSetAgentPermissionMode ToolName = "set_agent_permission_mode"
	ToolAnswerPermission       ToolName = "answer_permission"
	ToolAwaitPermission        ToolName = "await_permission"
	ToolPendingPermissions     ToolName = "pending_permissions"
	ToolReadPushConfig         ToolName = "read_push_config"
	ToolOpenRows               ToolName = "open_rows"
	ToolReloadFleet            ToolName = "reload_fleet"
	ToolFleetSlashCommand      ToolName = "fleet_slash_command"
	ToolFleetSetGoal           ToolName = "fleet_set_goal"
	ToolManagerCensus          ToolName = "manager_census"
	ToolManagerDrive           ToolName = "manager_drive"
	ToolManagerPark            ToolName = "manager_park"
)

// RosterToolNames is every tool the roster face exposes, in listing order.
//
// Nine of the supervisor's nine — the last one, `read_push_config`, is the read
// half of the A2A push round trip — plus `set_agent_permission_mode`, the live
// mode switch a manager needs because a headless worker has no pane to press
// Shift+Tab in, and `run_slash_command`, which runs an allowlisted command in a
// worker where `send_agent_message` could only hand back a peer name.
func RosterToolNames() []ToolName {
	return []ToolName{
		ToolListAgents,
		ToolAgentStatus,
		ToolStopAgent,
		ToolSpawnAgent,
		ToolSendAgentMessage,
		ToolRunSlashCommand,
		ToolSetGoal,
		ToolSetAgentPermissionMode,
		ToolAnswerPermission,
		ToolAwaitPermission,
		ToolPendingPermissions,
		ToolReadPushConfig,
		ToolOpenRows,
		ToolReloadFleet,
		ToolFleetSlashCommand,
		ToolFleetSetGoal,
		ToolManagerCensus,
		ToolManagerDrive,
		ToolManagerPark,
		ToolRestartSession,
	}
}

// sessionRequiredTools are the calls that RECORD their caller, and so cannot run
// without an attributed session.
//
// Everything else on this face serves a session-less client: the protocol methods
// (`initialize`, `notifications/initialized`, `ping`, `tools/list`) and the
// read-only tools (`list_agents`, `agent_status`, `pending_permissions`,
// `await_permission`, `read_push_config`, `send_agent_message`) and `open_rows`,
// which answers a session-less call per row rather than refusing it whole.
func sessionRequiredTools() map[ToolName]struct{} {
	return map[ToolName]struct{}{
		ToolSpawnAgent:             {},
		ToolStopAgent:              {},
		ToolSetAgentPermissionMode: {},
		ToolAnswerPermission:       {},
		ToolRestartSession:         {},
	}
}

// RosterToolServer serves the supervisor's roster tools over streamable HTTP.
//
// It is a THIRD MCP face, and the three point in different directions:
// MCPToolServer is HTTP and client-facing (Codex driving a child), MCPServer is
// stdio and child-facing (a child asking for a permission verdict), and this one
// is HTTP and fleet-facing (a Claude session reading and steering the fleet).
type RosterToolServer struct {
	Roster Roster
	// Supervisor is used by stop_agent, and only for a session this process
	// spawned: it holds the child's stdin, which is what makes a stop a stop
	// rather than a signal sent at a process this daemon does not own.
	Supervisor Supervisor
	// Ledger records the stop attribution. Nil is legal — the tools still serve,
	// and only the ledger write is skipped.
	Ledger LedgerReader
	// LedgerLookup reads a resumed session's spawn-ledger row so a resume starts
	// in the configuration the session was spawned with. Nil leaves a resume on
	// the wrapper defaults.
	LedgerLookup LedgerLookup
	// Decider records a manager answer. Nil is legal — the answer still lands,
	// and only its audit row is skipped.
	Decider *PermissionDecider
	// Board closes the attention card a manager's answer settles, so the store
	// stops showing a gate nobody can answer. Nil is legal — the answer still
	// lands and only the card close is skipped, which is the correct degradation
	// for a daemon started without an attention store.
	Board BoardStore
	// OpenCards reads the attention store's open set so a park this daemon does
	// not hold in-process still lists. A branch-session manager's park lives in
	// another daemon's memory, so the local Supervisor.List cannot see it; the
	// store is the one record that can. Nil is legal — a daemon started without
	// a store serves only its own parks, exactly as before.
	OpenCards OpenCardReader
	// A2A owns the docker / k8s workers: the create and stop calls, the turn
	// plane and the push channel. Nil means the A2A tools refuse, which is the
	// correct answer for a daemon started without a controller configured.
	A2A *a2a.Manager
	// Spawner opens the WezTerm tab for a `local` spawn_agent. Nil means the local
	// target refuses, which is the correct answer for a daemon with no terminal.
	Spawner TabSpawner
	// SpawnMode reads SUPERVISOR_SPAWN_MODE and `spawn.mode`, the two operator
	// sources a `local` spawn without an explicit `interactive` resolves through.
	// Nil means neither is configured, so the chain falls to the argument and the
	// built-in default only.
	SpawnMode SpawnModeSourcesReader
	// Vaults resolves a headless spawn's `vault` to its directory. Nil means a
	// headless spawn must pass `cwd`.
	Vaults VaultLister
	// VaultAPI lists a vault's task rows, so the resume guard, the restart prompt
	// and the headless model chain read a task's `status:`, `launcher:` and
	// session set from the index instead of opening every task page in every
	// vault. Nil is legal and fails CLOSED: every reader reports the index
	// unavailable rather than "no task claims this session", which is the
	// direction that would authorise a resume it could not verify.
	VaultAPI VaultTaskRows
	// TaskIndex answers "which task does this session hold" from the rows the
	// flagged tick has already read, so a resume does not open every task file in
	// every vault. Nil is legal and falls back to the scan, which is what a daemon
	// whose tick has not run yet does.
	TaskIndex *TaskIndexHolder
	// OwnVault is the vault family this daemon serves. A spawn into another family
	// is refused before any side effect, so a worker cannot be held by a daemon
	// whose manager never queries its parks. The zero value disables the guard.
	OwnVault DaemonVault
	// Tabs types into a tab worker's pane for send_agent_message. Nil means a tab
	// worker cannot be messaged.
	Tabs TabClient
	// PaneJoiner joins a session's pid to its WezTerm pane, so a tab absent from
	// the ledger can still be reached by run_slash_command. Nil disables the
	// fallback, which is correct only for a daemon with no WezTerm.
	PaneJoiner PaneJoiner
	// Now bounds the pane-send readiness and confirmation polls. Nil falls back to
	// the system clock, which is what a test wants to override.
	Now libtime.CurrentDateTimeGetter
	// Sleep waits d or until ctx is done, reporting false when the context ended
	// first. Nil uses a real timer; a test injects a fake so the 120 s
	// manager-tier grace wait runs on a fake clock without sleeping.
	Sleep func(ctx context.Context, d time.Duration) bool
	// ResumeLauncher answers the launcher a restarted session must run, and the
	// rule that chose it, from the page that claims the session. Nil is legal and
	// keeps the vault's worker chain, which is correct only for a unit test: a
	// manager restarted through that chain loses the launcher its page names.
	ResumeLauncher func(ctx context.Context, sessionID, cwd, role string) (launcher, source string, err error)
	// Caps enforces the fleet-wide worker cap, manager cap and start rate before
	// a local spawn — tab or headless — creates anything. Nil disables
	// enforcement, which is correct only for a unit test; the daemon always wires
	// it.
	Caps SpawnCaps
	// Registry resolves a headless worker's session id to the name it registered,
	// which is the address the caller's `SendMessage` takes. Nil means a headless
	// worker's name cannot be resolved, and send_agent_message says so rather than
	// naming a channel the caller cannot address.
	Registry SessionRegistry
	// Locks is the same per-session sequence lock the REST and /mcp faces take.
	// set_agent_permission_mode fails fast on it rather than queuing, so the three
	// faces cannot disagree about whether a change waits or refuses. Nil means the
	// switch refuses, which is correct only for a daemon started without one.
	Locks *SessionLocks
	// PermissionModeLog records every switch. Nil is legal — the switch still
	// lands in the child, and only its audit line is skipped, which the reply
	// reports as `recorded: false`.
	PermissionModeLog PermissionModeLog
	// Open is the open operation this face serves as open_rows. It is the same
	// pkg.OpenSurface POST /api/1.0/open calls, so the two surfaces cannot
	// drift. Nil means open_rows refuses with "open_rows is not wired".
	Open *OpenSurface
	// Census is the per-manager lifecycle census this face serves as
	// manager_census — the same value GET /api/1.0/managers serves. Nil means
	// manager_census refuses with "manager_census is not wired".
	Census ManagerCensus
	// Drive is the unblock drive this face serves as manager_drive — the same
	// value POST /api/1.0/managers/drive serves. Nil means manager_drive refuses
	// with "manager_drive is not wired".
	Drive ManagerDriver
	// Park is the manager park this face serves as manager_park — the same value
	// POST /api/1.0/managers/park serves. Nil means manager_park refuses with
	// "manager_park is not wired".
	Park ManagerParker
	// Scripts runs claude-supervisor's answer-tier probe. A headless worker's
	// permission gates park with the session that spawned it and no other session
	// can release them, so a spawner whose probe reads non-OK opens a worker that
	// dies on the 15-minute deny.
	Scripts ScriptRunner
	// AnswerPathCheck answers whether a session has an answer path, returning the
	// refusal text when it does not. Nil means answerpath.Check — the in-process
	// port of scripts/answer-path-check.py — so the live spawn path spawns no
	// Python. A test sets it to a stub.
	AnswerPathCheck AnswerPathChecker
	// PermissionTierEntries is the manager allowlist the classifier matches. answer_permission
	// refuses an operator-tier park rather than settling it, so a manager cannot breach the
	// SC3 placement control. Empty is the fail-closed reading — nothing is `allowlist` — and
	// the classifier's own `operator` verdicts still refuse.
	PermissionTierEntries []permissiontier.AllowlistEntry
	// TierRefusalRecorder persists an operator-tier refusal against the park it
	// refused, so the timeout denial can name its cause instead of returning the
	// same sentence for a refused park and one that reached nobody. Nil records
	// nothing; the refusal text is unaffected.
	TierRefusalRecorder RefusalRecorder
	// AnswerTier records which manager tier must answer a worker's park and
	// whether the caller is that tier. It is a GATE on the answer path: a caller
	// that is neither the expected tier nor the manager the attention card's
	// current target names is refused. A nil resolver, a probe failure or a
	// cannot-tell verdict is unreadable-owner: the answer is recorded only from a
	// live, registered manager session (goal, topic or fleet) read from local
	// state, never from the parked worker, and refused when that local read fails.
	AnswerTier AnswerTierResolver
	// Runner runs the `vault-cli` bind of a spawned session to its task. Nil means
	// a task-bearing spawn reports a failed bind and writes nothing — the correct
	// degradation for a daemon started without a runner.
	Runner CommandRunner
	// Hold reports whether a session is held, so restart_session refuses a held
	// session before it kills anything. Nil means no check, which is correct only
	// for a daemon started without the hold store.
	Hold KeepaliveHold
	// KillProcess terminates a pid for restart_session. Nil uses SIGTERM, the same
	// signal the script it replaces sent.
	KillProcess func(pid int) error
	// CallerResolver reads a caller's local manager registration and liveness for
	// the answer path (the cannot-tell acceptance and the escalated-target match).
	// Nil uses LocalAnswerCaller — local state that does not need the vault index.
	CallerResolver func(ctx context.Context, callerID string) (AnswerCaller, string)
	// Logf writes the answer-path audit lines (accepted cannot-tell and escalated
	// answers, and refusals). Nil uses log.Printf.
	Logf func(format string, args ...any)
}

// currentDateTime returns the clock the pane polls run on.
func (s *RosterToolServer) currentDateTime() libtime.CurrentDateTimeGetter {
	if s.Now == nil {
		return libtime.NewCurrentDateTime()
	}
	return s.Now
}

// ServeHTTP serves one roster MCP request.
func (s *RosterToolServer) ServeHTTP(resp http.ResponseWriter, req *http.Request) {
	if s.Roster == nil {
		resp.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// The same rebinding guard the Codex face uses: a localhost HTTP server is
	// reachable by any page in the operator's browser through DNS rebinding, and
	// this face reports the fleet.
	if !originAllowed(req) {
		resp.WriteHeader(http.StatusForbidden)
		return
	}
	// The attribution header is read here and enforced by the call that needs it
	// (see callTool). Enforcing it here refused the whole MCP handshake, which took
	// every tool down with it — `tools/list` included, and that one needs no session.
	sessionID := req.Header.Get(SessionHeader)
	switch req.Method {
	case http.MethodPost:
		if !isJSONRequest(req) {
			resp.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		s.handlePost(resp, req, sessionID)
	case http.MethodDelete:
		resp.WriteHeader(http.StatusOK)
	default:
		resp.Header().Set("Allow", "POST, DELETE")
		resp.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handlePost reads one JSON-RPC message and answers it.
func (s *RosterToolServer) handlePost(
	resp http.ResponseWriter,
	req *http.Request,
	sessionID string,
) {
	ctx := req.Context()
	// The spawn caps may PACE a start for up to MaxStartDelay (5 minutes), which
	// outlasts the server's 60-second WriteTimeout. A response written after that
	// deadline never reaches the caller, who then retries — producing the very
	// burst the start rate exists to bound. Same idiom, same reason, as the
	// /commands route and the Codex MCP face.
	if err := clearRosterWriteDeadline(ctx, resp); err != nil {
		writeRPC(resp, nil, nil, &rpcError{Code: -32603, Message: err.Error()})
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxMCPBody+1))
	if err != nil {
		writeRPC(resp, nil, nil, &rpcError{Code: -32700, Message: "read body failed"})
		return
	}
	if len(body) > maxMCPBody {
		resp.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var request rpcRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeRPC(resp, nil, nil, &rpcError{Code: -32700, Message: "parse error"})
		return
	}
	result, rpcErr := s.dispatch(ctx, &request, sessionID)
	// A notification carries no id and is never answered.
	if len(request.ID) == 0 {
		resp.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPC(resp, request.ID, result, rpcErr)
}

// clearRosterWriteDeadline removes the server's WriteTimeout for this response.
//
// Best effort: a recorder under test does not implement deadlines, and refusing
// the call over an unsupported deadline would make the face untestable for no
// gain.
func clearRosterWriteDeadline(ctx context.Context, resp http.ResponseWriter) error {
	if err := http.NewResponseController(resp).SetWriteDeadline(time.Time{}); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		return errors.Wrapf(ctx, err, "clear write deadline failed")
	}
	return nil
}

func (s *RosterToolServer) dispatch(
	ctx context.Context,
	request *rpcRequest,
	sessionID string,
) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		return initializeResult(request.Params), nil
	case "notifications/initialized":
		return nil, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": rosterToolDefinitions()}, nil
	case "tools/call":
		return s.callTool(ctx, request.Params, sessionID)
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + request.Method}
	}
}

func (s *RosterToolServer) callTool(
	ctx context.Context,
	params json.RawMessage,
	sessionID string,
) (any, *rpcError) {
	var body struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &body); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params"}
	}
	// The refusal belongs to the one call that needs a session, not to the
	// handshake: a session-less client keeps its tools and reads this as a failed
	// tool call, which is exactly what it is.
	if _, required := sessionRequiredTools()[ToolName(body.Name)]; required && sessionID == "" {
		return toolResult(ErrSessionRequired.Error(), true), nil
	}
	text, err := s.invoke(ctx, body.Name, body.Arguments, sessionID)
	if err != nil {
		// A failed tool is a successful call carrying isError, so the client can
		// read WHY — a transport error would discard it.
		return toolResult(err.Error(), true), nil
	}
	return toolResult(text, false), nil
}

func (s *RosterToolServer) invoke(
	ctx context.Context,
	name string,
	args json.RawMessage,
	sessionID string,
) (string, error) {
	switch ToolName(name) {
	case ToolSpawnAgent:
		return s.spawnAgent(ctx, args, sessionID)
	case ToolSendAgentMessage:
		return s.sendAgentMessage(ctx, args)
	case ToolRunSlashCommand:
		return s.runSlashCommand(ctx, args)
	case ToolSetGoal:
		return s.setGoal(ctx, args)
	case ToolListAgents:
		return s.listAgents(ctx, args)
	case ToolAgentStatus:
		return s.agentStatus(ctx, args)
	case ToolStopAgent:
		return s.stopAgent(ctx, args, sessionID)
	case ToolSetAgentPermissionMode:
		return s.setAgentPermissionMode(ctx, args, sessionID)
	case ToolAnswerPermission:
		return s.answerPermission(ctx, args, sessionID)
	case ToolAwaitPermission:
		return s.awaitPermission(ctx, args)
	case ToolPendingPermissions:
		return s.pendingPermissions(ctx)
	case ToolReadPushConfig:
		return s.readPushConfig(ctx, args)
	case ToolOpenRows:
		return s.openRows(ctx, args, sessionID)
	case ToolReloadFleet:
		return s.reloadFleet(ctx, args)
	case ToolFleetSlashCommand:
		return s.fleetSlashCommand(ctx, args)
	case ToolFleetSetGoal:
		return s.fleetSetGoal(ctx, args)
	case ToolManagerCensus:
		return s.managerCensus(ctx)
	case ToolManagerDrive:
		return s.managerDrive(ctx, args)
	case ToolManagerPark:
		return s.managerPark(ctx, args)
	case ToolRestartSession:
		return s.restartSession(ctx, args, sessionID)
	default:
		return "", errors.Errorf(ctx, "unknown tool %q", name)
	}
}

// spawnLocalAgent creates a wrapper child and delivers its opening turn.
//
// ⚠️ It is in-process on purpose: the daemon that answers the call is the daemon
// that holds the child, so there is no HTTP hop to itself and no second process
// to keep alive. The child's opening turn is a SEPARATE call because the wrapper
// has no `prompt` field on spawn — a spawn that only creates the child leaves it
// idle, which looks exactly like one that is thinking.
// ShippingPermissionMode is the mode a headless worker runs in when the caller marks
// it `shipping`.
//
// ⚠️ `acceptEdits` and not `bypassPermissions`: it auto-accepts edits and stops the
// auto-mode classifier from gating a routine commit or push, while `permissions.allow`
// and every PreToolUse hook still apply — so `deny-prod-deploy.sh` keeps refusing a prod
// deploy in a shipping worker.
const ShippingPermissionMode = "acceptEdits"

// The values `permission_mode_source` reports, so a caller can tell a mode the
// flag decided from the daemon's default or the resumed session's recorded
// mode. A dropped flag is then visible in the reply.
const (
	PermissionModeSourceShipping = "shipping"
	PermissionModeSourceDefault  = "default"
	PermissionModeSourceLedger   = "ledger"
)

// headlessPermissionMode maps `shipping` to the mode a headless child starts in.
//
// ⚠️ This is the ONLY source of the mode on the headless path: no argument, env var or
// config key can name another, so `bypassPermissions` is unreachable through `spawn_agent`.
func headlessPermissionMode(shipping bool) (mode, source string) {
	if shipping {
		return ShippingPermissionMode, PermissionModeSourceShipping
	}
	return DefaultPermissionMode, PermissionModeSourceDefault
}

// headlessSpawnPermissionMode resolves the mode a headless spawn runs in.
//
// A fresh spawn keeps the `shipping` mapping. A RESUME reads the mode the
// session's spawn-ledger row recorded — patched on every mode switch, so the
// last value wins — instead of reverting to the wrapper default; an explicit
// `shipping` request still wins as the later decision. A missing row or field
// defaults to today's mode with a visible log line, and an unknown or tampered
// value is defaulted, never widened.
func (s *RosterToolServer) headlessSpawnPermissionMode(
	ctx context.Context,
	body spawnAgentArgs,
) (string, string) {
	if body.Shipping {
		return headlessPermissionMode(true)
	}
	if strings.TrimSpace(body.Resume) != "" && s.LedgerLookup != nil {
		row, err := s.LedgerLookup.Lookup(ctx, body.Resume)
		if err != nil {
			log.Printf(
				"WARNING: resume of %s: spawn-ledger lookup failed (%v) — using default permission mode",
				shortSessionID(body.Resume), err,
			)
		} else if row != nil {
			if value := recordedPermissionMode(body.Resume, row.PermissionMode); value != "" {
				return value, PermissionModeSourceLedger
			}
		} else {
			log.Printf(
				"WARNING: resume of %s: no spawn-ledger row — using default permission mode",
				shortSessionID(body.Resume),
			)
		}
	}
	return headlessPermissionMode(false)
}

func (s *RosterToolServer) spawnLocalAgent(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	resolution SpawnModeResolution,
) (string, error) {
	if body.Interactive != nil && *body.Interactive {
		return "", errors.Errorf(
			ctx,
			"interactive spawn is not this slice's surface — a tab worker is spawned and steered by the tab-spawn slice",
		)
	}
	// ⚠️ A task-bearing spawn with no vault cannot bind, and the bind is what makes
	// the task read owned: it writes `claude_session_id` and `status: in_progress`
	// through vault-cli, which needs a vault. Refusing BEFORE startHeadless is the
	// point — the pre-fix behaviour started the child and only then reported a failed
	// bind, leaving a live worker whose task still read `next` and whose open PR read
	// UNOWNED (measured 2026-12-08, `bborbe/claude-supervisor#1232` and `#1229`).
	if strings.TrimSpace(body.Task) != "" && strings.TrimSpace(body.Vault) == "" {
		return "", errors.Errorf(
			ctx,
			"spawn_agent names task %q but no vault, so the task cannot be bound to the "+
				"spawned session — pass `vault` (the vault the task lives in) so the bind "+
				"can write the task's claude_session_id and status",
			body.Task,
		)
	}
	session, mode, modeSource, err := s.startHeadless(ctx, body, sessionID, resolution, true)
	if err != nil {
		return "", err
	}
	reply := map[string]any{
		"agent_id":    session.ID,
		"session_id":  session.ID,
		"state":       string(session.State),
		"cwd":         session.Cwd,
		"mode":        SpawnModeHeadless,
		"mode_source": resolution.Source,
		// ⚠️ Reported because the flag is otherwise unobservable: before this key
		// existed a caller passing `shipping: true` could not tell it had been
		// dropped, and every child started in `auto` regardless. Measured
		// 2026-11-11: 119 of 120 live children in `auto`, none in `acceptEdits`.
		"permission_mode":        mode,
		"permission_mode_source": modeSource,
	}
	// A child exec'd through its launcher passes no --model, so the model it runs
	// on is reported here — the caller's explicit one, else the launcher's own —
	// or a wrong launcher would be indistinguishable from a correct one.
	if session.Launcher != "" {
		reply["launcher"] = session.Launcher
		model := strings.TrimSpace(body.Model)
		if model == "" {
			model = LauncherModel(session.Launcher)
		}
		reply["model"] = model
	}
	// Bind the spawned session to the task the caller named. The bind is optional:
	// a spawn that names no task writes nothing and reports no `bind` key, so a
	// caller that never binds sees no change.
	if bind := s.bindForReply(ctx, body, session.ID); bind != nil {
		reply["bind"] = bind
	}
	return marshalJSON(ctx, reply)
}

// headlessCwd resolves the directory a headless worker runs in.
//
// An explicit `cwd` alone is used as given — the v0.9.0 headless contract. A
// `vault` is resolved to its directory, because once `spawn.mode: headless`
// routes argument-less spawns here, a vault-only call that the tab path would
// have resolved must not land in this daemon's own working directory: that
// default started 27 workers in the wrong repo on 2026-10-03. Neither given is
// refused for the same reason.
func (s *RosterToolServer) headlessCwd(
	ctx context.Context,
	body spawnAgentArgs,
) (string, error) {
	if strings.TrimSpace(body.Vault) == "" {
		if strings.TrimSpace(body.Cwd) == "" {
			return "", errors.Wrapf(
				ctx,
				ErrUnknownVault,
				"a headless spawn requires `cwd` or `vault` — omitting both would run the "+
					"worker in this daemon's own working directory",
			)
		}
		return body.Cwd, nil
	}
	if s.Vaults == nil {
		return "", errors.Errorf(
			ctx,
			"a headless spawn named vault %q but this daemon has no vault lister wired, "+
				"so the vault cannot be resolved to a directory — pass `cwd`",
			body.Vault,
		)
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return "", err
	}
	serverCwd, _ := os.Getwd()
	target, err := ResolveWorkerTarget(ctx, vaults, body.Cwd, body.Vault, serverCwd)
	if err != nil {
		return "", err
	}
	return target.Cwd, nil
}

// terminalTaskStatus reports whether a task status means the work is over.
//
// `hold` and a deferred task are deliberately NOT terminal: a parked or deferred
// worker is exactly what the park-watch resume exists to bring back, so refusing
// those would break the leg this guard protects.
func terminalTaskStatus(status string) bool {
	return status == "completed" || status == "aborted"
}

// IsFinishedPageStatus is terminalTaskStatus for a caller outside this package. It
// reads a task, goal or topic page's status alike.
func IsFinishedPageStatus(status string) bool {
	return terminalTaskStatus(strings.TrimSpace(status))
}

// headlessModel returns the model a headless spawn must pass to the child.
//
// The caller's explicit `model` always wins. Otherwise the task's own
// `launcher:` is read, then the vault's worker launcher — the same chain a tab
// spawn follows, which a headless worker otherwise bypasses completely because
// its child is a bare `claude --print` and the launcher script is never
// executed. Measured 2026-11-09: every headless worker ran on Claude Code's
// default model while every interactive tab read deepseek, because nothing ever
// passed `--model`.
//
// "" means no model could be resolved here; startChild then falls back to
// fallbackModelLauncher's model rather than leaving the child on Claude Code's
// default.
func (s *RosterToolServer) headlessModel(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
) string {
	if model := strings.TrimSpace(body.Model); model != "" {
		return model
	}
	vault, err := s.vaultFor(ctx, body, cwd)
	if err != nil || vault == nil {
		return ""
	}
	if model := TaskLauncherModel(ctx, s.VaultAPI, vault.Name, body.Task); model != "" {
		return model
	}
	launcher, _, err := launcherForVault(ctx, vault)
	if err != nil {
		return ""
	}
	return LauncherModel(launcher)
}

// headlessLauncher returns the absolute path of the launcher a headless child is
// exec'd through, or "" when none resolves.
//
// The chain is the one headlessModel reads: the task's own `launcher:`, then the
// vault's worker_launcher, then its claude_script. Executing the script — rather
// than only parsing its `--model` and `--mcp-config` — is what carries the rest
// of what a launcher sets up: the ANTHROPIC_DEFAULT_*_MODEL exports a subagent's
// `model: sonnet` alias resolves against, the effort, the settings file. A child
// that only borrowed the parsed model sent the literal `claude-sonnet-5-5` for
// every pinned subagent.
//
// "" keeps the bare-`claude` path byte-identical to before: a spawn whose
// launcher cannot be resolved is a degraded worker, not a refused one.
func (s *RosterToolServer) headlessLauncher(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
) string {
	// Already checked executable before the kill. Never fall through from here: a
	// script that vanished since must fail the start, not swap the model.
	if body.Launcher != "" {
		return body.Launcher
	}
	vault, err := s.vaultFor(ctx, body, cwd)
	if err != nil || vault == nil {
		return ""
	}
	if launcher, _ := TaskLauncher(ctx, s.VaultAPI, vault.Name, body.Task); launcher != "" {
		// Validated like a vault launcher: the value is now EXECUTED, not only read.
		if err := validateLauncher(ctx, launcher, "launcher", vault.Name); err == nil {
			if resolved := ExecLauncherPath(launcher); resolved != "" {
				return resolved
			}
		}
		glog.V(2).Infof("headless launcher: task %q launcher %q unusable, trying vault %q", body.Task, launcher, vault.Name)
	}
	launcher, _, err := launcherForVault(ctx, vault)
	if err != nil {
		glog.V(2).Infof("headless launcher: vault %q has none: %v", vault.Name, err)
		return ""
	}
	return ExecLauncherPath(launcher)
}

// headlessMCPConfigs returns the MCP config files a headless spawn must hand its
// child, resolved from the same launcher headlessModel reads.
//
// Without this the child receives ONLY the generated `claude-wrapper` config, so
// every server the vault declares — `supervisor`, `a2a`, `sentry` — is absent. A
// manager that comes up without the supervisor tools cannot open a worker
// headless at all: `/supervisor:open` takes its wezterm fallback, which is a tab
// by construction. Measured 2026-11-11: 33 of 34 tool-less live sessions had
// never loaded the server, against 17 tab sessions that had it because the
// launcher script carries `--mcp-config` itself.
//
// nil rather than a guess: a spawn whose launcher cannot be resolved still opens
// with fewer servers, which is a degraded worker, not a refused one.
func (s *RosterToolServer) headlessMCPConfigs(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
) []string {
	vault, err := s.vaultFor(ctx, body, cwd)
	if err != nil || vault == nil {
		return nil
	}
	if launcher, _ := TaskLauncher(ctx, s.VaultAPI, vault.Name, body.Task); launcher != "" {
		if config := LauncherMCPConfig(launcher); config != "" {
			return []string{config}
		}
	}
	launcher, _, err := launcherForVault(ctx, vault)
	if err != nil {
		return nil
	}
	config := LauncherMCPConfig(launcher)
	if config == "" {
		return nil
	}
	return []string{config}
}

// vaultFor resolves the vault a spawn belongs to: the one it named, else the most
// specific configured vault containing the cwd. nil when neither resolves — a
// spawn with only a cwd outside every vault keeps its default model rather than
// borrowing another vault's launcher.
func (s *RosterToolServer) vaultFor(
	ctx context.Context,
	body spawnAgentArgs,
	cwd string,
) (*Vault, error) {
	if s.Vaults == nil {
		return nil, nil
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return nil, err
	}
	named, err := findVault(ctx, vaults, body.Vault)
	if err != nil || named != nil {
		return named, err
	}
	target, err := resolveByCwd(ctx, vaults, cwd, body.Vault)
	if err != nil {
		return nil, err
	}
	return findVault(ctx, vaults, target.Vault)
}

// awaitPermission waits for a park to be settled, or returns a null answer.
//
// A null answer is a quiet window, not an error: the park may still be open, and
// a caller that treats a timeout as failure would re-ask a question already
// pending.
func (s *RosterToolServer) awaitPermission(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var body struct {
		AgentID        string `json:"agent_id"`
		RequestID      string `json:"request_id"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	if s.Supervisor == nil {
		return "", errors.Errorf(ctx, "await_permission is not wired")
	}
	requestID := body.RequestID
	if requestID == "" {
		session, err := s.Supervisor.Get(ctx, body.AgentID)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "read agent %s", body.AgentID)
		}
		if session.Question == nil {
			return marshalJSON(ctx, map[string]any{"answered": false, "answer": nil})
		}
		requestID = session.Question.RequestID
	}
	timeout := time.Duration(body.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	// Bounded: the wait holds a request goroutine, and the caller names the
	// number. A park's own window is the policy timeout, so waiting past it only
	// holds a connection open for a gate that has already been decided.
	if timeout > maxAwaitPermission {
		timeout = maxAwaitPermission
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		pending, err := s.Supervisor.PollAnswer(ctx, requestID)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "poll answer failed")
		}
		if pending.Answered {
			return marshalJSON(ctx, map[string]any{
				"answered":   true,
				"request_id": requestID,
				"behavior":   pending.Answer.Behavior,
				"answers":    pending.Answer.Answers,
				"message":    pending.Answer.Message,
			})
		}
		select {
		case <-ctx.Done():
			return marshalJSON(ctx, map[string]any{"answered": false, "answer": nil})
		case <-time.After(250 * time.Millisecond):
		}
	}
	return marshalJSON(ctx, map[string]any{"answered": false, "request_id": requestID, "answer": nil})
}

// pendingPermissions lists every park this process holds.
func (s *RosterToolServer) pendingPermissions(ctx context.Context) (string, error) {
	if s.Supervisor == nil {
		return "", errors.Errorf(ctx, "pending_permissions is not wired")
	}
	sessions, err := s.Supervisor.List(ctx)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "list sessions failed")
	}
	rows := make([]map[string]any, 0, len(sessions))
	seen := make(map[string]struct{}, len(sessions))
	// localRequests maps a session to the request id its in-process park names,
	// so the store loop does not list the same park a second time.
	localRequests := make(map[string]string, len(sessions))
	for index := range sessions {
		if sessions[index].Question == nil {
			continue
		}
		row := map[string]any{
			"agent_id":   sessions[index].ID,
			"request_id": sessions[index].Question.RequestID,
			"tool":       sessions[index].Question.ToolName,
			"kind":       string(sessions[index].Question.Kind),
			"cwd":        sessions[index].Cwd,
		}
		// The command (or file path) is what a manager needs to answer a park
		// without a second agent_status read: the entry names only the tool, so
		// without it the manager allows or denies blind. Only the identifying
		// input is surfaced — a Write's content is never included — so a park can
		// be judged without dumping the payload. Indexing a nil Input is safe
		// (the zero value and ok=false), so a park with no input still lists.
		if command, ok := sessions[index].Question.Input["command"].(string); ok && command != "" {
			row["command"] = command
		}
		if path, ok := sessions[index].Question.Input["file_path"].(string); ok && path != "" {
			row["file_path"] = path
		}
		rows = append(rows, row)
		seen[sessions[index].ID] = struct{}{}
		localRequests[sessions[index].ID] = sessions[index].Question.RequestID
	}
	// The store is the second source for "is a park open". A park held by a
	// daemon this process does not own — a branch-session manager — never
	// appears in Supervisor.List, so without this read the manager that owns the
	// work reads an empty gate list while its worker waits. One predicate, one
	// source per park class: the local rows above stay authoritative for this
	// daemon's own parks, and the store supplies the rest. Nothing is copied.
	//
	// ⚠️ A store read that fails is an ERROR, never an empty list: "unreadable"
	// and "no parks" must not render alike, or a manager is told a gate does not
	// exist when the truth is that it could not be checked.
	if s.OpenCards != nil {
		readCtx, cancel := context.WithTimeout(ctx, pendingStoreTimeout)
		defer cancel()
		openIDs, err := s.OpenCards.OpenSessionIDs(readCtx)
		if err != nil {
			return "", errors.Wrapf(
				ctx, err, "attention store unreadable — pending_permissions is unknown, not empty",
			)
		}
		// ⚠️ A worker can hold more than one open permission request (its own
		// park plus a helper's). The producer-id set above collapses them into
		// one row with no request id, so a manager cannot tell which park it is
		// answering — and answer_permission refuses the pair as ambiguous. List
		// each open permission card as its own row with its request id, tool and
		// command; the plain store-open rows below cover the non-permission cards
		// and any producer whose cards could not be listed.
		listedByCard := map[string]struct{}{}
		if lister, ok := s.OpenCards.(interface {
			OpenCards(context.Context) ([]BoardItem, error)
		}); ok {
			cards, listErr := lister.OpenCards(readCtx)
			if listErr != nil {
				return "", errors.Wrapf(
					ctx, listErr, "attention store unreadable — pending_permissions is unknown, not empty",
				)
			}
			for _, card := range cards {
				if card.AnswerMechanism != "permission" {
					continue
				}
				subject := subjectSessionID(card)
				if !isSessionID(subject) {
					continue
				}
				if localRequestID, ok := localRequests[subject]; ok &&
					(card.RequestID == "" || card.RequestID == localRequestID) {
					continue
				}
				rows = append(rows, storePermissionRow(subject, card))
				listedByCard[subject] = struct{}{}
			}
		}
		for id := range openIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			if _, ok := listedByCard[id]; ok {
				continue
			}
			// Only a session-shaped producer can be a pending permission. The
			// store's open set also carries ack/condition reports the daemon
			// itself posts — `fleet-pusher-watch`, `claude-wrapper-vault-probe`,
			// `claude-wrapper-stalled-row` — whose producer id is a static
			// string, not a session. Emitting those would put pseudo-agent rows
			// in every manager's gate list for a routine input.
			if !isSessionID(id) {
				continue
			}
			rows = append(rows, map[string]any{
				"agent_id": id,
				"source":   "attention-store",
				"kind":     "store-open",
			})
		}
	}
	return marshalJSON(ctx, rows)
}

// storePermissionRow renders one open permission card as a pending_permissions
// row: the card's own request id, item id, tool and identifying detail, so a
// manager holding two open requests for one worker can tell them apart.
func storePermissionRow(agentID string, card BoardItem) map[string]any {
	row := map[string]any{
		"agent_id":   agentID,
		"request_id": card.RequestID,
		"item_id":    card.ItemID,
		"source":     "attention-store",
		"kind":       "store-open",
	}
	tool, detail := splitPermissionPayload(card.Payload)
	if tool != "" {
		row["tool"] = tool
	}
	switch tool {
	case "Bash":
		if detail != "" {
			row["command"] = detail
		}
	case "Write", "Edit", "MultiEdit", "Read":
		if detail != "" {
			row["file_path"] = detail
		}
	}
	return row
}

// splitPermissionPayload splits a permission card payload `<Tool>: <detail>`
// into its tool and detail halves.
func splitPermissionPayload(payload string) (string, string) {
	tool, detail, ok := strings.Cut(payload, ": ")
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(tool), detail
}

// pendingStoreTimeout bounds the attention-store read inside pending_permissions
// so a slow or down store cannot hang a manager's gate-list poll.
const pendingStoreTimeout = 750 * time.Millisecond

// isSessionID reports whether id has the shape of a session UUID (8-4-4-4-12
// hex). A card's producer id is a session when the card is a park, but a static
// string when it is an ack/condition report (`fleet-pusher-watch`,
// `claude-wrapper-stalled-row`, ...). Only a session-shaped producer can be a
// pending permission, so this is what keeps a routine report out of a manager's
// gate list.
func isSessionID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, r := range id {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

// readPushConfig reads a worker's push config back from the worker itself.
//
// The A2A manager owns the gate and the call: this method only decodes the
// argument and refuses a daemon that was started without a controller, so a
// caller gets a named reason rather than an empty list that would read as "the
// worker holds nothing".
func (s *RosterToolServer) readPushConfig(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var body agentArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	if s.A2A == nil {
		return "", errors.Errorf(
			ctx, "read_push_config is not wired — this daemon was started without an A2A controller",
		)
	}
	result, err := s.A2A.ReadPushConfig(ctx, body.AgentID)
	if err != nil {
		return "", err
	}
	return marshalJSON(ctx, result)
}

// listAgentsArgs are the arguments list_agents accepts.
type listAgentsArgs struct {
	// Compact omits each row's last_message. The ownership fields — label,
	// session_id, session_status — are kept, so a caller that only asks "who
	// owns this task" pays for the roster without the last assistant message.
	Compact bool `json:"compact"`
}

func (s *RosterToolServer) listAgents(ctx context.Context, args json.RawMessage) (string, error) {
	var body listAgentsArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &body); err != nil {
			return "", errors.Wrapf(ctx, err, "decode arguments failed")
		}
	}
	rows, err := s.Roster.List(ctx)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "list agents failed")
	}
	// The A2A workers this daemon created are appended to the roster: they have
	// no local child and no ledger row of their own, so the only place a caller
	// can see them is here.
	combined := make([]any, 0, len(rows))
	for _, row := range rows {
		if body.Compact {
			compact, err := compactAgentRow(ctx, row)
			if err != nil {
				return "", errors.Wrapf(ctx, err, "compact roster row %s failed", row.SessionID)
			}
			combined = append(combined, compact)
			continue
		}
		combined = append(combined, row)
	}
	if s.A2A != nil {
		for _, agent := range s.A2A.List() {
			combined = append(combined, agent.View(s.A2A.Registry))
		}
	}
	return marshalJSON(ctx, combined)
}

// compactAgentRow is one roster row with its last_message field removed.
//
// The row is marshalled and decoded into a field map rather than rebuilt from a
// second struct, so a field added to AgentRow later is carried here too and the
// compact row can never drift from the full one. last_message is the whole
// saving: every other field is kept.
func compactAgentRow(ctx context.Context, row AgentRow) (map[string]json.RawMessage, error) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal roster row failed")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, errors.Wrapf(ctx, err, "unmarshal roster row failed")
	}
	delete(fields, "last_message")
	return fields, nil
}

type agentArgs struct {
	AgentID string `json:"agent_id"`
}

func (s *RosterToolServer) agentStatus(ctx context.Context, args json.RawMessage) (string, error) {
	var body agentArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	if agent := s.a2aAgent(ctx, body.AgentID); agent != nil {
		return marshalJSON(ctx, agent.View(s.A2A.Registry))
	}
	row, err := s.Roster.Get(ctx, body.AgentID)
	if err != nil {
		return "", err
	}
	return marshalJSON(ctx, row)
}

// stopAgent stops a session this wrapper spawned.
//
// The ownership boundary is the point rather than a limitation: the wrapper holds
// its own children's stdin, which is what makes stopping them meaningful. A
// session spawned elsewhere has no such handle here, so the call is refused with
// the reason instead of signalling a process this daemon does not own.
func (s *RosterToolServer) stopAgent(
	ctx context.Context,
	args json.RawMessage,
	sessionID string,
) (string, error) {
	var body agentArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	// An A2A worker is stopped on its controller, keyed on worker id — a task can
	// be respawned after its first worker died, so the task name is not a handle.
	if agent := s.a2aAgent(ctx, body.AgentID); agent != nil {
		if err := s.A2A.Stop(ctx, agent.AgentID); err != nil {
			return "", err
		}
		return marshalJSON(ctx, map[string]string{
			"agent_id": agent.AgentID,
			"state":    "stopped",
		})
	}
	row, err := s.Roster.Get(ctx, body.AgentID)
	if err != nil {
		return "", err
	}
	if row.Unlisted {
		// An unlisted row carries liveness and nothing else: there is no child
		// here to signal, and stopping one is the same boundary as the rehydrated
		// case — the daemon cannot stop what it does not hold.
		return "", errors.Wrapf(
			ctx, ErrAgentNotOwned,
			"stop_agent acts only on a session this wrapper spawned; %s is live on the "+
				"heartbeat endpoint but is not one this daemon holds, so there is no child to stop "+
				"— let it exit, or close its pane",
			body.AgentID,
		)
	}
	if row.Rehydrated {
		return "", errors.Wrapf(
			ctx, ErrAgentNotOwned,
			"stop_agent acts only on a session this wrapper spawned; %s is not one "+
				"(it was adopted from the ledger). Tab and cluster workers are out of this slice's reach",
			body.AgentID,
		)
	}
	if s.Supervisor == nil {
		return "", errors.Errorf(ctx, "stop_agent is not wired")
	}
	if err := s.Supervisor.Stop(ctx, row.SessionID); err != nil {
		return "", errors.Wrapf(ctx, err, "stop agent %q failed", body.AgentID)
	}
	s.recordStop(ctx, row, sessionID)
	return marshalJSON(ctx, map[string]string{
		"agent_id": body.AgentID,
		"state":    "stopped",
	})
}

// switchablePermissionModes is the closed set set_agent_permission_mode accepts.
//
// ⚠️ Exactly two values, matched case-sensitively, and deliberately not more:
//   - `acceptEdits` stops the auto-mode classifier from gating an edit, a commit or
//     a push, while `permissions.allow` and every PreToolUse hook still apply — so
//     `deny-prod-deploy.sh` keeps refusing a prod deploy in a switched worker.
//   - `auto` is what every headless child starts in, so a worker switched away from
//     it must be switchable back.
//
// `bypassPermissions` stays out because it lifts the permission-prompt path
// entirely — no park, no policy consult, nothing for the operator to see — and a
// manager is itself a model session. `plan` stalls a worker that has to ship,
// `dontAsk` silently denies everything outside the allow-list, and `default`
// parks every tool for the manager. The cap is the operator's decision of
// 2026-11-11.
var switchablePermissionModes = []string{ShippingPermissionMode, "auto"}

// allowedSwitchablePermissionMode reports whether a caller-supplied mode is one
// this tool may hand to a child.
func allowedSwitchablePermissionMode(mode string) bool {
	return slices.Contains(switchablePermissionModes, mode)
}

// setAgentPermissionMode switches a RUNNING local headless worker's permission
// mode.
//
// ⚠️ Why this exists: the documented remedy for an auto-mode classifier denial is
// "switch to accept edits (Shift+Tab)", and a headless worker has no pane, so the
// remedy is unperformable. Between 2026-11-05 and 2026-11-11 the attention store
// logged 131 Shift+Tab closer lines, each an operator card nobody could act on.
// The daemon already switches a running child's mode through the SDK control
// request on its `/mcp` face; managers bind `/supervisor/mcp`, so this is the same
// capability on the face the people who need it actually hold.
//
// The mode is checked BEFORE any lookup, so a crafted value never reaches the
// child whatever the target turns out to be.
func (s *RosterToolServer) setAgentPermissionMode(
	ctx context.Context,
	args json.RawMessage,
	callerSessionID string,
) (string, error) {
	var body struct {
		AgentID string `json:"agent_id"`
		Mode    string `json:"mode"`
	}
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	if !allowedSwitchablePermissionMode(body.Mode) {
		return "", errors.Errorf(
			ctx,
			"permission mode %q is not switchable through this tool — the only modes it sets are "+
				"%s. `bypassPermissions` is unreachable on purpose: it lifts every approval gate on "+
				"another model session, and `acceptEdits` already stops the auto-mode classifier",
			body.Mode,
			strings.Join(switchablePermissionModes, ", "),
		)
	}
	session, err := s.switchableSession(ctx, body.AgentID)
	if err != nil {
		return "", err
	}
	if s.Locks == nil {
		return "", errors.Errorf(ctx, "permission mode change is not wired")
	}
	// TryAcquire, not Acquire: a compaction can hold the lock for minutes, and the
	// REST route fails fast with 409 for exactly that reason. The three faces must
	// not disagree about whether a change queues or refuses.
	release, ok := s.Locks.TryAcquire(session.ID)
	if !ok {
		return "", errors.Errorf(ctx, "session %q is running a sequence", session.ID)
	}
	defer release()
	// Read BEFORE the call: the reply reports what the session held, and after a
	// switch the daemon's own listing already holds the new value.
	previous := session.PermissionMode
	var reported string
	ledgerRecorded := false
	ledgerWriteFailed := false
	if recorder, ok := s.Supervisor.(PermissionModeLedgerRecorder); ok {
		reported, ledgerRecorded, ledgerWriteFailed, err = recorder.SetPermissionModeRecorded(
			ctx, session.ID, body.Mode,
		)
	} else {
		reported, err = s.Supervisor.SetPermissionMode(ctx, session.ID, body.Mode)
	}
	if err != nil {
		return "", errors.Wrapf(ctx, err, "switch permission mode failed")
	}
	recorded := s.recordPermissionModeChange(
		ctx, session.ID, callerSessionID, previous, body.Mode, reported,
	)
	reply := map[string]any{
		"agent_id": session.ID,
		// ⚠️ The child's own answer, never the request echoed back: a child that
		// refused the mode must not read as a success, and a child that answered a
		// different mode must be visible.
		"permission_mode": reported,
		"previous_mode":   previous,
		"requested":       body.Mode,
		"recorded":        recorded,
		// ledger_recorded reports whether the spawn-ledger row carries the
		// switched mode — the value a resume reads. It is false when no ledger is
		// wired or the row still names another mode; ledger_warning is set ONLY
		// when a real write failed (never for an unconfigured ledger or an
		// empty/unknown mode, which are not write failures).
		"ledger_recorded": ledgerRecorded,
	}
	if ledgerWriteFailed {
		reply["ledger_warning"] = "the permission mode could not be recorded on the spawn ledger — " +
			"a resume could use the old mode"
	}
	return marshalJSON(ctx, reply)
}

// switchableSession returns the held child a mode switch may target, or the
// refusal naming the route that applies to the target it actually is.
//
// The ownership boundary is the point rather than a limitation: this daemon holds
// a headless child's stdin, which is what makes a mode change reach it. A tab
// worker's mode belongs to its pane, and a cluster worker's is fixed at spawn.
func (s *RosterToolServer) switchableSession(
	ctx context.Context,
	agentID string,
) (*Session, error) {
	if agent := s.a2aAgent(ctx, agentID); agent != nil {
		return nil, errors.Errorf(
			ctx,
			"set_agent_permission_mode acts on a local headless worker only — %s is a cluster "+
				"(A2A) worker, whose permission mode is fixed at spawn; respawn it with "+
				"`shipping: true` to start it in %s",
			agentID,
			ShippingPermissionMode,
		)
	}
	if s.Supervisor == nil {
		return nil, errors.Errorf(ctx, "set_agent_permission_mode is not wired")
	}
	session, err := s.Supervisor.Get(ctx, agentID)
	if err != nil {
		if !errors.Is(err, ErrSessionNotFound) {
			return nil, errors.Wrapf(ctx, err, "read agent %s", agentID)
		}
		return nil, s.refuseUnheldSwitchTarget(ctx, agentID)
	}
	if session.State == StateExited {
		return nil, errors.Errorf(
			ctx,
			"set_agent_permission_mode acts on a local headless worker only — %s has exited, so "+
				"there is no child to switch; respawn it with `shipping: true`",
			agentID,
		)
	}
	// Defensive: the supervisor only spawns headless children, so an interactive
	// session here would mean an adopted tab. Its mode is its pane's, not ours.
	if session.Mode == SpawnModeInteractive {
		return nil, errors.Errorf(
			ctx,
			"set_agent_permission_mode acts on a local headless worker only — %s is a tab worker, "+
				"whose permission mode belongs to its pane; switch it there with Shift+Tab",
			agentID,
		)
	}
	return session, nil
}

// refuseUnheldSwitchTarget names the route that applies to a target this daemon
// holds no child for.
//
// The ledger is what separates the three cases: an `interactive` row is a tab
// worker, any other row is a worker spawned elsewhere (cluster, or a headless
// child of a previous daemon process), and no row at all means the id names
// nothing here.
func (s *RosterToolServer) refuseUnheldSwitchTarget(
	ctx context.Context,
	agentID string,
) error {
	if s.Ledger != nil {
		rows, err := s.Ledger.Rows(ctx)
		if err != nil {
			log.Printf(
				"WARNING: the ledger could not be read (%v) — refusing %q as an unknown target",
				err,
				agentID,
			)
		}
		for _, row := range rows {
			if row.SessionID != agentID && row.AgentID != agentID {
				continue
			}
			if row.Mode == SpawnModeInteractive {
				return errors.Errorf(
					ctx,
					"set_agent_permission_mode acts on a local headless worker only — %s is a tab "+
						"worker, whose permission mode belongs to its pane; switch it there with "+
						"Shift+Tab",
					agentID,
				)
			}
			return errors.Errorf(
				ctx,
				"set_agent_permission_mode acts on a local headless worker only — %s is a %s "+
					"worker this daemon holds no child for, so there is no stdin to switch; "+
					"respawn it headless with `shipping: true` to start it in %s",
				agentID,
				row.Mode,
				ShippingPermissionMode,
			)
		}
	}
	return errors.Errorf(
		ctx,
		"set_agent_permission_mode acts on a local headless worker only — %s names no worker on "+
			"this daemon",
		agentID,
	)
}

// recordPermissionModeChange appends the audit line and reports whether it landed.
//
// A failed write does not undo the switch: it has already reached the child, and
// a mode nobody recorded is still the mode the worker holds. The reply carries
// `recorded: false` and the daemon log gets one line, so the gap is visible
// rather than implied to be absent.
//
// The spawn-ledger row is patched with the child's reported mode so a later
// resume reads the switched value — the last value wins — instead of the
// spawn-time one. The patch is best-effort like the audit line: a failed patch
// is logged and never undoes a switch that already reached the child.
func (s *RosterToolServer) recordPermissionModeChange(
	ctx context.Context,
	agentID string,
	callerSessionID string,
	from string,
	requested string,
	to string,
) bool {
	if s.PermissionModeLog == nil {
		return false
	}
	if err := s.PermissionModeLog.Write(ctx, PermissionModeChange{
		AgentID:         agentID,
		CallerSessionID: callerSessionID,
		From:            from,
		Requested:       requested,
		To:              to,
	}); err != nil {
		log.Printf(
			"WARNING: permission mode change record for %s could not be written: %v",
			agentID,
			err,
		)
		return false
	}
	return true
}

// spawnAgentArgs is every argument a spawn call may carry.
type spawnAgentArgs struct {
	Target string `json:"target"`
	Task   string `json:"task"`
	Vault  string `json:"vault"`
	// Cwd and Label are the local-tab arguments. Cwd is deliberately separate from
	// Vault: a tab may run in a subdirectory of its vault, and the launcher still
	// comes from the vault.
	Cwd    string `json:"cwd"`
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	// Resume is the full session id of the conversation to continue, or empty
	// for a fresh one. A boolean `"resume": true` fails to decode, so a caller
	// that cannot name the conversation is refused instead of silently handed
	// a new one.
	Resume      string            `json:"resume"`
	Policy      string            `json:"policy"`
	Interactive *bool             `json:"interactive"`
	WindowID    string            `json:"window_id"`
	Role        string            `json:"role"`
	Env         map[string]string `json:"env"`
	Shipping    bool              `json:"shipping"`
	// AllowedTools is the tool allowlist the child is spawned with
	// (`--allowedTools`), recorded on the spawn-ledger row so a resume restores
	// it. Empty leaves the flag off, the behaviour every spawn without it had.
	AllowedTools []string `json:"allowed_tools,omitempty"`
	// OperatorNamed is the CALLER's assertion that the operator named this task
	// by hand — the exemption that lets one task open between the soft and hard
	// caps. Never inferred here; absent means an ordinary spawn.
	OperatorNamed bool `json:"operator_named"`
	// AllowRule2Override lifts the Rule 2 headless-manager refusal for the one
	// caller that may cross it: an explicit operator restart_session with a mode
	// override. It is never decoded from the wire — `json:"-"` — so no MCP caller
	// can set it by sending an argument.
	AllowRule2Override bool `json:"-"`
	// Launcher is the script a restart already resolved from the session's own
	// page. Never decoded from the wire: the value is executed.
	Launcher string `json:"-"`
	// PreflightDone says the caller already ran headlessPreflight (a restart runs
	// it before killing the target, so a refused resume cannot leave a dead
	// session). startHeadless then skips the guards and the slot reservation.
	PreflightDone bool `json:"-"`
	// ExcludeFromCensus names a session id the cap census leaves out — the restart
	// target, still live at preflight time and about to be killed and replaced by
	// the resumed session, so it must not occupy a slot against itself. It is never
	// decoded from the wire — `json:"-"` — so no MCP caller can set it.
	ExcludeFromCensus string `json:"-"`
}

// spawnAgent creates a worker on an a2a-worker-controller, in a WezTerm tab, or
// headless in this daemon.
//
// Dispatch is by TARGET, then by MODE. An A2A target (`docker`, `k8s`,
// `k8s:<cluster>`) creates a worker on a controller. An absent or `local` target
// resolves its mode through ResolveSpawnMode — explicit `interactive`, then
// SUPERVISOR_SPAWN_MODE, then `spawn.mode` in the config file, then the
// `interactive` default — and opens a tab under the vault's cc-* launcher or an
// in-process headless worker accordingly.
func (s *RosterToolServer) spawnAgent(
	ctx context.Context,
	args json.RawMessage,
	sessionID string,
) (string, error) {
	var body spawnAgentArgs
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if !a2a.IsTarget(ctx, body.Target) {
		return s.spawnLocalTarget(ctx, body, sessionID)
	}
	if s.A2A == nil {
		return "", errors.Errorf(
			ctx,
			"spawn_agent is not wired: no A2A controller configuration was loaded, so no "+
				"worker could be created. Set `a2a.url` and a controller token",
		)
	}
	// The node's `spawnA2AWorker` checks the worker cap and the start rate too: a
	// cluster worker is a different SHAPE of worker, not a different population.
	// The manager cap stays local-only, as it is there.
	reservation, err := s.enforceWorkerCaps(ctx, body, "")
	if err != nil {
		return "", err
	}
	agent, err := s.A2A.Spawn(ctx, a2a.SpawnArgs{
		Target:      body.Target,
		Task:        body.Task,
		Vault:       body.Vault,
		Prompt:      body.Prompt,
		Resume:      body.Resume != "",
		Policy:      body.Policy,
		Interactive: body.Interactive,
		WindowID:    body.WindowID,
		Role:        body.Role,
		Env:         body.Env,
		Shipping:    body.Shipping,
	})
	if err != nil {
		releaseReservation(s.Caps, reservation)
		return "", err
	}
	view := agent.View(s.A2A.Registry)
	// ⚠️ Deliberately NOT bound. `agent_id`/`worker_id` are the A2A controller's
	// own handles; the census's live set is keyed on the session id from the
	// registry and heartbeat store, so binding to either would never match and the
	// reservation would sit until expiry while looking released. The A2A path also
	// writes no local ledger row, so this reservation is its ONLY accounting —
	// leaving it unbound is what counts the worker, and the window is its bound.
	return marshalJSON(ctx, view)
}

// sendAgentMessage sends one further turn to an existing A2A worker.
func (s *RosterToolServer) sendAgentMessage(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var body struct {
		AgentID string `json:"agent_id"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	// A tab worker has a pane and no A2A record, so it is resolved first: falling
	// through to A2A would report it as unknown and never type into its tab.
	if handled, response, err := s.sendToTabPane(ctx, body.AgentID, body.Text); handled {
		return response, err
	}
	if s.A2A == nil {
		return "", errors.Errorf(ctx, "send_agent_message is not wired")
	}
	result, err := s.A2A.SendMessage(ctx, body.AgentID, body.Text)
	if err != nil {
		return "", err
	}
	return marshalJSON(ctx, map[string]any{
		"agent_id":   body.AgentID,
		"state":      result.State,
		"context_id": result.ContextID,
		"reply":      result.Reply,
	})
}

// spawnLocalTarget serves the `local` spawn: a WezTerm tab under a vault's cc-*
// launcher, or the in-process headless worker, as ResolveSpawnMode decides.
//
// Any other target is refused by name rather than guessed at: a worker created
// somewhere the caller did not ask for is discovered only by noticing it.
func (s *RosterToolServer) spawnLocalTarget(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
) (string, error) {
	switch body.Target {
	case "", "local":
	default:
		return "", errors.Errorf(
			ctx,
			"spawn_agent with target %q is not available in this daemon: the targets "+
				"are `local` (a WezTerm tab or a headless worker), `docker`, `k8s` and "+
				"`k8s:<cluster>`",
			body.Target,
		)
	}
	// The mode goes through the node's FULL chain (`resolveSpawnMode`): the
	// explicit `interactive` argument, then SUPERVISOR_SPAWN_MODE, then
	// `spawn.mode` in the config file, then the `interactive` default. An earlier
	// port honoured only the argument and the default, so an operator's
	// `spawn.mode: headless` opened every argument-less spawn as a tab.
	resolution, err := s.resolveSpawnMode(ctx, body.Interactive)
	if err != nil {
		return "", err
	}
	if resolution.Mode == SpawnModeHeadless {
		return s.spawnLocalAgent(ctx, body, sessionID, resolution)
	}
	return s.spawnTabAgent(ctx, body, sessionID, resolution)
}

// spawnTabAgent opens a WezTerm tab worker under the vault's cc-* launcher.
func (s *RosterToolServer) spawnTabAgent(
	ctx context.Context,
	body spawnAgentArgs,
	sessionID string,
	resolution SpawnModeResolution,
) (string, error) {
	// Matrix Rule 2: an agent is headless always. Checked on the RESOLVED role
	// (an empty role is DefaultRole, i.e. agent) and here, after the mode has
	// resolved to a tab, so it fires whatever chose the tab — the argument,
	// SUPERVISOR_SPAWN_MODE, spawn.mode or the built-in default — and before
	// enforceCaps, so a refused call never reserves a start slot.
	if err := RefuseAgentTab(ctx, body.Role); err != nil {
		return "", err
	}
	if s.Spawner == nil {
		return "", errors.Errorf(
			ctx,
			"spawn_agent is not wired: this daemon has no tab spawner, so no local "+
				"worker could be opened",
		)
	}
	// Arguments the tab path cannot honour are REFUSED, never dropped: the tab
	// launches a `cc-*` script, which is never handed `--resume` or a policy, so
	// accepting either would do real work and then discard what was asked for.
	if body.Resume != "" {
		return "", errors.Errorf(
			ctx,
			"`resume` reaches a headless worker only — the tab path launches the cc-* "+
				"launcher, which is not handed the flag, so the call would open a fresh "+
				"conversation while you believed it continued one",
		)
	}
	if body.Policy != "" {
		return "", errors.Errorf(
			ctx,
			"`policy` reaches a headless worker only — a tab worker answers its own "+
				"prompts in its own tab, so the server never sees them and a policy "+
				"handed to one would never be consulted",
		)
	}
	if body.Shipping {
		return "", errors.Errorf(
			ctx,
			"`shipping` needs the server to set the worker's permission mode, which "+
				"this slice does not do for a tab — omit it",
		)
	}
	if err := ValidateTabEnv(ctx, body.Env); err != nil {
		return "", err
	}
	// The schema cannot say "required for a tab, optional for headless", so it says
	// optional and this refusal carries the tab's requirement — clearer than the
	// spawner's generic "invalid spawn options", and it names the headless escape.
	if strings.TrimSpace(body.Prompt) == "" {
		return "", errors.Errorf(
			ctx,
			"a local tab spawn requires `prompt` — the tab launches with it as the "+
				"worker's first turn. Pass `interactive: false` for a headless worker "+
				"that may start idle",
		)
	}
	windowID, err := parseWindowID(ctx, body.WindowID)
	if err != nil {
		return "", err
	}
	reservation, err := s.enforceCaps(ctx, body, SpawnModeInteractive)
	if err != nil {
		return "", err
	}
	result, err := s.Spawner.Spawn(ctx, TabSpawnRequest{
		Prompt:           body.Prompt,
		Label:            body.Label,
		Cwd:              body.Cwd,
		Vault:            body.Vault,
		Role:             body.Role,
		Env:              body.Env,
		WindowID:         windowID,
		SpawnerSessionID: sessionID,
		ModeSource:       resolution.Source,
	})
	if err != nil {
		releaseReservation(s.Caps, reservation)
		return "", err
	}
	// Bound so the census releases the reservation once the tab's session is live.
	bindReservation(s.Caps, reservation, result.SessionID)
	return marshalJSON(ctx, result)
}

// enforceCaps runs the fleet-wide caps, then reserves a start slot.
//
// It sits after every cheap argument refusal and immediately before the spawn's
// first side effect, on both local paths: a refusal after a tab opened would
// leave an orphan pane the caller never learns about, and a start slot consumed
// by a call that was never going to spawn would charge the next legitimate start
// for an argument typo.
//
// The worker cap applies to every spawn, managers included — the node's order —
// and the manager cap is consulted only for an explicit `role: manager`.
//
// ⚠️ `mode` is the RESOLVED mode, not the argument: `spawn.mode: headless` in the
// config routes an argument-less spawn here as headless, and charging that spawn
// to the interactive sub-cap would leave the headless cap unbindable on exactly
// the path the 2026-11-10 storm grew.
func (s *RosterToolServer) enforceCaps(
	ctx context.Context,
	body spawnAgentArgs,
	mode string,
) (string, error) {
	var manager func(ctx context.Context) (kind string, roots []string)
	if strings.TrimSpace(body.Role) == RoleManager {
		manager = func(ctx context.Context) (string, []string) {
			// One vault read for both halves: `vaultRoots` shells `vault-cli config
			// list`, and asking it twice for one spawn would pay that subprocess twice.
			roots := s.vaultRoots(ctx)
			return ManagerKindForLabel(body.Label, roots, FileExists), roots
		}
	}
	return enforceSpawnCapsExcluding(
		ctx, s.Caps, mode, manager, body.OperatorNamed, body.ExcludeFromCensus,
	)
}

// enforceWorkerCaps runs the worker cap and reserves a start slot.
//
// Shared with the A2A path, which the node holds to these two and not to the
// manager cap. The mode is empty there on purpose: a container worker is neither
// a local tab nor a local headless process, so only the worker total and the
// session backstop apply.
func (s *RosterToolServer) enforceWorkerCaps(
	ctx context.Context,
	body spawnAgentArgs,
	mode string,
) (string, error) {
	if s.Caps == nil {
		return "", nil
	}
	// checkMode is the caller's resolved mode; reserveMode names the population the
	// reservation belongs to. For the A2A path checkMode is "" (no mode sub-cap
	// applies) but the reservation must still be charged to `a2a`, not to the
	// interactive sub-cap it would otherwise fall into.
	reserveMode := mode
	if reserveMode == "" {
		reserveMode = "a2a"
	}
	reservation, err := admitWorker(ctx, s.Caps, mode, reserveMode, body.OperatorNamed, "")
	if err != nil {
		return "", err
	}
	if err := s.Caps.ReserveStart(ctx); err != nil {
		releaseReservation(s.Caps, reservation)
		return "", err
	}
	return reservation, nil
}

// vaultRoots returns the configured vault directories, or nil when the list
// cannot be read.
//
// ⚠️ The kind is classified from the SAME roots (`ManagerKindForLabel`), by the
// rule the live count uses, so a manager cannot be counted under one cap and
// opened under another. An unreadable vault list degrades to no roots, which
// classifies the manager `unresolved`: it still answers to the manager cap and
// the session cap, and refusing to spawn over a vault-list failure would be a
// worse trade than skipping one sub-cap.
func (s *RosterToolServer) vaultRoots(ctx context.Context) []string {
	if s.Vaults == nil {
		return nil
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return nil
	}
	roots := make([]string, 0, len(vaults))
	for _, vault := range vaults {
		if vault.Path != "" {
			roots = append(roots, vault.Path)
		}
	}
	return roots
}

// resolveSpawnMode reads the operator's sources and resolves the spawn's mode.
//
// Read on every call, so a `spawn.mode` edit applies to the next spawn. A nil
// reader means neither operator source is configured.
func (s *RosterToolServer) resolveSpawnMode(
	ctx context.Context,
	interactive *bool,
) (SpawnModeResolution, error) {
	var sources SpawnModeSources
	if s.SpawnMode != nil {
		read, err := s.SpawnMode.Read(ctx)
		if err != nil {
			return SpawnModeResolution{}, err
		}
		sources = read
	}
	return ResolveSpawnMode(ctx, interactive, sources)
}

// noPaneResponse answers a LOCAL worker whose ledger row carries no pane.
//
// Split out of sendToTabPane because the decision is a table, not a branch: a
// headless worker is handed back as an address, an interactive worker whose pane is
// gone is refused. Keeping it here is what lets the caller's loop stay one
// condition deep.
func (s *RosterToolServer) noPaneResponse(
	ctx context.Context,
	agentID string,
	ledgerRow LedgerRow,
) (string, error) {
	if ledgerRow.Mode == "headless" {
		return s.headlessPeerResponse(ctx, agentID, ledgerRow.SessionID)
	}
	// ⚠️ UNCHANGED from before this change, deliberately: an INTERACTIVE worker is a
	// real claude session registered under a name, so `SendMessage` genuinely can
	// reach it — the advice is performable for this mode and unperformable only for
	// headless, which is the branch above.
	return "", errors.Errorf(
		ctx,
		"agent %s is a %s worker with no pane — there is nothing to type into. "+
			"Answer its parked prompts with answer_permission, or reach it mid-task "+
			"with SendMessage",
		agentID,
		ledgerRow.Mode,
	)
}

// headlessPeerResponse resolves a headless worker's registry name and hands it
// back for the caller to send, or returns the refusal naming why it cannot.
//
// ⚠️ THIS IS NOT A SEND, and the response must not say otherwise. This daemon is
// not a Claude session, so it cannot call `SendMessage` — that tool lives in the
// CALLER's harness. What the daemon owns is the join the caller cannot perform: it
// holds the worker's session id, `SendMessage` takes a registry name, and the
// registry is the only place that maps one to the other. So `sent` stays false and
// the name is the whole payload; claiming `sent: true` would repeat the defect the
// change removes — a channel reported as working while delivering nothing.
//
// The three failure paths mirror the Node server's contract exactly (see
// claude-supervisor `server/message-channel.mjs`): more than one name refuses,
// because either would reach the wrong conversation; an unreadable registry is
// retryable and must not read as "the worker is gone"; and no name at all refuses,
// naming the parked-prompt channel that still works.
func (s *RosterToolServer) headlessPeerResponse(
	ctx context.Context,
	agentID string,
	sessionID string,
) (string, error) {
	if s.Registry == nil {
		return "", errors.Errorf(
			ctx,
			"agent %s is a headless worker and this daemon was started without a session registry, "+
				"so its SendMessage name is unknown — answer its parked prompts with answer_permission",
			agentID,
		)
	}
	names, err := s.Registry.NamesForSession(ctx, sessionID)
	if err != nil {
		// Wrapped, not formatted into the message: the cause stays reachable through
		// `errors.Is`/`As`, which a `%v` in the text would destroy.
		return "", errors.Wrapf(
			ctx,
			err,
			"agent %s is a headless worker whose session registry could not be read, so its "+
				"SendMessage name is unknown — retry, and answer its parked prompts with "+
				"answer_permission meanwhile",
			agentID,
		)
	}
	if len(names) > 1 {
		return "", errors.Errorf(
			ctx,
			"agent %s is a headless worker registered under %d names (%s), so a bare name would "+
				"reach the wrong conversation — pick the worker from list_agents, or answer its "+
				"parked prompts with answer_permission",
			agentID,
			len(names),
			strings.Join(names, ", "),
		)
	}
	if len(names) == 0 {
		return "", errors.Errorf(
			ctx,
			"agent %s is a headless worker with no session-registry entry — the session exited, its "+
				"first turn has not reported an id yet, or it runs in-process without registering a "+
				"name — so no SendMessage can address it. Check it with agent_status, or answer its "+
				"parked prompts with answer_permission",
			agentID,
		)
	}
	log.Printf(
		"resolved headless worker %s to registry name %q — the caller delivers",
		agentID,
		names[0],
	)
	return marshalJSON(ctx, map[string]any{
		"agent_id":   agentID,
		"sent":       false,
		"channel":    "peer",
		"name":       names[0],
		"session_id": sessionID,
		"note": "this daemon cannot reach a headless worker's conversation itself — send it with " +
			"SendMessage(to: \"" + names[0] + "\"), which is the registry name this worker answers to",
	})
}

// parseWindowID converts the wire's string window id to the pointer the spawner
// takes, keeping empty and absent distinct from window 0.
func parseWindowID(ctx context.Context, raw string) (*int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "window_id %q is not a number", raw)
	}
	return &parsed, nil
}

// sendToTabPane types a message into a tab worker's pane.
//
// `handled` is false when the id names no tab worker, so the caller falls through
// to the A2A arm. A tab worker is recognised by its LEDGER row, not its roster
// row: the roster deliberately carries no pane handle, and the pane is the only
// thing a message can be typed into.
//
// The id may be the roster's own agent id or the session id the spawn returned —
// both name the same worker, and the spawn response hands the caller the session
// id because that is the only identity a tab worker has.
//
// `sent: true` means the message was typed AND its submit was confirmed in the
// pane's own output. The send's exit code alone would report keystrokes reaching
// the pty, which is true whether or not anything ran.
//
// The readiness rule is PaneIsReady, not ComposerReady: a long-idle tab worker
// always shows the TUI's dim next-prompt suggestion, which ComposerReady reads as
// typed content and refuses — the same defect the slash path carried. PaneIsReady
// accepts the dim suggestion and still refuses typed text; SubmissionConfirmed is
// the confirmation SendWhenReady already used, so only readiness changes.
func (s *RosterToolServer) sendToTabPane(
	ctx context.Context,
	agentID string,
	text string,
) (bool, string, error) {
	if s.Tabs == nil || s.Roster == nil || s.Ledger == nil {
		return false, "", nil
	}
	ledgerRow, ok := s.localLedgerRow(ctx, agentID)
	if !ok {
		return false, "", nil
	}
	if ledgerRow.PaneID == "" {
		response, err := s.noPaneResponse(ctx, agentID, ledgerRow)
		return true, response, err
	}
	if err := SendWhenReadyWith(
		ctx, s.Tabs, ledgerRow.PaneID, text, s.currentDateTime(), PaneIsReady, SubmissionConfirmedVisible,
	); err != nil {
		return true, "", err
	}
	response, err := marshalJSON(ctx, map[string]any{
		"agent_id":   agentID,
		"sent":       true,
		"pane_id":    ledgerRow.PaneID,
		"session_id": ledgerRow.SessionID,
	})
	return true, response, err
}

// a2aAgent resolves an agent id to an A2A record, or nil.
func (s *RosterToolServer) a2aAgent(ctx context.Context, agentID string) *a2a.Agent {
	if s.A2A == nil || agentID == "" {
		return nil
	}
	agent, err := s.A2A.Get(ctx, agentID)
	if err != nil {
		return nil
	}
	return agent
}

// recordStop writes the ledger row a stop would otherwise leave silent.
//
// It writes ONLY when no row exists for the session. A POST replaces a row
// outright, so re-posting one this process did not write would blank the fields
// its owner had recorded — the reason the node client grew a PATCH. Until this
// client has one, an existing row is left alone.
func (s *RosterToolServer) recordStop(ctx context.Context, row *AgentRow, callerSessionID string) {
	if s.Ledger == nil {
		return
	}
	rows, err := s.Ledger.Rows(ctx)
	if err != nil || rows == nil {
		log.Printf("WARNING: ledger read failed while recording a stop: %v", err)
		return
	}
	for _, existing := range rows {
		if existing.SessionID == row.SessionID {
			return
		}
	}
	if err := s.Ledger.Post(ctx, callerSessionID, LedgerRow{
		SessionID: row.SessionID,
		AgentID:   row.AgentID,
		Label:     row.Label,
		Cwd:       row.Cwd,
		Mode:      "interactive",
		Location:  "local",
	}); err != nil {
		log.Printf("WARNING: ledger post for stopped session %s failed: %v", row.SessionID, err)
	}
}

// rosterToolDefinitions describes the roster face's tools to an MCP client.
func rosterToolDefinitions() []any {
	definitions := append(spawnToolDefinitions(), parkToolDefinitions()...)
	definitions = append(definitions, runSlashCommandToolDefinition())
	definitions = append(definitions, setGoalToolDefinition())
	definitions = append(definitions, reloadFleetToolDefinition())
	definitions = append(definitions, fleetSlashCommandToolDefinition())
	definitions = append(definitions, fleetSetGoalToolDefinition())
	definitions = append(definitions, managerCensusToolDefinition())
	definitions = append(definitions, managerDriveToolDefinition())
	definitions = append(definitions, managerParkToolDefinition())
	definitions = append(definitions, restartSessionToolDefinition())
	definitions = append(definitions, modeToolDefinitions()...)
	return append(definitions, openToolDefinitions()...)
}

// modeToolDefinitions describes the live permission-mode switch.
func modeToolDefinitions() []any {
	return []any{
		toolDef(ToolSetAgentPermissionMode,
			"Switch a RUNNING local headless worker's permission mode. Only `acceptEdits` and "+
				"`auto` are accepted: `acceptEdits` stops the auto-mode classifier from gating edits, "+
				"commits and pushes while `permissions.allow` and every PreToolUse hook still apply, "+
				"and `auto` hands each call back to the classifier. `bypassPermissions` is "+
				"unreachable on purpose. Only a headless worker THIS daemon holds can be switched — "+
				"a tab worker's mode belongs to its pane and a cluster (A2A) worker's is fixed at "+
				"spawn. The reply carries `permission_mode`, the mode the CHILD reports (never the "+
				"request echoed back), plus `previous_mode` and `recorded`.",
			map[string]any{
				"agent_id": stringProp("id of the local headless worker to switch"),
				"mode": map[string]any{
					"type":        "string",
					"enum":        switchablePermissionModes,
					"description": "acceptEdits or auto; every other mode is refused",
				},
			},
			"agent_id", "mode"),
	}
}

// spawnToolDefinitions describes the spawn and steering tools.
// shippingProp is the `shipping` argument's schema.
//
// ⚠️ A function, not a literal inside spawnToolDefinitions: that function sits on the
// repo's funlen budget, and the description is the only part of this change that grew it.
func shippingProp() map[string]any {
	return boolProp("headless only: run the worker under `acceptEdits` so its edits and " +
		"commits do not stop on the auto-mode classifier; `permissions.allow` and every " +
		"hook still apply. A tab or A2A target refuses it")
}

// spawnAgentDescription is the `spawn_agent` tool description.
//
// A function, not a literal inside spawnToolDefinitions: that function sits on
// the repo's funlen budget, and the description is its largest part.
func spawnAgentDescription() string {
	return "Create one worker and return its agent id. `target` selects the shape: " +
		"`docker` (a container on this Mac), `k8s` (a pod on the default cluster, " +
		"nuke dev unless `a2a.defaultCluster` says otherwise) or `k8s:<cluster>` " +
		"creates a worker on an a2a-worker-controller and returns immediately — the " +
		"first turn is sent asynchronously, so the record carries no result yet, and " +
		"`task` is REQUIRED naming the vault task the worker is opened for. An absent " +
		"or `local` target opens EITHER a WezTerm tab under the vault's cc-* launcher " +
		"OR an in-process headless worker in THIS daemon (where `cwd`, `vault`, `label`, " +
		"`model`, `policy` and `resume` (a full session id) apply and the daemon holds " +
		"its parks and stdin). The mode resolves in this order: an explicit " +
		"`interactive`, then SUPERVISOR_SPAWN_MODE, then `spawn.mode` in " +
		"~/.config/claude-supervisor/config.json, then the `interactive` default; the " +
		"response's `mode_source` names the step that decided. A `local` spawn requires " +
		"`cwd` or `vault` — omitting both is refused, " +
		"never defaulted. A tab accepts `label`, `role`, `window_id` and `env`, and " +
		"REFUSES `resume`, `policy` and `shipping`, which reach a headless worker only. " +
		"`env` may not set a worker's permission or spawn mode. " +
		"An agent role (the default when `role` is omitted) is headless only: a tab " +
		"spawn of an agent is refused (role-mode matrix Rule 2), so a tab requires " +
		"`role: human` or `role: manager`."
}

func spawnToolDefinitions() []any {
	return []any{
		toolDef(ToolSpawnAgent,
			spawnAgentDescription(),
			map[string]any{
				"target":    stringProp("local, docker, k8s, or k8s:<cluster>"),
				"task":      stringProp("the vault task the worker is opened for (A2A targets)"),
				"vault":     stringProp("the vault the worker runs in; resolves its launcher"),
				"cwd":       stringProp("a directory inside a configured vault, instead of vault"),
				"label":     stringProp("the tab label; defaults to the vault name"),
				"role":      stringProp("manager, agent or human; defaults to agent. An agent is headless only — a tab needs human or manager"),
				"window_id": stringProp("the WezTerm window to open the tab in"),
				"env":       mapProp("environment exported into the pane before the launcher runs"),
				"prompt":    stringProp("the first turn to send; required for a tab, optional for headless"),
				"model":     stringProp("headless only: model to run, or empty for the default"),
				"resume":    stringProp("headless only: the full session id (UUID) of the conversation to continue"),
				"policy":    stringProp("headless only: path to a per-spawn policy overlay"),
				"shipping":  shippingProp(),
				"interactive": boolProp("per-call override: true opens a tab, false spawns headless in-process. " +
					"OMIT it to use the fleet's configured mode (SUPERVISOR_SPAWN_MODE, then " +
					"spawn.mode, then interactive)"),
				"operator_named": boolProp("whether the OPERATOR named THIS task by hand — the exemption " +
					"that lets one task open while the fleet sits between its soft and hard worker caps " +
					"(spawn.maxWorkerSoft / spawn.maxWorkerHard; the manager pair likewise for " +
					"role=manager). The caller resolves it from the task's own operator-set flag and passes " +
					"it; the server never infers it. Omit for an ordinary spawn, which is refused at the " +
					"soft cap. An operator-named spawn is still refused at the hard cap."),
			}),
		toolDef(ToolSendAgentMessage,
			"Send one further turn to a worker. An A2A worker receives it by "+
				"`contextId` and the turn's terminal state plus assistant text come back. "+
				"A tab worker has it typed into its pane. A HEADLESS worker has no pane, "+
				"so the response carries `channel: \"peer\"` and the registry `name` it "+
				"answers to, with `sent: false` — ⚠️ `sent: false` there is the contract, "+
				"not a failure report: the CALLER must deliver the text itself with "+
				"`SendMessage(to: <name>)`, because this daemon is not a Claude session "+
				"and cannot call it. When no single name can be given (none registered, "+
				"several registered, or the registry unreadable) the call refuses and "+
				"names which.",
			map[string]any{
				"agent_id": stringProp("id of the agent to write to"),
				"text":     stringProp("the user turn to send"),
			},
			"agent_id", "text"),
		toolDef(ToolListAgents,
			"All sessions with status, the call each is inside right now, and how many "+
				"are waiting on input. Each row carries `current_tool_call` and "+
				"`last_message`, so one sweep says what every worker is doing without a pane. "+
				"Rows adopted from the ledger carry `rehydrated: true` — their status is a "+
				"read-time value, not a live measurement. Pass `compact: true` to omit each "+
				"row's `last_message` — for a caller that only joins on `label`, `session_id` "+
				"and `session_status`, such as the ownership check; the default false returns "+
				"the full rows.",
			map[string]any{
				"compact": boolProp("when true, omit every row's `last_message` (the ownership " +
					"fields are unchanged); default false returns the full rows"),
			}),
		toolDef(ToolAgentStatus,
			"One session: status, last assistant message, the current tool call, and its "+
				"registry status. `current_tool_call` is the call the worker is inside right "+
				"now and how long it has been held, or null when nothing is in flight. "+
				"`awaiting_input` is null — not false — when the registry does not list the session.",
			map[string]any{"agent_id": stringProp("id of the agent to read")},
			"agent_id"),
		toolDef(ToolStopAgent,
			"Stop a session this wrapper spawned. Returns the agent id and the resulting state. "+
				"A session spawned elsewhere is refused with a named error: this daemon holds "+
				"only its own children.",
			map[string]any{"agent_id": stringProp("id of the agent to stop")},
			"agent_id"),
	}
}

// parkToolDefinitions describes the permission-park tools.
func parkToolDefinitions() []any {
	return []any{
		toolDef(ToolAnswerPermission,
			"Settle a parked permission request. Writes a `decided_by: manager` row to "+
				"permissions.jsonl and returns the answer that was recorded.",
			map[string]any{
				"agent_id":   stringProp("id of the parked agent"),
				"request_id": stringProp("the parked request id"),
				"behavior":   map[string]any{"type": "string", "enum": []string{"allow", "deny"}},
				"answers": map[string]any{
					"type": "object",
					"description": "AskUserQuestion selections, keyed by the question text. " +
						"Required to answer a question-kind park: a bare `allow` carries no " +
						"selection, and the child's schema rejects `answers: null`.",
					"additionalProperties": map[string]any{"type": "string"},
				},
				"message": stringProp(
					"Text the deny delivers to the worker. On a question-kind park this is " +
						"the only field that reaches it — a deny takes the message arm, so " +
						"`answers` is dropped and an empty message arrives as the bare " +
						"`denied by claude-wrapper`. Prefix it with the voice that answered: " +
						"`Manager answer, via supervisor: <option>` for your own decision. " +
						"When `answers` is given and this is omitted, the chosen label is " +
						"folded into a `Manager answer, via supervisor: <label>` message.",
				),
			},
			"agent_id", "request_id", "behavior"),
		toolDef(ToolAwaitPermission,
			"Wait for a park to be settled. Returns `answered: true` with the behavior and "+
				"answers, or `answered: false` when the window closed with the park still open — "+
				"a quiet window, not an error.",
			map[string]any{
				"agent_id":        stringProp("id of the parked agent"),
				"request_id":      stringProp("the request to wait on; defaults to the agent's current park"),
				"timeout_seconds": map[string]any{"type": "integer", "description": "how long to wait; defaults to 60"},
			},
			"agent_id"),
		toolDef(ToolPendingPermissions,
			"Every park this daemon holds right now: agent id, request id, tool, kind, cwd, and the "+
				"command (a Bash park) or file path (a Write/Edit park) so a manager can answer "+
				"without a second agent_status read.",
			map[string]any{}),
		toolDef(ToolReadPushConfig,
			"Read a worker's registered A2A push config back FROM THE WORKER — "+
				"`{ configs }` (a list, empty when the worker holds none) or an error. It "+
				"lists rather than gets: the SDK's get is keyed by a config id the "+
				"registration never sends, so a get can never match. This is the read half "+
				"of the push round trip — `push_registration: attempted-ok` proves only that "+
				"the worker ACCEPTED a registration, not that it holds one, and this call is "+
				"the only thing that separates those two. It requires an accepted "+
				"registration to exist for that agent and refuses otherwise, rather than "+
				"reading an unregistered task. Read-only: nothing on the worker changes.",
			map[string]any{
				"agent_id": stringProp("the A2A worker whose push config to read"),
			},
			"agent_id"),
	}
}
