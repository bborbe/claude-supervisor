// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strconv"
	"strings"
	"sync"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// MaxRowStateBatchRows bounds one batch row-state request. The board polls a
// vault view of a few hundred rows; a request above this cap is malformed.
const MaxRowStateBatchRows = 2000

// RowStateBatchRequest asks for the actual session state of many rows in one
// call. Each row carries its own vault so an all-vaults board view fits one
// request.
type RowStateBatchRequest struct {
	Rows []RowStateRequest `json:"rows"`
}

// RowStateBatchResult answers the batch in request order.
type RowStateBatchResult struct {
	Rows []RowStateResult `json:"rows"`
}

// RowStateRowsSource lists a vault's rows of one kind from the vault index.
type RowStateRowsSource interface {
	ListRows(ctx context.Context, kind, vault string) ([]VaultAPIRow, error)
}

// VaultAPIRowStateSource lists rows through the vault-api client.
type VaultAPIRowStateSource struct {
	Client HTTPVaultAPIClient
}

// rowStateListFields is the projection the batch reads: only the fields the
// derivation uses, so the list payload stays small.
var rowStateListFields = []string{
	"id", "title", "status", "claude_session_id", "running", "running_set", "defer_date",
	"flag", "flag_set_by", "mode",
}

// ListRows lists the rows of one kind in one vault. A vault-api that does not
// serve one of the projected fields answers 400 unknown_field; that falls back
// to the full vault list so the batch keeps working against an older index.
func (s VaultAPIRowStateSource) ListRows(
	ctx context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	rows, err := s.Client.ListVaultFields(ctx, kind, vault, rowStateListFields)
	if err != nil && stderrors.Is(err, ErrVaultAPIUnknownField) {
		return s.Client.ListVault(ctx, kind, vault)
	}
	return rows, err
}

// RowStateBatchSurface serves the batch row-state read: many rows' actual
// session state in one call, reading each vault's rows once through the vault
// index and the liveness sources once for the whole batch.
type RowStateBatchSurface struct {
	Vaults   VaultLister
	OwnVault DaemonVault
	Rows     RowStateRowsSource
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

	// titleIndexes keeps the title index of each vault+kind group while the row
	// list is the same slice. The row source serves one cached slice for its
	// TTL, and the board's batches arrive inside that TTL, so rebuilding the
	// index per batch re-walked thousands of rows for the same answer: 4.42 s
	// (5.93 % of one core) on the v0.587.3 300 s profile.
	titleIndexes rowStateTitleIndexCache
}

// rowStateTitleIndexCache holds one title index per vault+kind group, keyed by
// the row list it was built from. A slice returned again by the row source is
// the same list, so the index is reused; a new slice rebuilds it.
type rowStateTitleIndexCache struct {
	mu      sync.Mutex
	byGroup map[rowStateGroup]rowStateTitleIndex
}

// rowStateTitleIndex pairs an index with the row list it indexes. Holding the
// list keeps its backing array alive, so a later slice at the same address
// cannot be a different list.
type rowStateTitleIndex struct {
	rows  []VaultAPIRow
	index map[string]int
}

// indexFor returns the title index of rows for group, reusing the cached index
// when rows is the same list.
func (c *rowStateTitleIndexCache) indexFor(
	group rowStateGroup, rows []VaultAPIRow,
) map[string]int {
	c.mu.Lock()
	entry, cached := c.byGroup[group]
	c.mu.Unlock()
	if cached && sameRowList(entry.rows, rows) {
		return entry.index
	}
	index := indexRowsByTitle(rows)
	c.mu.Lock()
	if c.byGroup == nil {
		c.byGroup = map[rowStateGroup]rowStateTitleIndex{}
	}
	c.byGroup[group] = rowStateTitleIndex{rows: rows, index: index}
	c.mu.Unlock()
	return index
}

