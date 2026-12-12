// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"path/filepath"
	"strings"
)

// KeepaliveFolderFor resolves a vault's topics/tasks directory. It stays because
// the keepalive script path still resolves folders; the page source itself no
// longer reads them.
type KeepaliveFolderFor func(ctx context.Context, vault Vault) (string, error)

// NewKeepalivePageSource builds the vault-api page source: it lists one kind's
// rows per vault and reads `status` and `claude_session_id` off the typed
// projection, so the lister no longer parses frontmatter itself.
//
// ⚠️ A vault whose name cannot be derived is skipped (logged as `result=none`);
// a vault-api outage skips that vault (logged as `result=error`). Neither fails
// the whole enumeration — a broken vault must not blind the tick to the rest of
// the fleet.
//
// An outage is logged rather than returned, because the caller treats an empty
// page set as "nothing to keep alive" and a returned error would stop the whole
// tick. That is the safe direction here: the lister only KEEPS sessions, so a
// skipped vault leaves them alone rather than closing them.
func NewKeepalivePageSource(
	vaults []Vault,
	kind string,
	client VaultScopedTaskLister,
	logf func(line string),
) KeepalivePageSource {
	return func(ctx context.Context) ([]KeepalivePage, error) {
		pages := make([]KeepalivePage, 0, len(vaults))
		for _, vault := range vaults {
			pages = append(pages, pagesForVault(ctx, vault, kind, client, logf)...)
		}
		return pages, nil
	}
}

// vaultNameForSource is the vault name a list call is scoped to: the configured
// name, or the directory basename when the daemon named only a path. Every vault
// here is registered under its directory name, and vault-api answers 404 for
// anything else — an error, never a silently different vault.
func vaultNameForSource(vault Vault) string {
	if name := strings.TrimSpace(vault.Name); name != "" {
		return name
	}
	path := strings.TrimSpace(vault.Path)
	if path == "" {
		return ""
	}
	if base := filepath.Base(path); base != "." && base != string(filepath.Separator) {
		return base
	}
	return ""
}

// pagesForVault lists and reads one vault's pages, skipping (and logging) a vault
// whose name cannot be derived or whose list call fails.
func pagesForVault(
	ctx context.Context,
	vault Vault,
	kind string,
	client VaultScopedTaskLister,
	logf func(line string),
) []KeepalivePage {
	name := vaultNameForSource(vault)
	if name == "" {
		// The vault names neither a name nor a usable path. That is a real
		// answer, not a failure — logging it as `result=error` made nine vaults
		// read as a broken tick on the first live run (2026-11-20).
		logListerNone(logf, vault)
		return nil
	}
	rows, err := client.ListVault(ctx, kind, name)
	if err != nil {
		logListerError(logf, vault, err)
		return nil
	}
	pages := make([]KeepalivePage, 0, len(rows))
	for _, row := range rows {
		pages = append(pages, KeepalivePage{
			Vault:     name,
			Name:      row.Title,
			SessionID: row.SessionID,
			Status:    row.Status,
		})
	}
	return pages
}

// logListerError logs a per-vault listing failure (nil logf is a no-op).
func logListerError(logf func(line string), vault Vault, err error) {
	if logf == nil {
		return
	}
	logf(JobLine(KeepaliveJobName, "lister", "result", "error",
		"reason", err.Error(), "vault", vault.Name))
}

// logListerNone logs a vault whose name cannot be derived — a real answer, not a
// failure (nil logf is a no-op).
func logListerNone(logf func(line string), vault Vault) {
	if logf == nil {
		return
	}
	logf(JobLine(KeepaliveJobName, "lister", "result", "none", "vault", vault.Name))
}
