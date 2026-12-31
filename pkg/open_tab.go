// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// OpenModeSource is the mode_source a REQUEST-mode open-endpoint spawn files in
// the spawn ledger, so a worker can be traced to the open that made it. The
// daemon's tick files `modeSourceFlaggedTick` instead — see `openModeSourceOr`.
const OpenModeSource = "open"

// openModeSourceOr is the ledger's `mode_source` for an open spawn: the caller's
// value when it named one, else the historical `open`.
//
// ⚠️ The distinction is load-bearing, not cosmetic. While every open spawn filed
// `open`, a population read over that bucket could not tell a manager's
// `/supervisor:open` from the daemon's reopen — and the tick's empty-spawner
// rows were read as a defect in the request path. Measured 2026-11-26.
func openModeSourceOr(source string) string {
	if strings.TrimSpace(source) != "" {
		return source
	}
	return OpenModeSource
}

// The ready-gated waits before a manager's start commands. The second goal
// command waits longer because the first one runs a planning turn.
const (
	openStartWait    = 60 * time.Second
	openGoalLoopWait = 300 * time.Second
)

// OpenTabRequest is one human or manager tab the open executor asks for.
// The window is already resolved (ResolveOpenWindow); this type never reads
// the role map.
type OpenTabRequest struct {
	// Kind is task, goal or topic; Role is human or manager.
	Kind string
	Role string
	// Subject is the page title; PagePath its absolute path.
	Subject  string
	PagePath string
	Vault    Vault
	WindowID int
	Chip     string
	// Resume is the recorded session id; empty on create.
	Resume string
	// ReplaceSessionID is the recorded session id the decision abandoned as
	// having no transcript: the page bind overwrites this exact id with the new
	// session's, so the next tick sees the live session instead of the dead id.
	ReplaceSessionID string
	// FirstStep is typed in front of a human row's work command.
	FirstStep string
	// TaskStatus is the task page's `status:`, for the terminal-task guard.
	TaskStatus       string
	OperatorNamed    bool
	SpawnerSessionID string
	// ModeSource is the ledger's `mode_source` for this row's spawn: `open` for
	// a request-mode open, `flagged-tick` for the daemon's tick. Empty keeps the
	// historical `open`, so a caller that does not name one is unchanged.
	ModeSource string
}

// OpenTabResult is what an opened tab produced.
type OpenTabResult struct {
	PaneID    string
	SessionID string
	TabName   string
	Launcher  string
	// Note reports a start command that was not sent; empty when every one landed.
	Note string
	// StartFailed reports that a start command did not reach the pane after the
	// bounded retries. It is the distinct failed-to-start outcome: the tab is open,
	// but its first turn never ran, so the caller must not report the row as
	// opened — it is reported to the flagged tick as a failure instead.
	StartFailed bool
	// Bind reports the page write the open performed itself, nil when it wrote
	// nothing (a topic row, an empty session id, or a row naming no page). It is
	// written BEFORE the start commands run, so a start command that never lands
	// cannot change it.
	Bind *OpenBind
}

// OpenTabOpener opens a human row's Direct tab or a manager's Managers tab.
type OpenTabOpener interface {
	Open(ctx context.Context, request OpenTabRequest) (*OpenTabResult, error)
}

// NewOpenTabOpener wires the tab half of the open endpoint.
func NewOpenTabOpener(
	tabs TabClient,
	registry SessionRegistry,
	vaults VaultLister,
	vaultAPI VaultTaskRows,
	caps SpawnCaps,
	ledger LedgerReader,
	scripts ScriptRunner,
	now libtime.CurrentDateTimeGetter,
	managerLauncherScript string,
	exitRecord string,
	spawnDirectory TabSpawnDirectory,
	ownerResolver OwnerResolver,
	binders ...OpenPageBinder,
) OpenTabOpener {
	opener := &openTabOpener{
		tabs:                  tabs,
		registry:              registry,
		vaults:                vaults,
		caps:                  caps,
		ledger:                ledger,
		scripts:               scripts,
		now:                   now,
		managerLauncherScript: managerLauncherScript,
		exitRecord:            exitRecord,
		sleep:                 time.Sleep,
		spawnDirectory:        spawnDirectory,
		ownerResolver:         ownerResolver,
		// Required, not optional: the topic ceiling and the human launcher both
		// read a row, and a nil index refuses every topic open and silently
		// downgrades every human row to the vault's default launcher. That is why
		// it is a positional parameter rather than a variadic option — a caller
		// cannot forget it and still compile.
		vaultAPI: vaultAPI,
	}
	// Variadic rather than an eleventh positional parameter: every existing call
	// site keeps compiling, and an opener built without a binder writes no bind.
	if len(binders) > 0 {
		opener.binder = binders[0]
	}
	return opener
}

