// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/reapheadless"
)

func init() {
	registerSubcommand("reap-idle-headless", runReapIdleHeadless)
}

// runReapIdleHeadless is `reap-idle-headless.py`'s replacement: same argv, same
// refusal tokens, same exit codes (0 reaped, 1 refused, 2 usage).
func runReapIdleHeadless(argv []string) int {
	now := libtime.NewCurrentDateTime()
	vaultAPIURL := strings.TrimSpace(os.Getenv("VAULT_API_URL"))
	if vaultAPIURL == "" {
		vaultAPIURL = pkg.DefaultVaultAPIURL
	}
	attention := strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL"))
	if attention == "" {
		attention = strings.TrimSpace(os.Getenv("SUPERVISOR_ATTENTION_STORE"))
	}
	if attention == "" {
		attention = "http://localhost:18080"
	}
	wrapper := strings.TrimSpace(os.Getenv("SUPERVISOR_WRAPPER_URL"))
	if wrapper == "" {
		wrapper = "http://localhost:18090"
	}
	home, _ := os.UserHomeDir()
	projects := strings.TrimSpace(os.Getenv("SUPERVISOR_PROJECTS_DIR"))
	if projects == "" {
		projects = filepath.Join(home, ".claude", "projects")
	}
	attentionDir := strings.TrimSpace(os.Getenv("ATTENTION_STATE_DIR"))
	if attentionDir == "" {
		attentionDir = filepath.Join(home, ".claude", "state", "attention")
	}
	nowSec := float64(now.Now().Time().UnixNano()) / 1e9
	deps := reapheadless.Deps{
		RegistryDir:  registryDir(),
		ProjectsDir:  projects,
		WrapperURL:   wrapper,
		LedgerURL:    attention,
		AttentionURL: attention,
		Now:          now.Now().Time(),
		Anchor:       &managerfleet.VaultAnchor{Client: pkg.VaultAPIClientFromEnv(vaultAPIURL)},
		InFlight: func(sessionID string) *string {
			return reapheadless.InFlightTool(attentionDir, sessionID, nowSec)
		},
	}
	return reapheadless.Run(context.Background(), argv, os.Stdout, os.Stderr, deps)
}
