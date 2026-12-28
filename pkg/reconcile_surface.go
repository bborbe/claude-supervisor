// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// The reconcile endpoint's result tokens. A refusal is `refused:<token>`.
const (
	// ReconcileResultOpened is a session opened or resumed on the row.
	ReconcileResultOpened = "opened"
	// ReconcileResultClosed is a live session closed through the close guards.
	ReconcileResultClosed = "closed"
	// ReconcileResultSwitched is a live session switched to the page's wanted
	// mode through the restart primitive.
	ReconcileResultSwitched = "switched"
	// ReconcileResultNoop is wanted and actual already agreeing, or nothing to do.
	ReconcileResultNoop = "noop"
	// ReconcileRefusedPageUnreadable is a row whose page could not be read.
	ReconcileRefusedPageUnreadable = "refused:page-unreadable"
	// ReconcileRefusedVaultMismatch is a row from another vault family.
	ReconcileRefusedVaultMismatch = "refused:vault-mismatch"
	// ReconcileRefusedLivenessUnreadable is a row whose actual state could not
	// be measured; nothing is opened or closed on no evidence.
	ReconcileRefusedLivenessUnreadable = "refused:liveness-unreadable"
)

// ReconcileJobName is the `job=` value of the one line every reconcile logs.
const ReconcileJobName = "reconcile"

// MaxReconcileFieldBytes caps the vault and the name of one reconcile request.
const MaxReconcileFieldBytes = 512

// maxReconcileLogDetail caps the detail a reconcile log line carries.
const maxReconcileLogDetail = 200

// ReconcileRequestBody is the body of POST /api/1.0/reconcile.
//
// Now is the one-shot force flag the card's Force stop sends: the page's own
// `running` decides, without the operator flag's override, and when the
// decision is close, the row's session is force-closed mid-turn, skipping the
// idle/busy and gate guards. It lives only on the request and is never stored on
// the page.
type ReconcileRequestBody struct {
	Vault string `json:"vault"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	// Now is the one-shot force flag; see the type comment above.
	Now bool `json:"now,omitempty"`
}

// ReconcileResult is the answer to one reconcile request.
type ReconcileResult struct {
	Vault      string `json:"vault"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Running    bool   `json:"running"`
	RunningSet bool   `json:"running_set"`
	SessionID  string `json:"session_id"`
	// Mode is the page's wanted `mode` value.
	Mode string `json:"mode,omitempty"`
	// ActualMode is the live session's measured mode, when measured.
	ActualMode string `json:"actual_mode,omitempty"`
	// Action is what the shared reconcile decision chose: open, close, switch
	// or none.
	Action string `json:"action"`
	// Result is `opened`, `closed`, `switched`, `noop` or a `refused:` token.
	Result string `json:"result"`
	// Detail says more where the token alone does not.
	Detail string `json:"detail"`
	// Forced reports that the close ran with no guards (the request's one-shot
	// "now" flag).
	Forced bool `json:"forced,omitempty"`
}

// ReconcileCloser closes one recorded session for a page that says it should
// stop: through the Stop click's own guards, or with no guards at all for a
// request's one-shot "now" flag. *managerfleet.Stopper satisfies it.
type ReconcileCloser interface {
	CloseStopGuarded(ctx context.Context, kind, sessionID string) (result, detail string)
	CloseStopForced(ctx context.Context, sessionID string) (result, detail string)
}

// ReconcileLiveness answers one row's actual session state.
type ReconcileLiveness interface {
	Actual(ctx context.Context, kind, name, sessionID string) (RowActual, error)
}

// ReconcileModeLiveness is the optional half of ReconcileLiveness that also
// reports a live session's actual mode, so the decision can compare it with
// the page's wanted `mode`.
type ReconcileModeLiveness interface {
	ActualMode(ctx context.Context, kind, name, sessionID string) (RowMode, error)
}

// LiveVerdictLiveness answers a row's actual state from the same liveness
// verdicts the flagged tick's source reads: the harness registry, the daemon's
// child table and the heartbeat store, with the registry winning.
type LiveVerdictLiveness struct {
	Registry SessionRegistry
	// Children lists the daemon's own child table. Nil skips it.
	Children func(ctx context.Context) ([]Session, error)
	// Heartbeats lists the heartbeat rows. Nil skips it.
	Heartbeats func(ctx context.Context) ([]HeartbeatRow, error)
}