type openTabOpener struct {
	tabs                  TabClient
	registry              SessionRegistry
	vaults                VaultLister
	caps                  SpawnCaps
	ledger                LedgerReader
	scripts               ScriptRunner
	now                   libtime.CurrentDateTimeGetter
	managerLauncherScript string
	exitRecord            string
	// binder stamps a goal manager's page at open time. Nil writes no bind, which
	// is the historical behaviour for every row but a goal tab.
	binder OpenPageBinder
	// sleep is the registration poll's wait, injected so a test clock and the
	// loop's notion of elapsed time are the same source.
	sleep func(time.Duration)
	// vaultAPI lists a vault's task rows, so a row's own `launcher:` is read from
	// the index instead of from its page. Nil is legal and fails closed: the
	// launcher chain falls through to the vault default rather than inventing one.
	vaultAPI VaultTaskRows
	// spawnDirectory records the role and owner this open knows for the tab, so
	// the tab record writer's first post carries both before the ledger row
	// exists.
	spawnDirectory TabSpawnDirectory
	// ownerResolver resolves a manager tab's owner from its spawner when the row
	// names no goal or topic subject.
	ownerResolver OwnerResolver
}

// Open opens one tab, following docs/open-endpoint.md § Human rows and
// § Manager rows.
//
// Every refusal is decided before the first side effect (the pane). From the
// moment the pane exists the tab is open, so all bookkeeping runs on a context
// detached from the caller and never returns an error.
func (o *openTabOpener) Open(
	ctx context.Context,
	request OpenTabRequest,
) (*OpenTabResult, error) {
	if err := validateOpenTabRequest(ctx, request); err != nil {
		return nil, err
	}
	if err := o.refuseFinishedTask(ctx, request); err != nil {
		return nil, err
	}
	launcher, err := o.resolveLauncher(ctx, request)
	if err != nil {
		return nil, err
	}
	if err := o.runTopicCeiling(ctx, request); err != nil {
		return nil, err
	}
	reservation, err := o.enforceCaps(ctx, request)
	if err != nil {
		return nil, err
	}
	tabName := openTabName(request)
	var preexisting map[string]struct{}
	if request.Resume == "" {
		// Snapshotted BEFORE the pane exists, so a session that registers under
		// this name in the gap is not adopted as ours.
		preexisting = PreexistingHolders(ctx, o.registry, tabName)
	}
	paneID, err := o.spawnTab(ctx, request, launcher, tabName)
	if err != nil {
		// The spawn never produced a session, so nothing will ever release the
		// admission reservation.
		releaseReservation(o.caps, reservation)
		return nil, err
	}
	tailCtx := context.WithoutCancel(ctx)
	result := &OpenTabResult{PaneID: paneID, TabName: tabName, Launcher: launcher}
	result.SessionID = o.resolveSessionID(tailCtx, request, tabName, preexisting)
	// Bound before the ledger post so the census releases the reservation on the
	// first pass that sees the session live, rather than counting it twice.
	bindReservation(o.caps, reservation, result.SessionID)
	// The ledger row lands BEFORE the owner lookup: a slow vault-api read must
	// not delay the row past the tab writer's 404-retry window.
	o.postLedger(tailCtx, request, result)
	o.recordSpawn(tailCtx, request, result.SessionID)
	// ⚠️ BEFORE sendStartCommands: by the time the start commands return, the
	// child's own work-on-goal turn may already have stamped the page, and a bind
	// read after that legitimately reports `appended` — indistinguishable from the
	// model-turn dependency this write exists to remove.
	result.Bind = o.bindPage(tailCtx, request, result.SessionID)
	result.Note, result.StartFailed = o.sendStartCommands(tailCtx, request, paneID)
	return result, nil
}

