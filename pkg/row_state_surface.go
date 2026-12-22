// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// RowStateRequest names the one row a row-state read asks about.
type RowStateRequest struct {
	Vault string
	Kind  string
	Name  string
}

// RowStateResult is the actual session state claude-wrapper reports for one
// row.
//
// State is one of the five RowSessionState values; SessionType and Pane are
// filled for a live (or closing) session and empty otherwise. Detail says why a
// row reads unknown.
type RowStateResult struct {
	Vault       string          `json:"vault"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	SessionID   string          `json:"session_id"`
	State       RowSessionState `json:"state"`
	SessionType RowSessionType  `json:"session_type"`
	Pane        string          `json:"pane"`
	// Dtach is true when dtach holds the session, so its tab can be closed and
	// opened again without ending it. Filled with Pane, for interactive sessions.
	Dtach  bool   `json:"dtach"`
	Detail string `json:"detail,omitempty"`
}

// RowStateSurface serves the per-row session-state read: one row's recorded
// session against the wrapper's own liveness sources, launch state and pane.
//
// It reads the page through vault-cli (`claude_session_id`, `running`,
// `status`, `defer_date`) and derives the state from the same liveness verdicts
// the reconcile decision reads, so the board and the fleet cannot disagree
// about whether a row has a live session. The state vocabulary and the
// derivation are in row_state.go.
type RowStateSurface struct {
	Vaults   VaultLister
	OwnVault DaemonVault
	// VaultCLI reads the page's frontmatter fields directly (`vault-cli <kind>
	// get`), never through vault-api's cached list.
	VaultCLI CommandRunner
	// Registry reads Claude Code's session registry.
	Registry SessionRegistry
	// Children lists the daemon's own child table. Nil skips it.
	Children func(ctx context.Context) ([]Session, error)
	// Heartbeats lists the heartbeat rows. Nil skips it.
	Heartbeats func(ctx context.Context) ([]HeartbeatRow, error)
	// LaunchState reports the launch-side state of one session id. Nil means
	// idle.
	LaunchState func(ctx context.Context, id string) LaunchState
	// Joiner resolves a registry pid to its WezTerm pane. Nil leaves the pane
	// empty.
	Joiner PaneJoiner
	// Now supplies the clock the defer check reads. Nil means wall clock.
	Now libtime.CurrentDateTimeGetter
}

// Serve answers the row's actual session state. A malformed request wraps
// ErrInvalidRowStateRequest before anything is read; any measurement failure is
// reported as state `unknown` with Detail, never as a state the wrapper could
// not prove.
func (s *RowStateSurface) Serve(
	ctx context.Context, request RowStateRequest,
) (RowStateResult, error) {
	request.Vault = strings.TrimSpace(request.Vault)
	request.Kind = strings.TrimSpace(request.Kind)
	request.Name = strings.TrimSpace(request.Name)
	if err := validateRowStateRequest(ctx, request); err != nil {
		return RowStateResult{}, err
	}
	result := RowStateResult{
		Vault: request.Vault, Kind: request.Kind, Name: request.Name,
		State: RowSessionStateUnknown,
	}
	vault, found, err := s.vaultByName(ctx, request.Vault)
	if err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	if !found {
		result.Detail = "vault " + request.Vault + " is not configured"
		return result, nil
	}
	if err := RefuseForeignVault(ctx, s.OwnVault, request.Vault, vault.Path); err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	page, err := s.readPage(ctx, request.Vault, request.Kind, request.Name)
	if err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	result.SessionID = page.SessionID
	if page.SessionID == "" {
		result.State = RowSessionStateNoSession
		return result, nil
	}
	children, err := s.children(ctx)
	if err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	heartbeats, err := s.heartbeats(ctx)
	if err != nil {
		// Corroboration only: a store outage must not hide a live worker.
		heartbeats = nil
	}
	verdicts, err := LivenessVerdicts(ctx, s.Registry, children, heartbeats)
	if err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	facts := RowStateFacts{
		SessionID:     page.SessionID,
		WantsClosed:   s.wantsClosed(page),
		LaunchState:   s.launchState(ctx, page.SessionID),
		Verdict:       verdictForID(verdicts, page.SessionID),
		Child:         childForID(children, page.SessionID),
		RegistryEntry: s.registryEntry(ctx, page.SessionID),
	}
	state, sessionType := DeriveRowSessionState(facts)
	result.State = state
	result.SessionType = sessionType
	if state == RowSessionStateLive || state == RowSessionStateClosing ||
		state == RowSessionStateStarting {
		result.Pane = s.paneFor(ctx, sessionType, facts.RegistryEntry)
		result.Dtach = s.dtachFor(ctx, sessionType, facts.RegistryEntry)
	}
	return result, nil
}

// readPage reads the page's frontmatter fields through vault-cli, which reads
// the file itself. `status` runs first and is the page-existence check.
func (s *RowStateSurface) readPage(
	ctx context.Context, vault, kind, name string,
) (reconcilePage, error) {
	get := func(key string) (string, error) {
		if s.VaultCLI == nil {
			return "", errors.Errorf(ctx, "vault-cli runner is not configured")
		}
		out, err := s.VaultCLI.Run(ctx, "vault-cli", "--vault", vault, kind, "get", "--", name, key)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "read %s %q field %s", kind, name, key)
		}
		return strings.TrimSpace(string(out)), nil
	}
	status, err := get("status")
	if err != nil {
		return reconcilePage{}, err
	}
	page := reconcilePage{Status: status}
	for _, field := range []struct {
		key  string
		dest *string
	}{
		{"claude_session_id", &page.SessionID},
		{"defer_date", &page.DeferDate},
	} {
		got, getErr := get(field.key)
		if getErr != nil {
			return reconcilePage{}, getErr
		}
		*field.dest = got
	}
	running, err := get("running")
	if err != nil {
		return reconcilePage{}, err
	}
	page.Running = running == "true"
	page.RunningSet = running == "true" || running == "false"
	if !page.RunningSet || page.Running {
		return page, nil
	}
	// Only a `running: false` page can be kept running by its flag, so only that
	// page pays for the two extra reads.
	if page.Flag, err = get("flag"); err != nil {
		return reconcilePage{}, err
	}
	if page.FlagSetBy, err = get("flag_set_by"); err != nil {
		return reconcilePage{}, err
	}
	return page, nil
}