// Actual answers the row's actual state: live when a live verdict names the
// recorded session (or, for a goal or topic with no recorded session, a live
// manager by name), absent otherwise, unknown when the read failed.
func (l LiveVerdictLiveness) Actual(
	ctx context.Context, kind, name, sessionID string,
) (RowActual, error) {
	if l.Registry == nil {
		return RowActualUnknown, errors.Errorf(ctx, "no session registry configured")
	}
	var children []Session
	if l.Children != nil {
		listed, err := l.Children(ctx)
		if err != nil {
			return RowActualUnknown, errors.Wrap(ctx, err, "list children")
		}
		children = listed
	}
	var heartbeats []HeartbeatRow
	if l.Heartbeats != nil {
		rows, err := l.Heartbeats(ctx)
		if err != nil {
			return RowActualUnknown, errors.Wrap(ctx, err, "read heartbeats")
		}
		heartbeats = rows
	}
	verdicts, err := LivenessVerdicts(ctx, l.Registry, children, heartbeats)
	if err != nil {
		return RowActualUnknown, errors.Wrap(ctx, err, "liveness verdicts")
	}
	if sessionID != "" {
		for _, verdict := range verdicts {
			if verdict.SessionID == sessionID && verdict.Liveness == LivenessLive {
				return RowActualLive, nil
			}
		}
		return RowActualAbsent, nil
	}
	if kind == OpenKindGoal || kind == OpenKindTopic {
		if liveManagerNamed(verdicts, name, kind) {
			return RowActualLive, nil
		}
	}
	return RowActualAbsent, nil
}

// ActualMode answers the live session's actual mode: the registry entry's
// entrypoint when the registry lists the session (`cli` = interactive tab,
// `sdk-cli` = headless child), else the child table's own mode. RowModeUnknown
// when neither names the session or the mode cannot be read.
func (l LiveVerdictLiveness) ActualMode(
	ctx context.Context, _, _, sessionID string,
) (RowMode, error) {
	if sessionID == "" {
		return RowModeUnknown, nil
	}
	if l.Registry != nil {
		live, err := l.Registry.Live(ctx)
		if err != nil {
			return RowModeUnknown, errors.Wrap(ctx, err, "read live registry entries failed")
		}
		for _, entry := range live {
			if entry.SessionID != sessionID {
				continue
			}
			// An entrypoint the registry cannot map (an entry older than the
			// field) falls through to the child table rather than shadowing a
			// known child mode with unknown.
			if mode := modeFromEntrypoint(entry.Entrypoint); mode != RowModeUnknown {
				return mode, nil
			}
		}
	}
	if l.Children != nil {
		children, err := l.Children(ctx)
		if err != nil {
			return RowModeUnknown, errors.Wrap(ctx, err, "list children")
		}
		for _, child := range children {
			if child.ID == sessionID {
				return modeFromChildMode(child.Mode), nil
			}
		}
	}
	return RowModeUnknown, nil
}

// modeFromEntrypoint maps a registry entrypoint to the session's mode.
func modeFromEntrypoint(entrypoint string) RowMode {
	switch entrypoint {
	case "cli":
		return RowModeInteractive
	case "sdk-cli":
		return RowModeHeadless
	default:
		return RowModeUnknown
	}
}

// modeFromChildMode maps a child table row's mode to the session's mode.
func modeFromChildMode(mode string) RowMode {
	switch mode {
	case SpawnModeHeadless:
		return RowModeHeadless
	case SpawnModeInteractive:
		return RowModeInteractive
	default:
		return RowModeUnknown
	}
}

// liveManagerNamed reports whether a live verdict carries a manager name for
// this subject, in any of the name forms a manager may have registered under.
func liveManagerNamed(verdicts []LivenessVerdict, name, kind string) bool {
	for _, verdict := range verdicts {
		if verdict.Liveness != LivenessLive || verdict.Name == "" {
			continue
		}
		for _, candidate := range ManagerNameCandidates(name, kind) {
			if strings.EqualFold(strings.TrimSpace(verdict.Name), candidate) {
				return true
			}
		}
	}
	return false
}

