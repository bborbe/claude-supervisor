// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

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
	Page(ctx context.Context, kind string, id string) (VaultAPIPage, error)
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
	var result AnchoredTask
	for _, vault := range r.vaults {
		rows, err := r.client.ListVault(ctx, "task", vault)
		if err != nil {
			return AnchoredTask{}, errors.Wrapf(ctx, err, "list tasks of vault %s", vault)
		}
		for _, row := range rows {
			if row.SessionID != sessionID {
				continue
			}
			result.Matches++
			result.Path = row.Path
			result.Status = row.Status
			result.DeferDate = row.DeferDate
			result.Progress = ""
			page, pageErr := r.client.Page(ctx, "task", row.ID)
			if pageErr != nil {
				continue
			}
			// The same two readings the directory resolver computes from the
			// file body, over the same input: Page returns the markdown after
			// the frontmatter, which is what readPageBody returns from disk.
			result.Progress = sweepgate.ProgressHash(page.Body) + "|" +
				sweepgate.CheckboxCount(page.Body, "")
		}
	}
	return result, nil
}