// bindPage records the opened session on the row's own page. A bind failure is
// reported on the result rather than returned: the tab is already open, so a bind
// error must not read to the caller as a failed open.
func (o *openTabOpener) bindPage(
	ctx context.Context,
	request OpenTabRequest,
	sessionID string,
) *OpenBind {
	if o.binder == nil {
		return nil
	}
	bind, err := o.binder.BindOpenedPage(ctx, request, sessionID)
	if err != nil {
		log.Printf("WARNING: open tab: bind page %q failed: %v", request.Subject, err)
		return &OpenBind{
			Task:      request.Subject,
			SessionID: sessionID,
			Action:    OpenBindFailed,
			Error:     err.Error(),
		}
	}
	return bind
}

// validateOpenTabRequest refuses a request no tab can serve.
func validateOpenTabRequest(ctx context.Context, request OpenTabRequest) error {
	if err := RefuseAgentTab(ctx, request.Role); err != nil {
		return err
	}
	role := strings.TrimSpace(request.Role)
	if role != RoleHuman && role != RoleManager {
		return errors.Errorf(ctx, "open tab: role %q has no tab", request.Role)
	}
	if strings.TrimSpace(request.Vault.Path) == "" {
		return errors.Errorf(
			ctx, "open tab: vault %q has no path, so the tab has no cwd", request.Vault.Name,
		)
	}
	return nil
}

// refuseFinishedTask applies the terminal-task resume guard to a task row.
func (o *openTabOpener) refuseFinishedTask(
	ctx context.Context,
	request OpenTabRequest,
) error {
	if request.Kind != OpenKindTask || request.Resume == "" {
		return nil
	}
	return refuseTerminalTask(ctx, request.Resume, &TaskRef{
		Title:  request.Subject,
		Status: request.TaskStatus,
		Vault:  request.Vault.Name,
	})
}

// resolveLauncher picks the launcher for the row's role.
func (o *openTabOpener) resolveLauncher(
	ctx context.Context,
	request OpenTabRequest,
) (string, error) {
	if strings.TrimSpace(request.Role) == RoleManager {
		return o.managerLauncher(ctx, request)
	}
	launcher, _, err := humanLauncher(ctx, o.vaultAPI, &request.Vault, request.Subject)
	return launcher, err
}

// humanLauncher resolves the launcher for a non-manager tab row: the task's own
// `launcher:`, then the vault's worker default (`worker_launcher`), then
// `claude_script`.
//
// A `role: human` row is NOT special-cased any more (operator ruling 2026-11-20):
// it resolves exactly like a worker, so only an explicit `launcher:` overrides the
// worker default. The previous rule sent every human row to the `-claude` sibling,
// which put routine operator rows on Opus 5.5 for no reason.
func humanLauncher(
	ctx context.Context,
	rows VaultTaskRows,
	vault *Vault,
	subject string,
) (launcher, source string, err error) {
	if value, readErr := TaskLauncher(ctx, rows, vault.Name, subject); readErr == nil &&
		strings.TrimSpace(value) != "" {
		if err := validateLauncher(ctx, value, "launcher", vault.Name); err != nil {
			return "", "", err
		}
		return value, "task", nil
	}
	return launcherForVault(ctx, vault)
}

