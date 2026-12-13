// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

// `claude-wrapper notify-gate --layer <fleet|worker>` — publishes a manager sweep's ACTION gates
// to the notification core, ported from `scripts/notify-gate.py`.
//
// stdin is the sweep: `{"gates": [{"owner": ..., "text": ..., "session": ...}]}`.
//
// ⚠️ The `.py` stays until its three callers move (`commands/fleet-drive.md`,
// `commands/steps/voice-notify.md`, `commands/steps/goal-gates.md`) and the SC2/SC3 evidence is
// quoted. This subcommand is the replacement, not the deletion.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("notify-gate", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return notifygate.Main(ctx, argv, notifyGateDeps())
	})
}

// notifyGateDeps wires the round's sources to the live system.
func notifyGateDeps() notifygate.MainDeps {
	storeURL := os.Getenv("ATTENTION_STORE_URL")
	if storeURL == "" {
		storeURL = "http://localhost:18080"
	}
	storeTimeout := 3 * time.Second
	me := notifygate.EscalatingSessionID(map[string]string{
		"CLAUDE_CODE_SESSION_ID": os.Getenv("CLAUDE_CODE_SESSION_ID"),
	})

	return notifygate.MainDeps{
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		LedgerPath: notifygate.LedgerPath,
		LoadLedger: notifygate.LoadLedger,
		LockLedger: func(ctx context.Context, path string) (io.Closer, error) {
			return notifygate.LockLedger(ctx, path)
		},
		RunRound: notifygate.RunRound,
		BuildInput: func(ctx context.Context, gates []notifygate.Gate, ledger map[string]notifygate.Entry, layer string) (notifygate.RoundInput, error) {
			config, err := notifygate.LoadConfig(ctx, notifygate.ConfigPath())
			if err != nil {
				return notifygate.RoundInput{}, err
			}
			notify, err := notifygate.ResolveEndpoint(ctx, notifygate.ConfigPath(), config)
			if err != nil {
				return notifygate.RoundInput{}, err
			}
			panes, panesOK := notifygate.ReadPanes(ctx, notifygate.ExecRunner)
			if !panesOK {
				// A failed listing must reach InHoldWindow as nil, which is its unreadable state.
				panes = nil
			}
			items, itemsErr := notifygate.StoreItems(ctx, storeURL, storeTimeout)
			itemsOK := itemsErr == nil
			path := notifygate.LedgerPath(layer)

			return notifygate.RoundInput{
				Gates:      gates,
				Ledger:     ledger,
				Me:         me,
				Holds:      notifygate.ReadHolds(ctx, notifygate.HoldsPath()),
				Panes:      panes,
				HoldWindow: notifygate.HoldWindowID(ctx, roleMapPath()),
				Registry:   notifygate.RegistryNames(ctx, registryDir()),
				Items:      items,
				ItemsOK:    itemsOK,
				RefreshItems: func(ctx context.Context) ([]notifygate.Item, bool) {
					refreshed, err := notifygate.StoreItems(ctx, storeURL, storeTimeout)
					return refreshed, err == nil
				},
				Notify: notify,
				Now:    time.Now().UTC(),
				Commit: func(ctx context.Context, ledger map[string]notifygate.Entry, open []string, updates map[string]notifygate.Entry, me string) (map[string]notifygate.Entry, error) {
					return notifygate.Commit(ctx, path, ledger, open, updates, me)
				},
				Publish: func(ctx context.Context, message string) (string, error) {
					return notifygate.Publish(ctx, notifygate.ExecRunner, notify, message)
				},
				Stamp: func(ctx context.Context, itemID, sessionID string) string {
					return notifygate.StampItem(ctx, storeURL, itemID, sessionID, storeTimeout)
				},
			}, nil
		},
	}
}

// roleMapPath is the WezTerm role map, the same file the server and the hold CLI read.
func roleMapPath() string {
	if override := os.Getenv("SUPERVISOR_ROLE_MAP"); override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "wezterm-role-map.json")
}

// registryDir is the session registry the pane join reads.
func registryDir() string {
	if override := os.Getenv("SUPERVISOR_SESSIONS_DIR"); override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "sessions")
}