// ReconcileSurface serves POST /api/1.0/reconcile: one row's wanted state is
// compared with its actual state by DecideReconcile, and the chosen action runs
// through the existing close guards or the open decision.
//
// The page is the wanted state (`running`), the liveness verdicts are the
// actual state, and the two halves reuse the fleet's own paths: a close goes
// through ReconcileCloser (the Stop click's guarded closer, task gate dropped —
// or the unguarded closer when the request carried the one-shot "now" flag),
// an open through Open.OpenTick (the open decision and executor). The vault-ui
// card writes only `running` and calls this; it decides nothing.
type ReconcileSurface struct {
	Vaults   VaultLister
	OwnVault DaemonVault
	Liveness ReconcileLiveness
	Open     OpenExecutor
	Closer   ReconcileCloser
	// Restarter runs the mode switch through the restart primitive — the same
	// guarded kill+resume the operator's restart_session uses, keeping the
	// session id. Nil refuses a switch rather than killing nothing.
	Restarter Restarter
	// VaultCLI reads the page's frontmatter directly (`vault-cli <kind> get`),
	// never through vault-api's list cache: the card writes `running` through
	// vault-api's queued write and nudges this route immediately, so a cached
	// row would show the pre-write value for up to the read-cache TTL.
	VaultCLI CommandRunner
	// Pages supplies the page's path for a tab open only; the fields the open
	// decision reads come from VaultCLI, never from this (cached) list read.
	// Nil leaves the path empty.
	Pages VaultScopedTaskLister
	// Now supplies the clock the defer check reads. Nil means wall clock.
	Now  libtime.CurrentDateTimeGetter
	Logf func(format string, args ...any)
}

// reconcilePage is the page state the reconcile decision and the open decision
// read, from vault-cli (the file itself, never the cached vault-api row).
type reconcilePage struct {
	Running    bool
	RunningSet bool
	Status     string
	DeferDate  string
	SessionID  string
	Role       string
	Mode       string
	Flag       string
	FlagSetBy  string
	GoalLoop   string
	Target     string
	Shipping   string
}

// operatorFlagged reports whether the operator's flag keeps this page running.
func (p reconcilePage) operatorFlagged() bool {
	return flagKeepsRunning(map[string]string{
		"status": p.Status, "flag": p.Flag, "flag_set_by": p.FlagSetBy,
	})
}

// Serve decodes one reconcile request, decides and acts, and returns the result
// as JSON. A malformed request wraps ErrInvalidReconcileRequest before anything
// is read or written.
func (s *ReconcileSurface) Serve(ctx context.Context, body []byte) ([]byte, error) {
	var request ReconcileRequestBody
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, errors.Wrapf(ctx, ErrInvalidReconcileRequest,
			"body is not a JSON reconcile request: %v", err)
	}
	request.Vault = strings.TrimSpace(request.Vault)
	request.Kind = strings.TrimSpace(request.Kind)
	request.Name = strings.TrimSpace(request.Name)
	if err := validateReconcileRequest(ctx, request); err != nil {
		return nil, errors.Wrapf(ctx, err, "validate reconcile request")
	}
	result := s.reconcile(ctx, request)
	s.logResult(result)
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal reconcile result")
	}
	return encoded, nil
}

// validateReconcileRequest refuses a request that names no page, an unknown
// kind, a value that could be read as a flag or split a line, or a vault or
// name longer than MaxReconcileFieldBytes.
func validateReconcileRequest(ctx context.Context, request ReconcileRequestBody) error {
	switch request.Kind {
	case OpenKindTask, OpenKindGoal, OpenKindTopic:
	default:
		return errors.Wrapf(ctx, ErrInvalidReconcileRequest,
			"kind %q is not task, goal or topic", request.Kind)
	}
	if request.Vault == "" || strings.HasPrefix(request.Vault, "-") ||
		strings.ContainsAny(request.Vault, "\r\n\x00") {
		return errors.Wrapf(ctx, ErrInvalidReconcileRequest, "vault %q is empty or unsafe",
			request.Vault)
	}
	if request.Name == "" || strings.ContainsAny(request.Name, "\r\n\x00") {
		return errors.Wrapf(ctx, ErrInvalidReconcileRequest, "name %q is empty or unsafe",
			request.Name)
	}
	if len(request.Vault) > MaxReconcileFieldBytes {
		return errors.Wrapf(ctx, ErrInvalidReconcileRequest, "vault is %d bytes, over %d",
			len(request.Vault), MaxReconcileFieldBytes)
	}
	if len(request.Name) > MaxReconcileFieldBytes {
		return errors.Wrapf(ctx, ErrInvalidReconcileRequest, "name is %d bytes, over %d",
			len(request.Name), MaxReconcileFieldBytes)
	}
	return nil
}

