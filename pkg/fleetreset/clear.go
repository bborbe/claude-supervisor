// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ClearJSONDir empties a directory of `*.json` files and returns `(before, after)`.
//
// ⚠️ **The dry run's `after` is the count it WOULD leave — 0 — not the count still on
// disk.** Printing `168 → 168` under `--dry-run` would describe a no-op, which is the
// opposite of the plan the operator is approving.
func ClearJSONDir(directory string, dryRun bool) (before, after int) {
	before = CountJSONs(directory)
	if !dryRun {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			paths := globVisible(filepath.Join(directory, "*.json"))
			for _, path := range paths {
				_ = os.Remove(path)
			}
		}
	}
	if dryRun {
		return before, 0
	}
	return before, CountJSONs(directory)
}

// ClearFile removes one store file and returns `(before, after)` — 0 in a dry run, as above.
func ClearFile(path string, before int, dryRun bool) (int, int) {
	if dryRun {
		return before, 0
	}
	_ = os.Remove(path)
	return before, FileCount(path)
}

// TaskVaults is the `--task-dir` values, else every configured vault.
//
// Each ref carries the vault's configured NAME, which is what vault-api scopes
// its list by and what vault-cli takes as `--vault`. An explicit `--task-dir`
// resolves its name from the configured vaults by matching the task directory;
// an unmatched dir keeps an empty Name and the strip refuses it at the write.
//
// ⚠️ **Every failure arm returns an empty list, never a partial one.** A `vault-cli` that
// failed halfway cannot prove which vaults exist, and a reset that strips only the vaults
// it managed to read would leave the rest silently untouched.
func TaskVaults(explicit []string, deps TaskDirDeps) []VaultRef {
	configured := configuredVaults(deps)
	if len(explicit) == 0 {
		return configured
	}
	byDir := make(map[string]string, len(configured))
	for _, vault := range configured {
		byDir[filepath.Clean(vault.Dir)] = vault.Name
	}
	out := make([]VaultRef, 0, len(explicit))
	for _, path := range explicit {
		dir := expandHome(trimSpace(path))
		if dir == "" {
			continue
		}
		out = append(out, VaultRef{Name: byDir[filepath.Clean(dir)], Dir: dir})
	}
	return out
}

// configuredVaults reads the configured vaults from `vault-cli config list`.
func configuredVaults(deps TaskDirDeps) []VaultRef {
	var raw []byte
	if deps.Override != "" {
		content, err := os.ReadFile(expandHome(deps.Override))
		if err != nil {
			return nil
		}
		raw = content
	} else {
		if deps.Run == nil {
			return nil
		}
		stdout, code, err := deps.Run([]string{"config", "list", "--output", "json"})
		if err != nil || code != 0 {
			return nil
		}
		raw = []byte(stdout)
	}
	var vaults []any
	if json.Unmarshal(raw, &vaults) != nil {
		return nil
	}
	refs := make([]VaultRef, 0, len(vaults))
	for _, entry := range vaults {
		vault, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		root := strValue(vault["path"])
		tasks := strValue(vault["tasks_dir"])
		name := strValue(vault["name"])
		if root != "" && tasks != "" && name != "" {
			refs = append(refs, VaultRef{
				Name: name,
				Dir:  expandHome(filepath.Join(root, tasks)),
			})
		}
	}
	return refs
}

// TaskDirDeps are `task_vaults`' seams.
type TaskDirDeps struct {
	// Override is SUPERVISOR_VAULT_CONFIG, or "".
	Override string
	// Run executes `vault-cli`.
	Run func(args []string) (stdout string, code int, err error)
}

// strValue reads a trimmed string field.
func strValue(value any) string {
	text, _ := value.(string)
	return trimSpace(text)
}

// trimSpace trims ASCII whitespace.
func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t' || value[start] == '\n' || value[start] == '\r') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t' || value[end-1] == '\n' || value[end-1] == '\r') {
		end--
	}
	return value[start:end]
}