// wantsClosed reports a page that asks its session to stop: `running: false`
// without the operator's flag,
// `status: hold`, or a defer beyond the auto-close floor.
func (s *RowStateSurface) wantsClosed(page reconcilePage) bool {
	if page.RunningSet && !page.Running && !page.operatorFlagged() {
		return true
	}
	if page.Status == "hold" {
		return true
	}
	if page.DeferDate == "" {
		return false
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now.Now().Time()
	}
	return sweepgate.DeferredBeyond(
		now, sweepgate.Task{DeferDate: page.DeferDate}, DeferredAutoCloseFloor,
	)
}

// children lists the daemon's child table, or nil when none is wired.
func (s *RowStateSurface) children(ctx context.Context) ([]Session, error) {
	if s.Children == nil {
		return nil, nil
	}
	listed, err := s.Children(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list children")
	}
	return listed, nil
}

// heartbeats lists the heartbeat rows, or nil when none is wired.
func (s *RowStateSurface) heartbeats(ctx context.Context) ([]HeartbeatRow, error) {
	if s.Heartbeats == nil {
		return nil, nil
	}
	rows, err := s.Heartbeats(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read heartbeats")
	}
	return rows, nil
}

// launchState answers the session's launch-side state, idle when none is wired.
func (s *RowStateSurface) launchState(ctx context.Context, id string) LaunchState {
	if s.LaunchState == nil {
		return LaunchStateIdle
	}
	return s.LaunchState(ctx, id)
}

// registryEntry returns the session's live registry entry, nil when absent or
// unreadable. An unreadable registry is reported by LivenessVerdicts, which
// runs first and turns the whole row unknown.
func (s *RowStateSurface) registryEntry(ctx context.Context, id string) *RegistryEntry {
	if s.Registry == nil {
		return nil
	}
	entries, err := s.Registry.Live(ctx)
	if err != nil {
		return nil
	}
	for i := range entries {
		if entries[i].SessionID == id {
			return &entries[i]
		}
	}
	return nil
}

// paneFor resolves the WezTerm pane id for an interactive live session's
// registry pid. A headless session has no pane; a join failure leaves the pane
// empty and never changes the state.
func (s *RowStateSurface) paneFor(
	ctx context.Context, sessionType RowSessionType, entry *RegistryEntry,
) string {
	if sessionType != RowSessionTypeInteractive || entry == nil || s.Joiner == nil {
		return ""
	}
	panes, err := s.Joiner.PanesForPIDs(ctx, []int{entry.PID})
	if err != nil {
		return ""
	}
	return panes[entry.PID]
}

// dtachFor reports whether dtach holds an interactive live session.
func (s *RowStateSurface) dtachFor(
	ctx context.Context, sessionType RowSessionType, entry *RegistryEntry,
) bool {
	if sessionType != RowSessionTypeInteractive || entry == nil {
		return false
	}
	return dtachHeld(ctx, s.Joiner, []int{entry.PID})[entry.PID]
}

// vaultByName resolves the configured vault the request names.
func (s *RowStateSurface) vaultByName(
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

// validateRowStateRequest refuses a request that names no page, an unknown
// kind, a value that could be read as a flag or split a line, or a vault or
// name longer than MaxReconcileFieldBytes.
func validateRowStateRequest(ctx context.Context, request RowStateRequest) error {
	switch request.Kind {
	case OpenKindTask, OpenKindGoal, OpenKindTopic:
	default:
		return errors.Wrapf(ctx, ErrInvalidRowStateRequest,
			"kind %q is not task, goal or topic", request.Kind)
	}
	if request.Vault == "" || strings.HasPrefix(request.Vault, "-") ||
		strings.ContainsAny(request.Vault, "\r\n\x00") {
		return errors.Wrapf(ctx, ErrInvalidRowStateRequest, "vault %q is empty or unsafe",
			request.Vault)
	}
	if request.Name == "" || strings.ContainsAny(request.Name, "\r\n\x00") {
		return errors.Wrapf(ctx, ErrInvalidRowStateRequest, "name %q is empty or unsafe",
			request.Name)
	}
	if len(request.Vault) > MaxReconcileFieldBytes {
		return errors.Wrapf(ctx, ErrInvalidRowStateRequest, "vault is %d bytes, over %d",
			len(request.Vault), MaxReconcileFieldBytes)
	}
	if len(request.Name) > MaxReconcileFieldBytes {
		return errors.Wrapf(ctx, ErrInvalidRowStateRequest, "name is %d bytes, over %d",
			len(request.Name), MaxReconcileFieldBytes)
	}
	return nil
}

// verdictForID returns the verdict for id, nil when no source names it.
func verdictForID(verdicts []LivenessVerdict, id string) *LivenessVerdict {
	for i := range verdicts {
		if verdicts[i].SessionID == id {
			return &verdicts[i]
		}
	}
	return nil
}

// childForID returns the child row for id, nil when absent.
func childForID(children []Session, id string) *Session {
	for i := range children {
		if children[i].ID == id {
			return &children[i]
		}
	}
	return nil
}