// reconcile reads the row, decides with the shared function and runs the action.
func (s *ReconcileSurface) reconcile(
	ctx context.Context, request ReconcileRequestBody,
) ReconcileResult {
	result := ReconcileResult{
		Vault: request.Vault, Kind: request.Kind, Name: request.Name,
		Action: string(ReconcileNoop), Result: ReconcileResultNoop,
		Forced: request.Now,
	}
	vault, found, err := s.vaultByName(ctx, request.Vault)
	if err != nil {
		result.Result = ReconcileRefusedPageUnreadable
		result.Detail = err.Error()
		return result
	}
	if !found {
		result.Result = ReconcileRefusedPageUnreadable
		result.Detail = "vault " + request.Vault + " is not configured"
		return result
	}
	if err := RefuseForeignVault(ctx, s.OwnVault, request.Vault, vault.Path); err != nil {
		result.Result = ReconcileRefusedVaultMismatch
		result.Detail = err.Error()
		return result
	}
	page, readErr := s.readPage(ctx, request.Vault, request.Kind, request.Name)
	if readErr != nil {
		result.Result = ReconcileRefusedPageUnreadable
		result.Detail = readErr.Error()
		return result
	}
	sessionID := page.SessionID
	result.SessionID = sessionID
	result.RunningSet = page.RunningSet
	result.Running = page.Running
	result.Mode = page.Mode
	actual := RowActualAbsent
	if s.Liveness != nil {
		measured, measureErr := s.Liveness.Actual(ctx, request.Kind, request.Name, sessionID)
		if measureErr != nil {
			result.Result = ReconcileRefusedLivenessUnreadable
			result.Detail = measureErr.Error()
			return result
		}
		actual = measured
	}
	actualMode, modeErr := s.measureActualMode(ctx, request, sessionID, actual)
	if modeErr != nil {
		result.Result = ReconcileRefusedLivenessUnreadable
		result.Detail = modeErr.Error()
		return result
	}
	result.ActualMode = string(actualMode)
	facts := ReconcileFacts{
		Running:         result.Running,
		RunningSet:      result.RunningSet,
		OperatorFlagged: page.operatorFlagged(),
		Terminal:        terminalTaskStatus(page.Status),
		Force:           request.Now,
		Actual:          actual,
		HoldOrDeferred:  pageHoldOrDeferred(page, s.Now),
		Mode:            page.Mode,
		ActualMode:      actualMode,
	}
	decision := DecideReconcile(facts)
	result.Action = string(decision)
	switch decision {
	case ReconcileClose:
		s.closeRow(ctx, request, sessionID, &result)
	case ReconcileOpen:
		s.openRow(ctx, request, page, &result)
	case ReconcileSwitch:
		s.switchRow(ctx, request, sessionID, page.Mode, &result)
	default:
		result.Detail = reconcileNoopDetail(facts, actual)
	}
	return result
}

// measureActualMode answers a live session's actual mode through the liveness
// reader's optional mode half. A non-live row has no mode to measure, and a
// liveness reader without the mode half answers unknown — which leaves the
// row's mode undecided rather than guessing.
func (s *ReconcileSurface) measureActualMode(
	ctx context.Context, request ReconcileRequestBody, sessionID string, actual RowActual,
) (RowMode, error) {
	if actual != RowActualLive {
		return RowModeUnknown, nil
	}
	modeLiveness, ok := s.Liveness.(ReconcileModeLiveness)
	if !ok {
		return RowModeUnknown, nil
	}
	return modeLiveness.ActualMode(ctx, request.Kind, request.Name, sessionID)
}

// closeRow closes the row's live session through the Stop click's guards, or
// with no guards at all when the request carried the one-shot "now" flag.
func (s *ReconcileSurface) closeRow(
	ctx context.Context, request ReconcileRequestBody, sessionID string, result *ReconcileResult,
) {
	if sessionID == "" {
		result.Detail = "no claude_session_id recorded: nothing live to close"
		return
	}
	if s.Closer == nil {
		result.Result = "refused:close-worker-unrunnable"
		result.Detail = "no closer is configured"
		return
	}
	if request.Now {
		token, detail := s.Closer.CloseStopForced(ctx, sessionID)
		result.Result = token
		result.Detail = detail
		return
	}
	token, detail := s.Closer.CloseStopGuarded(ctx, request.Kind, sessionID)
	result.Result = token
	result.Detail = detail
}

