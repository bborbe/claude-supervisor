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
		// One-shot process resolving one tier: it walks the index once, so a
		// cache would be built and discarded without a second read to serve.
		return answertier.Main(argv, answerTierDeps(nil, nil))
	})
}

// answerTierDeps wires the entry point to the real machine. cache memoises the
// task index across calls while the vault pages it walks are unchanged; nil
// builds the index on every call.
func answerTierDeps(
	cache *fleetsessions.TaskIndexCache,
	vaultIndexes *fleetboard.VaultIndexCache,
) answertier.MainDeps {
	registry := sessionidentity.NewRegistry("")
	return answertier.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Registry: func() (fleetboard.Registry, bool) {
			return fleetboard.RegistryRecords(registry)
		},
		Inputs: answertier.Inputs{
			TaskIndexChecked: func(ctx context.Context) (fleetsessions.Index, string) {
				if cache == nil {
					return fleetsessions.BuildTaskIndexChecked(ctx, fleetsessions.Config{})
				}
				return cache.IndexChecked(ctx, fleetsessions.Config{})
			},
			// A single-session lookup answers from the flagged tick's shared index
			// snapshot when it can prove the page is current and falls back to the
			// cached walk otherwise, so the resolver no longer lists every vault
			// page directory per question. Nil cache keeps the whole-index path.
			TaskOf: func(ctx context.Context, sessionID string) (fleetsessions.TaskRef, bool, string) {
				if cache == nil {
					index, failure := fleetsessions.BuildTaskIndexChecked(ctx, fleetsessions.Config{})
					if failure != "" {
						return fleetsessions.TaskRef{}, false, failure
					}
					meta, ok := index.Meta[sessionID]
					return fleetsessions.TaskRef{Title: meta.Title, Path: meta.Path}, ok, ""
				}
				return cache.TaskOfChecked(ctx, sessionID)
			},
			Roots: answertier.DefaultVaultRoots(),
			// The vault index answers "which goal/topic owns this task" and moves
			// only when a page changes; vaultIndexes reuses one build per vault for
			// a short TTL so a burst of question registrations and answer-tier probes
			// does not rebuild it every time (0.85 s of the v0.584.8 300 s profile).
			IndexFor: func(ctx context.Context, vault string) *fleetboard.VaultIndex {
				if vaultIndexes != nil {
					return vaultIndexes.For(ctx, vault)
				}
				return fleetboard.VaultIndexFromLiveVaultAPI(ctx, []string{vault})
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
