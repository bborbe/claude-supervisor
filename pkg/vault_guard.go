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

// DaemonVault is the vault a claude-wrapper daemon serves.
//
// A daemon serves one vault FAMILY by default — the vault it was launched for
// and every vault sharing that family's prefix (`private`, `seibert`,
// `assistant`). Family members share one launcher script and one manager
// population, so a row from another family belongs to a different daemon: its
// parks would land on a daemon whose manager never queries them, and the worker
// would exit with its prompt unanswered.
//
// A daemon may serve several families at once by naming them in Also. That is
// the consolidated deployment: one process covers every family, so a row has
// exactly one owner and the family gate has nothing left to refuse. The
// single-family behaviour is unchanged when Also is empty, which is every
// deployment that names one vault.
//
// Name and Path are both optional; an empty DaemonVault (nothing set) disables
// the guard, which is the only safe default for a daemon that was started
// without naming a vault.
type DaemonVault struct {
	Name string
	Path string
	// Also holds the further vaults this daemon serves beyond Name/Path.
	// A row is admitted when its vault's family matches any served vault's
	// family, or when its path resolves to any served vault's path.
	Also []Vault
}

// Enabled reports whether the daemon named a vault, and so whether the guard runs.
func (d DaemonVault) Enabled() bool {
	return strings.TrimSpace(d.Name) != "" ||
		strings.TrimSpace(d.Path) != "" ||
		len(d.Also) > 0
}

// served returns every vault this daemon serves, the primary first.
func (d DaemonVault) served() []Vault {
	served := make([]Vault, 0, 1+len(d.Also))
	if strings.TrimSpace(d.Name) != "" || strings.TrimSpace(d.Path) != "" {
		served = append(served, Vault{Name: d.Name, Path: d.Path})
	}
	return append(served, d.Also...)
}

