// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// VaultScopedTaskLister is the part of HTTPVaultAPIClient the anchored-task
// resolver needs.
//
// A narrow interface declared where it is used, rather than a fourth entry on
// VaultAPIClient: the resolver wants a vault-scoped list plus a record read, and
// widening the shared interface would force a new method onto every test fake in
// the tree for a call only this resolver makes.
type VaultScopedTaskLister interface {
	ListVault(ctx context.Context, kind string, vault string) ([]VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (VaultAPIPage, error)
}

// vaultTaskFieldLister is the optional projected half of the vault-api client.
//
// HTTPVaultAPIClient serves a vault-scoped task list narrowed to the named
// fields; a lister that does not implement it (a test fake, an older client)
// keeps working through the full-row fallback in readVaults.
type vaultTaskFieldLister interface {
	ListVaultFields(
		ctx context.Context, kind, vault string, fields []string,
	) ([]VaultAPIRow, error)
}

// anchoredTaskLookupFields is the projection readVaults asks vault-api for: the
// fields resolveFrom reads (id, status, claude_session_id, defer_date, path).
//
// The full vault task list is 13.98 MB of JSON for private-personal (measured
// 2026-12-14) while this projection is a fraction of it; the v0.597.4 300 s
// profile put ListVault at 0.38 s, 0.37 s of it this resolver's full-row read.
var anchoredTaskLookupFields = []string{
	"id", "status", "claude_session_id", "defer_date", "path",
}

// NewVaultAPIAnchoredTaskResolver resolves the anchored task through vault-api
// instead of scanning task directories.
//
// It answers the same question as NewDirAnchoredTaskResolver — which task page
// carries this session id — but the page's frontmatter is read by vault-api, so
// this process no longer carries a second definition of a vault page.
//
// It takes a list of vaults for the same reason the directory resolver takes a
// list of directories: a daemon serving several families anchors sessions in
// more than one vault, and a match in any of them is a match. Each vault is
// listed separately, scoped server-side, which is what keeps the read cheaper
// than the directory scan it replaces (measured 2026-12-11: 15,354 items /
// 10.5 MB / 0.19–0.77 s for one vault against 61,719 items / 42 MB / 2.4–3.9 s
// across all ten).
func NewVaultAPIAnchoredTaskResolver(
	client VaultScopedTaskLister,
	vaults []string,
) AnchoredTaskResolver {
	return &vaultAPIAnchoredTaskResolver{client: client, vaults: vaults}
}

type vaultAPIAnchoredTaskResolver struct {
	client VaultScopedTaskLister
	vaults []string
}

// Resolve returns the task a session is anchored on.
//
// A vault-api outage is returned as an error, never as an empty answer: an
// outage read as "no anchored task" would let the close-on-terminal sweep
// conclude the session has no task and act on that, which is the opposite of the
// truth. Callers already treat a resolver error as "cannot tell" and skip.
//
// One deliberate difference from the directory resolver: it counts a match only
// when it can READ the page's frontmatter, because the read is where it learns
// the session id. Here the session id arrives with the list, so a match is
// established there; a page whose record then fails to load keeps its match and
// reports an empty Progress, which the continuation already treats as "unchanged"
// rather than as movement. The row exists either way, so dropping it would
// change the match count — a verdict change this conversion must not make.
func (r *vaultAPIAnchoredTaskResolver) Resolve(
	ctx context.Context,
	sessionID string,
) (AnchoredTask, error) {
	return r.resolveFrom(ctx, sessionID, r.readVaults(ctx))
}

// AnchoredTaskBulkResolver resolves a whole batch of sessions from ONE read per
// vault.
//
// It exists because the single-session Resolve costs a whole-vault download per
// call, and the close-on-terminal reaper calls it once per live session per tick.
// Measured 2026-12-12 on v0.465.0 (pid 172, cumulative `alloc_space`),
// `HTTPVaultAPIClient.get` was 41.71 % of the daemon's allocation and the
// reaper's `ListVault` was 45.36 % of that chain — the single largest caller of
// it, and unowned by any other row. The directory resolver this replaced parsed
// every page again on each call for exactly this reason ("Resolve runs once per
// live session per reaper tick"); the vault-api conversion answers every session
// from one download instead.
//
// The rows are identical to what per-session Resolve would have read: same
// vaults, same order, same page reads. Only the number of downloads changes.
type AnchoredTaskBulkResolver interface {
	// ResolveAll answers every id in one pass. A session whose vault read failed
	// appears in the second map, which is the "cannot tell" answer Resolve
	// returns as an error; it is never silently absent from both.
	ResolveAll(
		ctx context.Context,
		sessionIDs []string,
	) (map[string]AnchoredTask, map[string]error)
}

// ResolveAll answers every session id from one list read per vault.
func (r *vaultAPIAnchoredTaskResolver) ResolveAll(
	ctx context.Context,
	sessionIDs []string,
) (map[string]AnchoredTask, map[string]error) {
	reads := r.readVaults(ctx)
	resolved := make(map[string]AnchoredTask, len(sessionIDs))
	failed := map[string]error{}
	for _, sessionID := range sessionIDs {
		task, err := r.resolveFrom(ctx, sessionID, reads)
		if err != nil {
			failed[sessionID] = err
			continue
		}
		resolved[sessionID] = task
	}
	return resolved, failed
}

// vaultRead is one vault's task rows, or the error listing them produced.
type vaultRead struct {
	vault string
	rows  []VaultAPIRow
	err   error
}

// readVaults lists every configured vault once, projected to the fields the
// resolver reads when the client serves a projection.
func (r *vaultAPIAnchoredTaskResolver) readVaults(ctx context.Context) []vaultRead {
	reads := make([]vaultRead, len(r.vaults))
	projected, hasFields := r.client.(vaultTaskFieldLister)
	for i, vault := range r.vaults {
		var (
			rows []VaultAPIRow
			err  error
		)
		if hasFields {
			rows, err = projected.ListVaultFields(ctx, "task", vault, anchoredTaskLookupFields)
			// A vault-api that predates one of the projected fields answers 400
			// unknown_field; fall back to the full vault list so the resolver keeps
			// working against an older index. Any other error is an outage and is
			// returned, never turned into a second download.
			if err != nil && stderrors.Is(err, ErrVaultAPIUnknownField) {
				rows, err = r.client.ListVault(ctx, "task", vault)
			}
		} else {
			rows, err = r.client.ListVault(ctx, "task", vault)
		}
		reads[i] = vaultRead{vault: vault, rows: rows, err: err}
	}
	return reads
}

// resolveFrom is Resolve's body over rows already read.
//
// A vault read error is returned for the whole session, in vault order, exactly
// as Resolve returned it before the read was hoisted out — a match found in an
// earlier vault does not survive a later vault's outage, because the old code
// returned on that error regardless of what it had already matched.
func (r *vaultAPIAnchoredTaskResolver) resolveFrom(
	ctx context.Context,
	sessionID string,
	reads []vaultRead,
) (AnchoredTask, error) {
	var result AnchoredTask
	for _, read := range reads {
		if read.err != nil {
			return AnchoredTask{}, errors.Wrapf(ctx, read.err, "list tasks of vault %s", read.vault)
		}
		for _, row := range read.rows {
			if row.SessionID != sessionID {
				continue
			}
			result.Matches++
			result.Path = row.Path
			result.Status = row.Status
			result.DeferDate = row.DeferDate
			result.Progress = ""
			page, pageErr := r.client.Page(ctx, "task", row.ID, read.vault)
			if pageErr != nil {
				continue
			}
			// The same two readings the directory resolver computes from the
			// file body, over the same input: Page returns the markdown after
			// the frontmatter, which is what readPageBody returns from disk.
			progressHash := sweepgate.ProgressHash(page.Body)
			logContent, hasLog, logErr := readTaskLog(
				ctx, r.client, read.vault, taskNameFromRow(row),
			)
			if logErr != nil {
				continue
			}
			if hasLog {
				progressHash = sweepgate.LogProgressHash(logContent)
			}
			result.Progress = progressHash + "|" + sweepgate.CheckboxCount(page.Body, "")
		}
	}
	return result, nil
}
