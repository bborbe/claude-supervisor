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
	vaultCLI := findVaultCLI()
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

// decodeVaultConfigs parses a vault-cli config list.
func decodeVaultConfigs(raw []byte) ([]Vault, bool) {
	var vaults []Vault
	if err := json.Unmarshal(raw, &vaults); err != nil {
		return nil, false
	}
	return vaults, true
}

// findVaultCLI finds an executable vault-cli on PATH or the known locations.
func findVaultCLI() string {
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