// switchRow switches the row's live session to the page's wanted mode through
// the restart primitive: kill the session's process and resume the same
// session id in the wanted mode. The restart's own guards apply — a busy
// session is refused `busy-target` and the next nudge or tick retries, which is
// how a headless-to-interactive switch waits for the current turn to end.
func (s *ReconcileSurface) switchRow(
	ctx context.Context, request ReconcileRequestBody, sessionID, wantedMode string,
	result *ReconcileResult,
) {
	if sessionID == "" {
		result.Detail = "no claude_session_id recorded: nothing live to switch"
		return
	}
	result.Result, result.Detail = switchSessionMode(
		ctx, s.Restarter, request.Kind, request.Name, sessionID, wantedMode,
	)
}

// switchSessionMode runs one mode switch through the restart primitive — the
// same guarded kill+resume both POST /api/1.0/reconcile and the flagged tick's
// mode pass call, so the nudge and the tick cannot disagree about what a switch
// does or which refusals apply. It returns the result token (`switched` or
// `refused:<token>`) and the detail.
func switchSessionMode(
	ctx context.Context, restarter Restarter, kind, name, sessionID, wantedMode string,
) (string, string) {
	if restarter == nil {
		return "refused:restarter-unrunnable", "no restarter is configured"
	}
	body := restartSessionArgs{
		SessionID: sessionID,
		Mode:      wantedMode,
		Reason:    "mode-switch",
		// The board's mode write is the operator's own act, the same as the
		// restart route's caller: it may cross the soft/hard spawn caps.
		OperatorNamed: true,
	}
	if wantedMode == SpawnModeHeadless {
		body.Prompt = modeSwitchPromptFor(kind, name)
	}
	args, err := json.Marshal(body)
	if err != nil {
		return "refused:switch-args", err.Error()
	}
	out, err := restarter.RestartSession(ctx, args)
	if err != nil {
		return "refused:" + restartRefusalToken(err), err.Error()
	}
	return ReconcileResultSwitched, truncateRunes(strings.TrimSpace(string(out)), maxReconcileLogDetail)
}

// modeSwitchPromptFor is the opening turn a headless resume carries: the same
// work-on command the restart composes from a session's own task, so a task
// row switched to headless continues its task — also when the row's role is not
// agent and the restart's own composition refuses (restartPrompt composes only
// for agent rows). Goal and topic rows carry no task prompt.
func modeSwitchPromptFor(kind, name string) string {
	if kind != OpenKindTask {
		return ""
	}
	return `/vault-cli:work-on-task "` + name + `"`
}

// restartRefusalToken extracts the refusal token from a restart error: the
// restartRefusal message leads with `<token>: session …`.
func restartRefusalToken(err error) string {
	message := err.Error()
	if idx := strings.Index(message, ":"); idx > 0 {
		if token := strings.TrimSpace(message[:idx]); token != "" && !strings.ContainsAny(token, " \t") {
			return token
		}
	}
	return "switch-refused"
}

// openRow opens or resumes the row through the open decision and executor.
func (s *ReconcileSurface) openRow(
	ctx context.Context, request ReconcileRequestBody, page reconcilePage, result *ReconcileResult,
) {
	if s.Open == nil {
		result.Result = "refused:spawn-refused"
		result.Detail = "no open executor is configured"
		return
	}
	verdicts := s.Open.OpenTick(ctx, []OpenRow{{
		Kind: request.Kind, Vault: request.Vault, Name: request.Name,
		Page: s.openPage(ctx, request, page),
	}})
	if len(verdicts) == 0 {
		result.Result = "refused:spawn-refused"
		result.Detail = "open executor returned no verdict"
		return
	}
	verdict := verdicts[0]
	if verdict.SessionID != "" {
		result.SessionID = verdict.SessionID
	}
	if verdict.StartFailed {
		result.Result = "refused:" + verdict.Reason
		result.Detail = verdict.Message
		return
	}
	switch verdict.Branch {
	case OpenBranchResume:
		result.Result = ReconcileResultOpened
		result.Detail = "resumed session " + verdict.SessionID
	case OpenBranchCreate:
		result.Result = ReconcileResultOpened
		result.Detail = "created session " + verdict.SessionID
	case OpenBranchRefused:
		result.Result = "refused:" + verdict.Reason
		result.Detail = verdict.Message
	default:
		result.Result = ReconcileResultNoop
		result.Detail = "open decision answered branch " + verdict.Branch
	}
}

