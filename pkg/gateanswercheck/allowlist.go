// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func loadAllowlist() []permissiontier.AllowlistEntry {
	candidates := []string{}
	if executable, err := os.Executable(); err == nil {
		binDir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(binDir, "server", "manager-allowlist.json"),
			filepath.Join(binDir, "..", "server", "manager-allowlist.json"))
	}
	home := homeDir()
	candidates = append(candidates, filepath.Join(home, ".claude", "plugins", "marketplaces", "claude-supervisor", "server", "manager-allowlist.json"))
	for _, candidate := range candidates {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var document struct {
			Entries []permissiontier.AllowlistEntry `json:"entries"`
		}
		if json.Unmarshal(raw, &document) != nil {
			return nil
		}
		return document.Entries
	}
	return nil
}
