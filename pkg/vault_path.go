// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// VaultForPath resolves the configured vault that owns a filesystem path.
//
// The CLI surfaces that read through vault-api take a page or a tasks directory,
// not a vault name, while the list endpoint needs the vault. The configured
// vault whose root is the longest prefix of the resolved path is the answer.
//
// A path under no configured vault is an error, never a default: answering with
// another vault's rows would return data from a vault the caller never named,
// which is the silent-wrong-answer failure this resolver exists to prevent.
func VaultForPath(ctx context.Context, lister VaultLister, path string) (Vault, error) {
	if strings.TrimSpace(path) == "" {
		return Vault{}, errors.Errorf(ctx, "vault path is empty")
	}
	vaults, err := lister.List(ctx)
	if err != nil {
		return Vault{}, err
	}
	resolved := resolveVaultPath(path)
	var best Vault
	bestLen := -1
	for _, vault := range vaults {
		if strings.TrimSpace(vault.Path) == "" {
			continue
		}
		root := resolveVaultPath(vault.Path)
		if resolved != root && !strings.HasPrefix(resolved, root+string(os.PathSeparator)) {
			continue
		}
		// Longest root wins, so a vault nested inside another still resolves to
		// the more specific one rather than whichever the list happened to order
		// first.
		if len(root) > bestLen {
			best = vault
			bestLen = len(root)
		}
	}
	if bestLen < 0 {
		return Vault{}, errors.Errorf(ctx, "no configured vault owns %s", path)
	}
	return best, nil
}

// resolveVaultPath returns the absolute, symlink-resolved form of path.
//
// A path whose leaf does not exist yet — a caller may name a page before it is
// written — cannot be symlink-resolved whole, and resolving only its root while
// leaving the path's own absolute form unresolved makes the two disagree on a
// symlinked ancestor (`/var` vs `/private/var` on macOS). So the nearest
// EXISTING ancestor is resolved and the remaining segments are re-appended:
// both sides of the comparison then pass through the same resolution.
func resolveVaultPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	rest := ""
	current := abs
	for {
		if resolved, resolveErr := filepath.EvalSymlinks(current); resolveErr == nil {
			if rest == "" {
				return resolved
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}