// readPage reads the page the request names.
func (s *ReconcileSurface) readPage(
	ctx context.Context, vault, kind, name string,
) (reconcilePage, error) {
	return readReconcilePage(ctx, s.VaultCLI, vault, kind, name)
}

// reconcilePageKeys is every frontmatter field a reconcile page read covers.
var reconcilePageKeys = []string{
	"status",
	"claude_session_id",
	"defer_date",
	"role",
	"mode",
	"flag",
	"flag_set_by",
	"goal_loop",
	"target",
	"shipping",
	"running",
}

// reconcileConfirmWantedKeys are the fields ConfirmWanted's decision reads:
// status, flag and flag_set_by (operatorFlagged), defer_date (pageHoldOrDeferred)
// and running. Each field is one vault-cli process, so a confirmer reads only
// what DecideReconcile consumes.
var reconcileConfirmWantedKeys = []string{
	"status",
	"flag",
	"flag_set_by",
	"defer_date",
	"running",
}

// reconcileConfirmWantedModeKeys are the fields ConfirmWantedMode's decision
// reads: ConfirmWanted's plus mode, which the mode switch compares with the
// session's measured actual mode.
var reconcileConfirmWantedModeKeys = []string{
	"status",
	"flag",
	"flag_set_by",
	"defer_date",
	"running",
	"mode",
}

// reconcileConfirmStoppedKeys are the fields ConfirmStopped's decision reads:
// ConfirmWanted's plus claude_session_id, which it compares with the row's.
var reconcileConfirmStoppedKeys = []string{
	"status",
	"claude_session_id",
	"flag",
	"flag_set_by",
	"defer_date",
	"running",
}

// readReconcilePage reads every frontmatter field the reconcile decision uses
// through vault-cli, which reads the file itself. `status` runs first and is the
// page-existence check: a page that cannot be read refuses the whole request.
func readReconcilePage(
	ctx context.Context, runner CommandRunner, vault, kind, name string,
) (reconcilePage, error) {
	return readReconcilePageKeys(ctx, runner, vault, kind, name, reconcilePageKeys)
}

// readReconcilePageKeys reads the named frontmatter fields through vault-cli,
// one process per field. `status` must come first: it is the page-existence
// check, and a page that cannot be read refuses the whole read.
func readReconcilePageKeys(
	ctx context.Context, runner CommandRunner, vault, kind, name string, keys []string,
) (reconcilePage, error) {
	get := func(key string) (string, error) {
		if runner == nil {
			return "", errors.Errorf(ctx, "vault-cli runner is not configured")
		}
		out, err := runner.Run(ctx, "vault-cli", "--vault", vault, kind, "get", "--", name, key)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "read %s %q field %s", kind, name, key)
		}
		return strings.TrimSpace(string(out)), nil
	}
	page := reconcilePage{}
	for _, key := range keys {
		got, err := get(key)
		if err != nil {
			return reconcilePage{}, err
		}
		switch key {
		case "status":
			page.Status = got
		case "claude_session_id":
			page.SessionID = got
		case "defer_date":
			page.DeferDate = got
		case "role":
			page.Role = got
		case "mode":
			page.Mode = got
		case "flag":
			page.Flag = got
		case "flag_set_by":
			page.FlagSetBy = got
		case "goal_loop":
			page.GoalLoop = got
		case "target":
			page.Target = got
		case "shipping":
			page.Shipping = got
		case "running":
			page.Running = got == "true"
			page.RunningSet = got == "true" || got == "false"
		}
	}
	return page, nil
}

