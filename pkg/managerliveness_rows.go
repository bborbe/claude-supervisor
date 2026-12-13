// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// vaultNameForPath resolves the vault NAME an index query filters on from the
// vault ROOT a command's flag carries.
//
// A root that no configured vault claims is an error, never a guess: the index
// would answer an empty row set for a wrong name, and an empty set reads as "no
// page here" — the silent direction that disarms a defer gate or reports a
// crashed manager as fine.
func vaultNameForPath(ctx context.Context, lister VaultLister, root string) (string, error) {
	if lister == nil {
		lister = NewVaultAPILister(VaultAPIClientFromEnv(DefaultVaultAPIURL))
	}
	listed, err := lister.List(ctx)
	if err != nil {
		return "", errors.Wrap(ctx, err, "list the configured vaults")
	}
	want := crashedRealPath(root)
	for _, candidate := range listed {
		if crashedRealPath(candidate.Path) == want {
			return candidate.Name, nil
		}
	}
	return "", errors.Errorf(ctx, "no configured vault has root %s", root)
}

// NewVaultSubjectRows adapts the vault-api client and the vault lister to the
// narrow seam `pkg/managerliveness` declares.
//
// The seam lives in the subpackage because `pkg` imports `managerliveness` (via
// `pkg/fleetkeeper`), so the subpackage cannot import `pkg` back. This is the
// adapter half: it resolves the PATH the command carries to the NAME the index
// filters on, and it refuses rather than answering an empty set.
func NewVaultSubjectRows(
	client HTTPVaultAPIClient,
	vaults VaultLister,
) managerliveness.VaultSubjectRows {
	return &vaultSubjectRows{client: client, vaults: vaults}
}

// NewVaultSubjectRowsFromEnv builds the manager-liveness index seam against the
// default vault-api URL.
//
// Every in-process `managerliveness.NewRunner` in this package must pass it: a
// runner built without a seam answers "no page here" for every subject, which
// leaves a stand-down standing and makes the defer gate silently inert — the
// failure is invisible because the daemon keeps reporting a state.
func NewVaultSubjectRowsFromEnv() managerliveness.VaultSubjectRows {
	client := VaultAPIClientFromEnv(DefaultVaultAPIURL)
	return NewVaultSubjectRows(client, NewVaultAPILister(client))
}

type vaultSubjectRows struct {
	client HTTPVaultAPIClient
	vaults VaultLister
}

// Rows implements managerliveness.VaultSubjectRows.
func (a *vaultSubjectRows) Rows(
	ctx context.Context,
	kind, vaultPath string,
) ([]managerliveness.VaultSubjectRow, error) {
	name, err := vaultNameForPath(ctx, a.vaults, vaultPath)
	if err != nil {
		return nil, err
	}
	rows, err := a.client.ListVault(ctx, kind, name)
	if err != nil {
		return nil, err
	}
	out := make([]managerliveness.VaultSubjectRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, managerliveness.VaultSubjectRow{
			Title:     row.Title,
			DeferDate: row.DeferDate,
		})
	}
	return out, nil
}