// managerLauncher resolves the launcher a manager row opens on in-process — the
// Go home of manager-launcher.py's resolve (pkg.ManagerLauncherResolveOwn). The
// Python script is no longer executed here.
func (o *openTabOpener) managerLauncher(
	ctx context.Context,
	request OpenTabRequest,
) (string, error) {
	if strings.TrimSpace(request.Vault.ManagerLauncher) == "" {
		return "", errors.Errorf(
			ctx,
			"vault %q has no manager_launcher in vault-cli config, so no manager launcher can be resolved",
			request.Vault.Name,
		)
	}
	own, ownErr := o.managerLauncherOwn(ctx, request)
	if ownErr != nil {
		return "", ownErr
	}
	launcher, refusal := ManagerLauncherResolveOwn(
		request.Vault.ManagerLauncher,
		own,
		"manager-default",
	)
	if launcher == "" {
		return "", errors.Errorf(ctx, "%s", refusal)
	}
	if err := validateLauncher(ctx, launcher, "manager_launcher", request.Vault.Name); err != nil {
		return "", err
	}
	return launcher, nil
}

// runTopicCeiling refuses a topic create whose page is missing.
//
// Ported in-process from scripts/topic-spawn.py on the goal manager's 2026-12-10
// ruling (Go-native, not a faithful exec). Two of the script's three checks are
// deliberately NOT reproduced, for the same reason: this package already runs
// them.
//
//   - The manager ceiling is enforced by enforceCaps, which runs immediately
//     after this call against the same `maxManagersSoft` config. It counts from
//     the spawn ledger rather than the Python board's `--manager-count`, so the two
//     counts CAN disagree — the divergence is recorded on
//     TestTopicCeilingCountsCanDisagree. Only the Go count decides now.
//   - The flag gate was already dead on this path: the wrapper always passed
//     `--hand-run`, which skipped it.
//
// ⚠️ The page test is now the INDEX's, not a `page_type: topic` frontmatter read:
// a page vault-api lists as a topic IS a topic page, because the list is built
// from the vault's configured topics directory. That is one definition instead of
// two, but it is a deliberate relaxation — a stray page sitting in that directory
// without the marker used to be refused and now passes. Named here so the change
// is reversible; the alternative was keeping a frontmatter parser on this path.
func (o *openTabOpener) runTopicCeiling(ctx context.Context, request OpenTabRequest) error {
	if request.Kind != OpenKindTopic || request.Resume != "" {
		return nil
	}
	found, err := topicPageExists(ctx, o.vaultAPI, request.Vault.Name, request.Subject)
	if err != nil {
		return errors.Wrap(ctx, err, "resolve the topic page")
	}
	if !found {
		return errors.Errorf(
			ctx, "no topic page %q in vault %q", request.Subject, request.Vault.Name)
	}
	return nil
}

// topicPageExists reports whether the vault's index lists a topic page for the
// subject, compared case-insensitively — docs/subject-resolution.md § The page
// test. An unreadable index is an error, never "no page": the two answers lead to
// opposite outcomes, and only one of them is a refusal the caller can act on.
func topicPageExists(
	ctx context.Context,
	rows VaultTaskRows,
	vaultName, subject string,
) (bool, error) {
	want := strings.ToLower(strings.TrimSpace(subject))
	if want == "" {
		return false, nil
	}
	if rows == nil {
		return false, ErrVaultAPIUnavailable
	}
	list, err := rows.ListVault(ctx, "topic", vaultName)
	if err != nil {
		return false, err
	}
	for _, row := range list {
		if strings.ToLower(strings.TrimSpace(row.Title)) == want {
			return true, nil
		}
	}
	return false, nil
}

// enforceCaps runs the shared caps guard for the row's role.
//
// It returns the admission reservation id; the caller binds it to the session the
// tab registers under, so the census releases it once that session is live.
func (o *openTabOpener) enforceCaps(ctx context.Context, request OpenTabRequest) (string, error) {
	if strings.TrimSpace(request.Role) != RoleManager {
		return enforceSpawnCaps(ctx, o.caps, SpawnModeInteractive, nil, request.OperatorNamed)
	}
	kind := managerKindForOpenKind(request.Kind)
	return enforceSpawnCaps(
		ctx,
		o.caps,
		SpawnModeInteractive,
		func(ctx context.Context) (string, []string) {
			return kind, o.vaultRoots(ctx)
		},
		request.OperatorNamed,
	)
}

