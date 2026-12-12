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

// KeepaliveFolderFor resolves a vault's topics/tasks directory. It stays because
// the keepalive script path still resolves folders; the page source itself no
// longer reads them.
type KeepaliveFolderFor func(ctx context.Context, vault Vault) (string, error)

// NewKeepalivePageSource builds the vault-api page source: it lists one kind's
// rows per vault and reads `status` and `claude_session_id` off the typed
// projection, so the lister no longer parses frontmatter itself.
//
// ⚠️ A vault whose name cannot be derived is skipped (logged as `result=none`);
// a single vault's outage is skipped and logged (`result=error`) so one broken
// vault does not blind the tick to the rest of the fleet.
//
// A TOTAL outage — every vault that could be listed failed — IS returned as an
// error, never as an empty page set. The two directions are not symmetric: an
// empty set means "nothing to keep alive", which the lister acts on by doing
// nothing, so a total outage would read as a quiet fleet and no session would be
// kept alive with nothing on the daemon saying why. A partial outage keeps the
// skip-and-continue shape, because there the healthy vaults still tick.
func NewKeepalivePageSource(
	vaults []Vault,
	kind string,
	client VaultScopedTaskLister,
	logf func(line string),
) KeepalivePageSource {
	return func(ctx context.Context) ([]KeepalivePage, error) {
		pages := make([]KeepalivePage, 0, len(vaults))
		attempted, failed := 0, 0
		var lastErr error
		for _, vault := range vaults {
			got, tried, err := pagesForVault(ctx, vault, kind, client, logf)
			if tried {
				attempted++
			}
			if err != nil {
				failed++
				lastErr = err
			}
			pages = append(pages, got...)
		}
		if attempted > 0 && failed == attempted {
			return nil, errors.Wrapf(ctx, lastErr,
				"every vault (%d) failed to list — refusing to report an empty fleet", attempted)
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
//
// tried reports whether a list call was attempted at all: a vault naming neither
// a name nor a usable path has nothing to list and is not an outage. err is the
// list failure, and is nil for both a skip and a success.
func pagesForVault(
	ctx context.Context,
	vault Vault,
	kind string,
	client VaultScopedTaskLister,
	logf func(line string),
) (pages []KeepalivePage, tried bool, err error) {
	name := vaultNameForSource(vault)
	if name == "" {
		// The vault names neither a name nor a usable path. That is a real
		// answer, not a failure — logging it as `result=error` made nine vaults
		// read as a broken tick on the first live run (2026-11-20).
		logListerNone(logf, vault)
		return nil, false, nil
	}
	rows, listErr := client.ListVault(ctx, kind, name)
	if listErr != nil {
		logListerError(logf, vault, listErr)
		return nil, true, listErr
	}
	pages = make([]KeepalivePage, 0, len(rows))
	for _, row := range rows {
		pages = append(pages, KeepalivePage{
			Vault:     name,
			Name:      row.Title,
			SessionID: row.SessionID,
			Status:    row.Status,
		})
	}
	return pages, true, nil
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