// Families returns the distinct families this daemon serves, in served order.
func (d DaemonVault) Families() []string {
	seen := make(map[string]struct{}, len(d.Also)+1)
	families := make([]string, 0, len(d.Also)+1)
	for _, vault := range d.served() {
		family := vaultFamily(vault.Name)
		if family == "" {
			continue
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	return families
}

// Names returns the served vault names, in served order, skipping blanks.
func (d DaemonVault) Names() []string {
	names := make([]string, 0, len(d.Also)+1)
	for _, vault := range d.served() {
		if name := strings.TrimSpace(vault.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// Serves reports whether the target belongs to a vault this daemon serves —
// the same vault by path, or any vault whose family is one of the served
// families. An empty target is not foreign: there is nothing to compare.
func (d DaemonVault) Serves(targetName string, targetPath string) bool {
	targetName = strings.TrimSpace(targetName)
	targetPath = strings.TrimSpace(targetPath)
	if targetName == "" && targetPath == "" {
		return true
	}
	targetFamily := vaultFamily(targetName)
	for _, vault := range d.served() {
		if vault.Path != "" && targetPath != "" && sameVaultPath(vault.Path, targetPath) {
			return true
		}
		if targetName == "" {
			continue
		}
		if family := vaultFamily(vault.Name); family != "" && family == targetFamily {
			return true
		}
	}
	return false
}

// Family returns the vault family, the vault name up to its first `-`.
func (d DaemonVault) Family() string {
	return vaultFamily(d.Name)
}

// DaemonVaultForFamilies widens a resolved vault to every family the daemon
// actually runs a tick for.
//
// ⚠️ Without this the open endpoint keeps the single-family guard: the flags
// name one vault, the tick list names several, and a request to open a row of a
// family the daemon runs would be refused `vault-mismatch` even though that
// family's tick is running right here. The union is built from the tick list, so
// the two faces of one process cannot disagree about which families it serves.
//
// A disabled base (no vault named at all) takes the first family as its primary,
// which is the same vault its first tick runs under.
func DaemonVaultForFamilies(base DaemonVault, families []FamilyConfig) DaemonVault {
	if len(families) == 0 {
		return base
	}
	merged := base
	if strings.TrimSpace(merged.Name) == "" &&
		strings.TrimSpace(merged.Path) == "" &&
		len(merged.Also) == 0 {
		merged.Name = strings.TrimSpace(families[0].Vault.Name)
		merged.Path = strings.TrimSpace(families[0].Vault.Path)
	}
	seen := make(map[string]bool, len(families))
	for _, family := range merged.Families() {
		seen[family] = true
	}
	for _, family := range families {
		name := strings.TrimSpace(family.Vault.Name)
		path := strings.TrimSpace(family.Vault.Path)
		if name == "" && path == "" {
			continue
		}
		if fam := vaultFamily(name); fam != "" {
			if seen[fam] {
				continue
			}
			seen[fam] = true
		}
		merged.Also = append(merged.Also, Vault{Name: name, Path: path})
	}
	return merged
}

// ResolveDaemonVault resolves the vault a daemon serves from its flags.
//
// An explicit `-vault` name wins. Otherwise the `-sweep-gate-vault` path is
// matched against the configured vault list, because both production daemons
// already name their own vault there. An unreadable vault list falls back to the
// path's basename as the name, so the family still resolves. Neither flag set
// returns the zero DaemonVault, which disables the guard.
func ResolveDaemonVault(
	ctx context.Context,
	vaults VaultLister,
	name string,
	sweepPath string,
) DaemonVault {
	name = strings.TrimSpace(name)
	sweepPath = strings.TrimSpace(sweepPath)
	if name == "" && sweepPath == "" {
		return DaemonVault{}
	}
	var list []Vault
	if vaults != nil {
		if read, err := vaults.List(ctx); err == nil {
			list = read
		}
	}
	if name != "" {
		names := splitVaultNames(name)
		if len(names) == 0 {
			// `-vault ","` names nothing; fall through to the sweep path rather
			// than indexing an empty slice at startup.
			name = ""
		} else {
			primary := resolveVault(list, names[0])
			resolved := DaemonVault{Name: primary.Name, Path: primary.Path}
			for _, extra := range names[1:] {
				resolved.Also = append(resolved.Also, resolveVault(list, extra))
			}
			return resolved
		}
	}
	for _, vault := range list {
		if vault.Path != "" && sameVaultPath(vault.Path, sweepPath) {
			return DaemonVault{Name: vault.Name, Path: vault.Path}
		}
	}
	if strings.TrimSpace(sweepPath) == "" {
		return DaemonVault{}
	}
	return DaemonVault{Name: filepath.Base(sweepPath), Path: sweepPath}
}

// sameVaultPath reports whether two paths name the same directory, resolving
// symlinks first. The Obsidian vaults are routinely opened through a symlink and
// `/tmp` is `/private/tmp` on macOS, so a string comparison would call the same
// vault foreign.
func sameVaultPath(a, b string) bool {
	resolvedA, errA := resolvePath(a)
	resolvedB, errB := resolvePath(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return resolvedA == resolvedB
}

// splitVaultNames splits the `-vault` flag into names, dropping blanks so a
// trailing comma is not a vault.
func splitVaultNames(name string) []string {
	parts := strings.Split(name, ",")
	names := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names
}

// resolveVault looks a vault name up in the configured list, falling back to the
// bare name so an unreadable or incomplete list still resolves a family.
func resolveVault(list []Vault, name string) Vault {
	for _, vault := range list {
		if vault.Name == name {
			return Vault{Name: vault.Name, Path: vault.Path}
		}
	}
	return Vault{Name: name}
}

// RefuseForeignVault refuses a target vault outside the daemon's own vault
// family, naming both vaults it found in conflict.
//
// It is the mechanical half of claude-supervisor `fleet-surface.md` § Spawn a
// worker's world precondition: the vault resolved from the subject and the vault
// the task file lives in must be the same, and a mismatch is refused rather than
// spawned. The guard is disabled when the daemon named no vault; the same vault
// by path is always allowed; otherwise the target's family must match the
// daemon's family.
func RefuseForeignVault(
	ctx context.Context,
	own DaemonVault,
	targetName string,
	targetPath string,
) error {
	if !own.Enabled() {
		return nil
	}
	targetName = strings.TrimSpace(targetName)
	targetPath = strings.TrimSpace(targetPath)
	if targetName == "" && targetPath == "" {
		return nil
	}
	if own.Serves(targetName, targetPath) {
		return nil
	}
	target := targetName
	if target == "" {
		target = targetPath
	}
	served := strings.Join(own.Names(), ", ")
	if served == "" {
		served = own.Path
	}
	return errors.Wrapf(
		ctx,
		ErrForeignVault,
		"refusing to open a row from vault %q (family %q): this daemon serves %s, and a "+
			"daemon opens only the vault families it was launched for — open it through a "+
			"daemon of that family",
		target,
		vaultFamily(targetName),
		served,
	)
}