// managerKindForOpenKind maps a goal or topic open to its manager cap kind.
func managerKindForOpenKind(kind string) string {
	if kind == OpenKindTopic {
		return ManagerKindTopic
	}
	return ManagerKindGoal
}

// vaultRoots mirrors RosterToolServer.vaultRoots: the configured vault paths,
// or nil when the lister is absent or the list cannot be read.
func (o *openTabOpener) vaultRoots(ctx context.Context) []string {
	if o.vaults == nil {
		return nil
	}
	vaults, err := o.vaults.List(ctx)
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

// openTabName is the tab title the row opens under.
//
// A manager's title carries its tier — `<Subject> Goal Manager` or
// `<Subject> Topic Manager` — so the operator reads the tier from the tab bar
// without opening the page. A worker's title stays the bare subject.
func openTabName(request OpenTabRequest) string {
	if strings.TrimSpace(request.Role) != RoleManager {
		return request.Subject
	}
	return ManagerName(request.Subject, request.Kind)
}

// openTabColour is the `/color` command a tab starts with, or "" for none.
func openTabColour(chip string) string {
	if chip == "" {
		return ""
	}
	return "/color " + chip
}

// spawnTab opens the pane and refuses a spawn that named no pane.
func (o *openTabOpener) spawnTab(
	ctx context.Context,
	request OpenTabRequest,
	launcher string,
	tabName string,
) (string, error) {
	windowID := request.WindowID
	paneID, err := o.tabs.Spawn(ctx, TabSpawnOptions{
		Cwd:             request.Vault.Path,
		Launcher:        launcher,
		TabName:         tabName,
		Prompt:          openTabColour(request.Chip),
		WindowID:        &windowID,
		ExitRecord:      o.exitRecord,
		Resume:          request.Resume,
		ResetSessionEnv: true,
	})
	if err != nil {
		return "", err
	}
	if err := requirePaneID(ctx, paneID); err != nil {
		return "", err
	}
	return paneID, nil
}

// resolveSessionID is the resumed id, or the id the new tab registers under.
func (o *openTabOpener) resolveSessionID(
	ctx context.Context,
	request OpenTabRequest,
	tabName string,
	preexisting map[string]struct{},
) string {
	if request.Resume != "" {
		return request.Resume
	}
	return awaitTabRegistration(ctx, o.registry, o.now, o.sleep, tabName, preexisting)
}

// recordSpawn remembers the role and owner this open knows for the tab, so the
// tab record writer's first post carries both without waiting for the ledger row.
//
// ⚠️ A RESUME records nothing: the resumed session already has its own ledger
// row and page stamps, and this request's role, kind and subject describe the
// row that was opened, not necessarily the resumed session — recording them
// would freeze a resumed tab on the wrong owner.
func (o *openTabOpener) recordSpawn(
	ctx context.Context,
	request OpenTabRequest,
	sessionID string,
) {
	if o.spawnDirectory == nil || sessionID == "" {
		return
	}
	if strings.TrimSpace(request.Resume) != "" {
		return
	}
	ownerCtx, cancel := context.WithTimeout(ctx, tabOwnerLookupTimeout)
	defer cancel()
	owner := tabSpawnOwner(
		ownerCtx, request.Role, request.Kind, request.Subject, request.SpawnerSessionID,
		request.Vault.Path, o.ownerResolver,
	)
	o.spawnDirectory.Record(sessionID, request.Role, owner)
}

// postLedger files the open's spawn row. Best-effort: a failure is logged and
// never returned, because the tab is already open.
func (o *openTabOpener) postLedger(
	ctx context.Context,
	request OpenTabRequest,
	result *OpenTabResult,
) {
	if result.SessionID == "" || o.ledger == nil {
		return
	}
	if err := o.ledger.Post(ctx, request.SpawnerSessionID, LedgerRow{
		SessionID:   result.SessionID,
		AgentID:     result.SessionID,
		Label:       result.TabName,
		Cwd:         request.Vault.Path,
		Mode:        SpawnModeInteractive,
		ModeSource:  openModeSourceOr(request.ModeSource),
		Launcher:    result.Launcher,
		PaneID:      result.PaneID,
		Role:        request.Role,
		ResumedFrom: request.Resume,
		Location:    "local",
		SpawnedAt:   o.now.Now().Time().UTC().Format(time.RFC3339),
	}); err != nil {
		log.Printf(
			"WARNING: the ledger row for open session %s could not be written: %v",
			result.SessionID,
			err,
		)
	}
}

// openStartCommand is one ready-gated start command and the wait before it.
type openStartCommand struct {
	text string
	wait time.Duration
}

// openStartCommands is the § Manager rows / § Human rows command table.
func openStartCommands(request OpenTabRequest) []openStartCommand {
	switch request.Kind {
	case OpenKindGoal:
		return []openStartCommand{
			{text: goalWorkCommand(request.Subject), wait: openStartWait},
			{text: goalLoopCommand(request.Subject), wait: openGoalLoopWait},
		}
	case OpenKindTopic:
		return []openStartCommand{
			{text: goalLoopCommand(request.Subject), wait: openStartWait},
		}
	default:
		return []openStartCommand{
			{text: taskWorkCommand(request), wait: openStartWait},
		}
	}
}

// taskWorkCommand is the human row's work command, with the first step in front.
func taskWorkCommand(request OpenTabRequest) string {
	command := fmt.Sprintf(`/vault-cli:work-on-task "%s"`, request.Subject)
	if request.FirstStep == "" {
		return command
	}
	return request.FirstStep + "\n\n" + command
}

// goalWorkCommand is the goal manager's first start command.
func goalWorkCommand(subject string) string {
	return fmt.Sprintf(`/vault-cli:work-on-goal "%s"`, subject)
}

// goalLoopCommand arms a goal or topic manager's loop.
func goalLoopCommand(subject string) string {
	return fmt.Sprintf(`/supervisor:goal-loop "%s"`, subject)
}

// sendStartCommands sends the row's commands in order, ready-gated, and stops
// at the first one that never reaches a ready composer. A failure is a Note,
// never an error: the tab is open. The returned bool is the distinct
// failed-to-start outcome the flagged tick reads — the tab opened, but its first
// turn never ran, so the row must not be reported as opened.
//
// A pane that can never receive its command (PaneDeadError: its process ended,
// or the mux no longer knows it) is closed, so repeated failed ticks leave at
// most one tab instead of one dead tab per attempt (measured 2026-12-31: five
// attempts left five tabs for one goal). A pane that is merely still booting is
// left open — its remedy is a re-send into the same pane.
func (o *openTabOpener) sendStartCommands(
	ctx context.Context,
	request OpenTabRequest,
	paneID string,
) (string, bool) {
	for _, command := range openStartCommands(request) {
		if err := SendWhenReadyWithin(
			ctx, o.tabs, paneID, command.text, o.now, command.wait,
		); err != nil {
			note := fmt.Sprintf("start command %q not sent: %v", command.text, err)
			if o.closeDeadPane(ctx, paneID, err) {
				note += " (the dead tab was closed)"
			}
			log.Printf("WARNING: open tab pane %s: start failed: %s", paneID, note)
			return note, true
		}
	}
	return "", false
}

// paneCloser is the optional capability to close a pane a failed open created.
// A TabClient without it (test doubles) leaves the pane open, which is the
// historical behaviour.
type paneCloser interface {
	Kill(ctx context.Context, paneID string) error
}

// closeDeadPane closes the pane a failed start left behind when that pane can
// never receive its command. It reports whether the pane was closed.
func (o *openTabOpener) closeDeadPane(ctx context.Context, paneID string, startErr error) bool {
	var dead *PaneDeadError
	if !errors.As(startErr, &dead) {
		return false
	}
	closer, ok := o.tabs.(paneCloser)
	if !ok {
		return false
	}
	if err := closer.Kill(ctx, paneID); err != nil {
		log.Printf("WARNING: open tab pane %s: could not close the dead tab: %v", paneID, err)
		return false
	}
	return true
}
