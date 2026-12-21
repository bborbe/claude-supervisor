// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closeidletab"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

func init() {
	registerSubcommand("close-idle-tab", runCloseIdleTab)
}

// runCloseIdleTab is `close-idle-tab.py`'s replacement: same argv, same refusal
// tokens, same exit codes (0 closed, 1 refused, 2 usage).
//
// The guards and the pane close are the close path's, so this verb and
// close-worker run one implementation of the registry, hold store, worktree,
// transcript, task and pane reads.
func runCloseIdleTab(argv []string) int {
	now := libtime.NewCurrentDateTime()
	vaultAPIURL := strings.TrimSpace(os.Getenv("VAULT_API_URL"))
	if vaultAPIURL == "" {
		vaultAPIURL = pkg.DefaultVaultAPIURL
	}
	storeBase := pkg.SpawnLedgerEndpointBase(strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
	deps := closeidletab.Deps{
		Anchor: &managerfleet.VaultAnchor{Client: pkg.VaultAPIClientFromEnv(vaultAPIURL)},
		Store:  managerfleet.NewHTTPStoreGetter(storeBase, nil),
		Pane:   managerfleet.NewPane(pkg.NewWeztermPaneJoiner(""), pkg.NewTabClient(""), now),
		Now:    time.Now(),
	}
	return closeidletab.Run(context.Background(), argv, os.Stdout, os.Stderr, deps)
}
