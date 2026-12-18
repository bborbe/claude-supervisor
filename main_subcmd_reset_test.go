// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/reset"
)

// resetFakeVaultAPI answers the task list from a fixed set of rows, or errors.
type resetFakeVaultAPI struct {
	rows []pkg.VaultAPIRow
	err  error
}

func (f resetFakeVaultAPI) List(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f resetFakeVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f resetFakeVaultAPI) ListFields(
	_ context.Context,
	_ string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f resetFakeVaultAPI) ListRunning(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(ctx, kind, nil)
}

func (f resetFakeVaultAPI) Page(
	_ context.Context,
	_, _, _ string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, pkg.ErrVaultAPIUnavailable
}

func TestResetTaskRowsFiltersByVaultAndTasksDir(t *testing.T) {
	client := resetFakeVaultAPI{rows: []pkg.VaultAPIRow{
		{Vault: "V", Path: "25 Tasks/Alpha.md", Goals: []string{"[[G1]]"}},
		{Vault: "V", Path: "25 Tasks/Beta.md"},
		{Vault: "Other", Path: "25 Tasks/Alpha.md"},
		{Vault: "V", Path: "24 Goals/Goal.md"},
		{Vault: "V", Path: "25 Tasks/nested/Gamma.md"},
	}}
	got, err := resetTaskRows(client, reset.VaultConfig{Name: "V", TasksDir: "25 Tasks"})
	if err != nil {
		t.Fatalf("resetTaskRows returned an error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 rows for vault V in 25 Tasks, got %d: %+v", len(got), got)
	}
	if got[0].Name != "Alpha" || got[1].Name != "Beta" {
		t.Fatalf("expected Alpha then Beta, got %+v", got)
	}
	if len(got[0].Goals) != 1 || got[0].Goals[0] != "[[G1]]" {
		t.Fatalf("expected Alpha's raw goals entry, got %+v", got[0].Goals)
	}
}

func TestResetTaskRowsReturnsTheListError(t *testing.T) {
	client := resetFakeVaultAPI{err: pkg.ErrVaultAPIUnavailable}
	got, err := resetTaskRows(client, reset.VaultConfig{Name: "V", TasksDir: "25 Tasks"})
	if err == nil {
		t.Fatalf("expected the vault-api error, got rows %+v", got)
	}
	if got != nil {
		t.Fatalf("expected no rows on error, got %+v", got)
	}
}

func TestResetTaskRowsAcceptsAnEmptyVault(t *testing.T) {
	client := resetFakeVaultAPI{}
	got, err := resetTaskRows(client, reset.VaultConfig{Name: "V", TasksDir: "25 Tasks"})
	if err != nil {
		t.Fatalf("expected an empty vault to answer no error, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no rows, got %+v", got)
	}
}
