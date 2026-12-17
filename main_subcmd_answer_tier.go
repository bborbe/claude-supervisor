// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answertier"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// `claude-wrapper answer-tier` — resolve the manager tier a worker's park must be
// answered by.

func init() {
	registerSubcommand("answer-tier", func(argv []string) int {
		return answertier.Main(argv, answerTierDeps())
	})
}

// answerTierTaskIndexCache memoises the answer-tier task index while the vault
// pages it walks are unchanged. The probe runs on every answer and every park
// wake; without the cache each one re-read every task and goal page.
var answerTierTaskIndexCache = fleetsessions.NewTaskIndexCache()

// answerTierDeps wires the entry point to the real machine.
func answerTierDeps() answertier.MainDeps {
	registry := sessionidentity.NewRegistry("")
	return answertier.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Registry: func() (fleetboard.Registry, bool) {
			return fleetboard.RegistryRecords(registry)
		},
		Inputs: answertier.Inputs{
			TaskIndex: func(ctx context.Context) fleetsessions.Index {
				return answerTierTaskIndexCache.Index(ctx, fleetsessions.Config{})
			},
			Roots: answertier.DefaultVaultRoots(),
			IndexFor: func(vault string) *fleetboard.VaultIndex {
				return fleetboard.VaultIndexFromDisk([]string{vault})
			},
			Ledger: func(ctx context.Context) pkg.SpawnLedger {
				// Bounded by the probe ctx so an attention-store outage cannot stall
				// the answer past the timeout; the read aborts before the probe
				// returns instead of lingering in a detached goroutine.
				return pkg.ReadSpawnLedgerContext(
					ctx,
					spawnLedgerEndpoint(""),
					pkg.SpawnLedgerDefaultTimeout,
					os.Stderr,
					nil,
				)
			},
			// Mirrors answertier.livenessOf, which is unexported; this copy reuses
			// the daemon's own registry instance instead of opening a second one.
			Liveness: func(ctx context.Context) map[string]bool {
				entries, ok := registry.Read()
				if !ok {
					return nil
				}
				out := make(map[string]bool, len(entries))
				for sid, entry := range entries {
					out[sid] = entry.Alive != nil && *entry.Alive
				}
				return out
			},
			Probes: pkg.DefaultOwnershipProbes(),
		},
	}
}
