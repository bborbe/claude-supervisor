// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// VaultRowFileLister is the vault-scoped row listing a path-keyed CLI reader
// needs: the configured vault's rows of one kind, narrowed to the named fields.
//
// Declared where it is used rather than widened onto VaultAPIClient: only the
// path-keyed CLI surfaces resolve a filesystem path to a row, and the shared
// interface already carries the four reads every consumer needs.
type VaultRowFileLister interface {
	ListVaultFields(
		ctx context.Context,
		kind, vault string,
		fields []string,
	) ([]VaultAPIRow, error)
}

// vaultRowFileFields is the task projection VaultRowByFile asks for: every field
// the row-keyed predicates read, and nothing else (the full task list is ~14 MB).
// Goal and topic rows have no field projection and fall back to the full list.
var vaultRowFileFields = []string{
	"path", "title", "flag", "flag_set_by", "flag_set_at",
	"approved_at", "stopped", "stop_date",
}

// VaultRowByFile resolves one page's typed vault-api row from its filesystem path.
//
// The vault is the configured vault whose root owns the path (VaultForPath), and
// the row is the one whose vault-relative `path` equals the path relative to that
// root. A row carrying no `path` falls back to its `title` against the file's stem.
//
// found is false when the vault holds no matching row. A vault-list failure or a
// row-list failure is an error, never "no row": an outage must not read as a
// missing page.
func VaultRowByFile(
	ctx context.Context,
	client VaultRowFileLister,
	lister VaultLister,
	kind, path string,
) (VaultAPIRow, bool, error) {
	if client == nil {
		return VaultAPIRow{}, false, ErrVaultAPIUnavailable
	}
	if lister == nil {
		return VaultAPIRow{}, false, ErrVaultListUnreadable
	}
	vault, err := VaultForPath(ctx, lister, path)
	if err != nil {
		return VaultAPIRow{}, false, err
	}
	vaultName := vaultNameForSource(vault)
	if vaultName == "" {
		return VaultAPIRow{}, false, errors.Errorf(ctx, "vault for %s carries no name", path)
	}
	rel, err := filepath.Rel(resolveVaultPath(vault.Path), resolveVaultPath(path))
	if err != nil {
		return VaultAPIRow{}, false, errors.Wrapf(
			ctx, err, "resolve %s relative to vault %s", path, vault.Name,
		)
	}
	relSlash := strings.TrimPrefix(filepath.ToSlash(rel), "/")
	rows, err := client.ListVaultFields(ctx, kind, vaultName, vaultRowFileFields)
	if err != nil {
		return VaultAPIRow{}, false, err
	}
	// Case-insensitive, like the deleted filename lookup: a page written
	// `My Task.md` is still the task the operator named `my task`.
	for _, row := range rows {
		if strings.EqualFold(strings.TrimPrefix(filepath.ToSlash(row.Path), "/"), relSlash) {
			return row, true, nil
		}
	}
	stem := strings.TrimSuffix(filepath.Base(relSlash), ".md")
	for _, row := range rows {
		if strings.TrimSpace(row.Path) == "" && strings.EqualFold(strings.TrimSpace(row.Title), stem) {
			return row, true, nil
		}
	}
	return VaultAPIRow{}, false, nil
}