// sameRowList reports whether a and b are the same row list.
func sameRowList(a, b []VaultAPIRow) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// ServeBatch answers every requested row in request order. A malformed request
// wraps ErrInvalidRowStateRequest; any measurement failure is reported per row
// as state unknown with a detail, never as a state the wrapper could not prove.
func (s *RowStateBatchSurface) ServeBatch(
	ctx context.Context, request RowStateBatchRequest,
) (RowStateBatchResult, error) {
	if len(request.Rows) > MaxRowStateBatchRows {
		return RowStateBatchResult{}, errors.Wrapf(ctx, ErrInvalidRowStateRequest,
			"batch has %d rows, over %d", len(request.Rows), MaxRowStateBatchRows)
	}
	groupCounts := map[rowStateGroup]int{}
	for i := range request.Rows {
		request.Rows[i].Vault = strings.TrimSpace(request.Rows[i].Vault)
		request.Rows[i].Kind = strings.TrimSpace(request.Rows[i].Kind)
		request.Rows[i].Name = strings.TrimSpace(request.Rows[i].Name)
		if err := validateRowStateRequest(ctx, request.Rows[i]); err != nil {
			return RowStateBatchResult{}, err
		}
		groupCounts[rowStateGroup{vault: request.Rows[i].Vault, kind: request.Rows[i].Kind}]++
	}
	result := RowStateBatchResult{Rows: make([]RowStateResult, 0, len(request.Rows))}
	if len(request.Rows) == 0 {
		return result, nil
	}

	vaults, vaultErr := s.listVaults(ctx)
	rowsByGroup := map[rowStateGroup][]VaultAPIRow{}
	groupErr := map[rowStateGroup]error{}
	children, childrenErr := s.listChildren(ctx)
	heartbeats, heartbeatErr := s.listHeartbeats(ctx)
	// One pid-checked registry read per batch serves both the verdicts and the
	// per-row entry: LivenessVerdicts reads the registry itself, and calling it
	// plus registryEntries ran the read twice on every batch.
	var live []RegistryEntry
	var liveErr error
	if s.Registry != nil {
		live, liveErr = s.Registry.Live(ctx)
	}
	var verdicts []LivenessVerdict
	var verdictErr error
	if childrenErr == nil && heartbeatErr == nil {
		if s.Registry == nil {
			verdictErr = errors.Errorf(ctx, "session registry is required")
		} else if liveErr != nil {
			verdictErr = errors.Wrapf(ctx, liveErr, "read live registry entries failed")
		} else {
			verdicts = LivenessVerdictsFromEntries(live, children, heartbeats)
		}
	}
	entriesByID := registryEntryPointersByID(live)

	pendingPanes := make([]rowStatePaneCandidate, 0)
	// Every row of the same vault resolves the same vault and runs the same
	// foreign-vault check, which resolves symlinks on disk (EvalSymlinks). One
	// check per vault per batch replaces one filesystem walk per row.
	vaultChecks := map[string]rowStateVaultCheck{}
	// One title index per (vault, kind) group replaces a linear row scan per
	// row. It maps title to the row's index so the 872-byte row is not copied
	// into the map, and a group asked for one row keeps the plain scan rather
	// than building an index over the whole list.
	for i := range request.Rows {
		req := request.Rows[i]
		res := RowStateResult{
			Vault: req.Vault, Kind: req.Kind, Name: req.Name,
			State: RowSessionStateUnknown,
		}
		if vaultErr != nil {
			res.Detail = vaultErr.Error()
			result.Rows = append(result.Rows, res)
			continue
		}
		check, checked := vaultChecks[req.Vault]
		if !checked {
			vault, found := openVaultByName(vaults, req.Vault)
			check = rowStateVaultCheck{found: found}
			if found {
				check.refusal = RefuseForeignVault(ctx, s.OwnVault, req.Vault, vault.Path)
			}
			vaultChecks[req.Vault] = check
		}
		if !check.found {
			res.Detail = "vault " + req.Vault + " is not configured"
			result.Rows = append(result.Rows, res)
			continue
		}
		if check.refusal != nil {
			res.Detail = check.refusal.Error()
			result.Rows = append(result.Rows, res)
			continue
		}
		group := rowStateGroup{vault: req.Vault, kind: req.Kind}
		rows, loaded := rowsByGroup[group]
		if !loaded {
			var err error
			rows, err = s.listRows(ctx, req.Kind, req.Vault)
			rowsByGroup[group] = rows
			groupErr[group] = err
		}
		if err := groupErr[group]; err != nil {
			res.Detail = err.Error()
			result.Rows = append(result.Rows, res)
			continue
		}
		var row VaultAPIRow
		var ok bool
		if groupCounts[group] > 1 {
			index := s.titleIndexes.indexFor(group, rows)
			if at, found := index[req.Name]; found {
				row, ok = rows[at], true
			}
		} else {
			row, ok = rowByTitle(rows, req.Name)
		}
		if !ok {
			res.Detail = "page " + req.Name + " not found in vault " + req.Vault
			result.Rows = append(result.Rows, res)
			continue
		}
		res.SessionID = row.SessionID
		if row.SessionID == "" {
			res.State = RowSessionStateNoSession
			result.Rows = append(result.Rows, res)
			continue
		}
		if childrenErr != nil {
			res.Detail = childrenErr.Error()
			result.Rows = append(result.Rows, res)
			continue
		}
		if verdictErr != nil {
			res.Detail = verdictErr.Error()
			result.Rows = append(result.Rows, res)
			continue
		}
		entry := entriesByID[row.SessionID]
		facts := RowStateFacts{
			SessionID:     row.SessionID,
			WantsClosed:   s.wantsClosed(row),
			LaunchState:   s.launchState(ctx, row.SessionID),
			Verdict:       verdictForID(verdicts, row.SessionID),
			Child:         childForID(children, row.SessionID),
			RegistryEntry: entry,
			Mode:          row.Mode,
		}
		state, sessionType := DeriveRowSessionState(facts)
		res.State = state
		res.SessionType = sessionType
		result.Rows = append(result.Rows, res)
		if state == RowSessionStateLive || state == RowSessionStateClosing ||
			state == RowSessionStateStarting {
			pendingPanes = append(pendingPanes, rowStatePaneCandidate{index: i, entry: entry})
		}
	}
	s.fillPanes(ctx, result.Rows, pendingPanes)
	return result, nil
}