// openPage renders the fresh page as the OpenPage the open decision reads, so
// OpenTick decides on the page as it is now — never on the cached vault-api row,
// which can still show `running: false` for up to the read-cache TTL and would
// park the row as stopped. Only the path (used by a tab open) comes from the
// cached list read; it is stable.
func (s *ReconcileSurface) openPage(
	ctx context.Context, request ReconcileRequestBody, page reconcilePage,
) *OpenPage {
	fields := map[string]string{
		"flag": page.Flag,
	}
	if fields["flag"] == "" {
		fields["flag"] = "false"
	}
	setField := func(key, value string) {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			fields[key] = trimmed
		}
	}
	setField("flag_set_by", page.FlagSetBy)
	setField("claude_session_id", page.SessionID)
	setField("role", page.Role)
	setField("mode", page.Mode)
	setField("defer_date", page.DeferDate)
	setField("status", page.Status)
	if page.RunningSet {
		fields["running"] = strconv.FormatBool(page.Running)
	}
	if strings.EqualFold(page.GoalLoop, "true") {
		fields["goal_loop"] = "true"
	}
	if strings.EqualFold(page.Shipping, "true") {
		fields["shipping"] = "true"
	}
	setField("target", page.Target)
	path := ""
	if s.Pages != nil {
		if cached, ok, _ := s.vaultByName(ctx, request.Vault); ok {
			path = readOpenPage(ctx, s.Pages, cached, request.Kind, request.Name).Path
		}
	}
	return &OpenPage{Found: true, Path: path, Fields: fields}
}

// pageHoldOrDeferred reports whether the page is held or deferred beyond the
// auto-close floor.
func pageHoldOrDeferred(page reconcilePage, clock libtime.CurrentDateTimeGetter) bool {
	if page.Status == "hold" {
		return true
	}
	if page.DeferDate == "" {
		return false
	}
	now := time.Now()
	if clock != nil {
		now = clock.Now().Time()
	}
	return sweepgate.DeferredBeyond(
		now, sweepgate.Task{DeferDate: page.DeferDate}, DeferredAutoCloseFloor,
	)
}

// vaultByName resolves the configured vault the request names.
func (s *ReconcileSurface) vaultByName(
	ctx context.Context, name string,
) (Vault, bool, error) {
	if s.Vaults == nil {
		return Vault{}, false, errors.Errorf(ctx, "no vault lister is configured")
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return Vault{}, false, errors.Wrap(ctx, err, "list vaults")
	}
	vault, ok := openVaultByName(vaults, name)
	if !ok {
		return Vault{}, false, nil
	}
	return *vault, true, nil
}

// reconcileNoopDetail names why the decision chose nothing.
func reconcileNoopDetail(facts ReconcileFacts, actual RowActual) string {
	running, set := wantedRunning(facts)
	switch {
	case actual == RowActualUnknown:
		return "actual state unknown: left alone"
	case facts.HoldOrDeferred:
		return "row is held or deferred: nothing to open"
	case facts.Terminal && facts.Running:
		return "row is finished: it never counts as running"
	case !set:
		return "page carries no running key"
	case running:
		if facts.Mode == SpawnModeHeadless || facts.Mode == SpawnModeInteractive {
			if facts.ActualMode == RowModeUnknown || facts.ActualMode == "" {
				return "live session's mode unknown: left alone"
			}
		}
		if !facts.Running {
			return "already live: the operator's flag keeps the row running"
		}
		return "already live"
	default:
		return "no live session to close"
	}
}

// logResult writes the one Go-quoted line every reconcile logs.
func (s *ReconcileSurface) logResult(result ReconcileResult) {
	session := result.SessionID
	if session == "" {
		session = "-"
	}
	running := "unset"
	if result.RunningSet {
		running = strconv.FormatBool(result.Running)
	}
	mode := result.Mode
	if mode == "" {
		mode = "-"
	}
	actualMode := result.ActualMode
	if actualMode == "" {
		actualMode = "-"
	}
	line := JobLine(ReconcileJobName, "reconcile",
		"vault", result.Vault,
		"kind", result.Kind,
		"name", strconv.Quote(result.Name),
		"session", session,
		"running", running,
		"mode", mode,
		"actual_mode", actualMode,
		"force", strconv.FormatBool(result.Forced),
		"decision", result.Action,
		"result", result.Result,
		"detail", strconv.Quote(truncateRunes(result.Detail, maxReconcileLogDetail)),
	)
	if s.Logf != nil {
		s.Logf("%s", line)
		return
	}
	log.Printf("%s", line)
}
