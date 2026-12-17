// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ReadVaultConfigs returns the configured vaults: from the JSON file named by
// SUPERVISOR_VAULT_CONFIG when set, else from `vault-cli config list --output
// json`. ok=false is an unreadable config, never an empty vault list.
func ReadVaultConfigs(ctx context.Context) ([]Vault, bool) {
	if override := strings.TrimSpace(os.Getenv("SUPERVISOR_VAULT_CONFIG")); override != "" {
		raw, err := os.ReadFile(expandHomePath(override))
		if err != nil {
			return nil, false
		}
		return decodeVaultConfigs(raw)
	}
	vaultCLI := FindVaultCLI()
	if vaultCLI == "" {
		return nil, false
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, vaultCLI, "config", "list", "--output", "json").Output()
	if err != nil {
		return nil, false
	}
	return decodeVaultConfigs(out)
}

// decodeVaultConfigs parses a vault-cli config list; a JSON null or non-list is
// unreadable, never an empty vault list. A single non-object or wrong-typed row
// is skipped (as the deleted Python skipped non-dict entries) rather than
// failing the whole list.
func decodeVaultConfigs(raw []byte) ([]Vault, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return nil, false
	}
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, false
	}
	vaults := make([]Vault, 0, len(rows))
	for _, row := range rows {
		var object map[string]any
		if err := json.Unmarshal(row, &object); err != nil || object == nil {
			continue
		}
		vaults = append(vaults, Vault{
			Name:              anyString(object["name"]),
			Path:              anyString(object["path"]),
			TasksDir:          anyString(object["tasks_dir"]),
			GoalsDir:          anyString(object["goals_dir"]),
			ClaudeScript:      anyString(object["claude_script"]),
			WorkerLauncher:    anyString(object["worker_launcher"]),
			ManagerLauncher:   anyString(object["manager_launcher"]),
			SessionProjectDir: anyString(object["session_project_dir"]),
		})
	}
	return vaults, true
}

// anyString renders a JSON scalar the way Python's str() would for config values.
func anyString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

// FindVaultCLI finds an executable vault-cli: SUPERVISOR_VAULT_CLI override,
// PATH, GOPATH/bin, then the known install locations. "" means none found.
func FindVaultCLI() string {
	if override := strings.TrimSpace(os.Getenv("SUPERVISOR_VAULT_CLI")); override != "" {
		path := expandHomePath(override)
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path
		}
		return ""
	}
	if found, err := exec.LookPath("vault-cli"); err == nil {
		if abs, err := filepath.Abs(found); err == nil {
			return abs
		}
		return found
	}
	candidates := []string{}
	if gopath := os.Getenv("GOPATH"); gopath != "" {
		candidates = append(candidates, filepath.Join(gopath, "bin", "vault-cli"))
	}
	candidates = append(candidates,
		"~/Documents/workspaces/go/bin/vault-cli",
		"~/go/bin/vault-cli",
		"/opt/homebrew/bin/vault-cli",
		"/usr/local/bin/vault-cli",
	)
	for _, candidate := range candidates {
		path := expandHomePath(candidate)
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path
		}
	}
	return ""
}

// expandHomePath expands a leading ~ against the home directory.
func expandHomePath(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