// rowStateGroup keys one vault list read.
type rowStateGroup struct {
	vault string
	kind  string
}

// rowStateVaultCheck is one batch's resolved-vault answer and foreign-vault
// verdict for a requested vault name.
type rowStateVaultCheck struct {
	found   bool
	refusal error
}

// indexRowsByTitle maps a group's rows by title to the row's index, keeping
// the FIRST row a title carries — the same answer rowByTitle gives, without a
// linear scan per row.
func indexRowsByTitle(rows []VaultAPIRow) map[string]int {
	index := make(map[string]int, len(rows))
	for i := range rows {
		if _, exists := index[rows[i].Title]; exists {
			continue
		}
		index[rows[i].Title] = i
	}
	return index
}

// rowStatePaneCandidate is one result row whose pane is resolved after the
// batch, so every interactive row shares one join call.
type rowStatePaneCandidate struct {
	index int
	entry *RegistryEntry
}

// fillPanes resolves every interactive row's pane in one join call.
func (s *RowStateBatchSurface) fillPanes(
	ctx context.Context,
	results []RowStateResult,
	candidates []rowStatePaneCandidate,
) {
	if len(candidates) == 0 || s.Joiner == nil {
		return
	}
	pids := make([]int, 0, len(candidates))
	seen := map[int]bool{}
	for _, candidate := range candidates {
		if candidate.entry == nil || candidate.entry.PID == 0 {
			continue
		}
		if results[candidate.index].SessionType != RowSessionTypeInteractive {
			continue
		}
		if !seen[candidate.entry.PID] {
			seen[candidate.entry.PID] = true
			pids = append(pids, candidate.entry.PID)
		}
	}
	if len(pids) == 0 {
		return
	}
	held := dtachHeld(ctx, s.Joiner, pids)
	panes, err := s.Joiner.PanesForPIDs(ctx, pids)
	if err != nil {
		// A failed pane read leaves the panes empty; whether dtach holds a session
		// does not depend on it.
		panes = nil
	}
	for _, candidate := range candidates {
		if candidate.entry == nil {
			continue
		}
		if results[candidate.index].SessionType != RowSessionTypeInteractive {
			continue
		}
		results[candidate.index].Pane = panes[candidate.entry.PID]
		results[candidate.index].Dtach = held[candidate.entry.PID]
	}
}

// wantsClosed reports a page that asks its session to stop: `running: false`
// without the operator's flag, `status: hold`, or a defer beyond the auto-close floor.
func (s *RowStateBatchSurface) wantsClosed(row VaultAPIRow) bool {
	page := reconcilePage{
		Running:    row.Running,
		RunningSet: row.RunningSet,
		Status:     row.Status,
		DeferDate:  row.DeferDate,
		SessionID:  row.SessionID,
		Flag:       strconv.FormatBool(row.Flag),
		FlagSetBy:  row.FlagSetBy,
	}
	single := RowStateSurface{Now: s.Now}
	return single.wantsClosed(page)
}

func (s *RowStateBatchSurface) listVaults(ctx context.Context) ([]Vault, error) {
	if s.Vaults == nil {
		return nil, errors.Errorf(ctx, "no vault lister is configured")
	}
	vaults, err := s.Vaults.List(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list vaults")
	}
	return vaults, nil
}

func (s *RowStateBatchSurface) listRows(
	ctx context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	if s.Rows == nil {
		return nil, errors.Errorf(ctx, "no row source is configured")
	}
	rows, err := s.Rows.ListRows(ctx, kind, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list %s rows of vault %s", kind, vault)
	}
	return rows, nil
}

func (s *RowStateBatchSurface) listChildren(ctx context.Context) ([]Session, error) {
	if s.Children == nil {
		return nil, nil
	}
	children, err := s.Children(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list children")
	}
	return children, nil
}

func (s *RowStateBatchSurface) listHeartbeats(ctx context.Context) ([]HeartbeatRow, error) {
	if s.Heartbeats == nil {
		return nil, nil
	}
	rows, err := s.Heartbeats(ctx)
	if err != nil {
		// Corroboration only: a store outage must not hide a live worker.
		return nil, nil
	}
	return rows, nil
}

func (s *RowStateBatchSurface) launchState(ctx context.Context, id string) LaunchState {
	if s.LaunchState == nil {
		return LaunchStateIdle
	}
	return s.LaunchState(ctx, id)
}

// registryEntryPointersByID maps live registry entries by session id, from a
// read the batch already made.
func registryEntryPointersByID(live []RegistryEntry) map[string]*RegistryEntry {
	entries := map[string]*RegistryEntry{}
	for i := range live {
		entry := live[i]
		entries[entry.SessionID] = &entry
	}
	return entries
}

func rowByTitle(rows []VaultAPIRow, name string) (VaultAPIRow, bool) {
	for i := range rows {
		if rows[i].Title == name {
			return rows[i], true
		}
	}
	return VaultAPIRow{}, false
}
