// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"log"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// newReaperJob builds the one ReaperJob that replaces IdleReaperJob: the four
// reapers as five adapters (idle-close, terminal-task, stood-down-close,
// manager-reap, drive-reap), each calling existing code unchanged.
func newReaperJob(
	ctx context.Context,
	supervisor pkg.Supervisor,
	registry pkg.SessionRegistry,
	heartbeats pkg.HeartbeatReader,
	vaults pkg.VaultLister,
	now libtime.CurrentDateTimeGetter,
	finished *managerfleet.FinishedCloser,
) (*pkg.ReaperJob, error) {
	verdicts := pkg.NewKeepaliveVerdicts(registry, supervisor.List, heartbeats.Rows)
	roleFor := func(ctx context.Context, sessionID string) (string, error) {
		sessions, err := supervisor.List(ctx)
		if err != nil {
			return "", err
		}
		for _, session := range sessions {
			if session.ID == sessionID {
				return session.Role, nil
			}
		}
		return "", nil
	}
	configured, err := vaults.List(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "list vaults failed")
	}
	// The terminal-task reaper reads through vault-api like the daemon's own
	// close-on-terminal path: a reaper that scanned task directories would be
	// the second definition of a vault page this conversion removes. The names
	// are deduped, because two families may serve the same vault and a repeated
	// name would list the same vault twice per tick.
	vaultNames := make([]string, 0, len(configured))
	seenVault := map[string]bool{}
	for _, vault := range configured {
		name := vaultNameOf(vault.Name, vault.Path)
		if name == "" || seenVault[name] {
			continue
		}
		seenVault[name] = true
		vaultNames = append(vaultNames, name)
	}
	var terminalResolver pkg.AnchoredTaskResolver
	// The client is built once so the reaper can read its transport-level
	// ListVault count: the per-pass line is what proves the resolver reads each
	// vault once instead of once per session.
	terminalClient := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	if len(vaultNames) > 0 {
		terminalResolver = pkg.NewVaultAPIAnchoredTaskResolver(terminalClient, vaultNames)
	} else {
		log.Printf("terminal-task reaper: disabled — no vault name is configured, " +
			"so there is nothing to scope a vault-api read to")
	}

	idle := &pkg.IdleReaperJob{
		Supervisor: supervisor,
		Keep:       finished.KeepReason,
		Now:        func() time.Time { return now.Now().Time() },
	}
	reapers := []pkg.Reaper{
		&pkg.IdleCloseReaper{Job: idle},
		&pkg.TerminalTaskReaper{
			Supervisor:     supervisor,
			Resolver:       terminalResolver,
			Vaults:         vaultNames,
			ListVaultCalls: terminalClient.ListVaultCalls,
			Refuse:         finished.RefuseTerminal,
			Logf:           func(line string) { log.Printf("%s", line) },
		},
		newStoodDownReaper(supervisor, terminalClient, configured, verdicts),
		pkg.NewManagerReapReaper(verdicts, roleFor, supervisor),
		pkg.NewDriveReapReaper(verdicts, roleFor, supervisor),
	}
	return &pkg.ReaperJob{
		Reapers: reapers,
		Logf:    func(line string) { log.Printf("%s", line) },
	}, nil
}

// newFinishedCloser builds the job that ends a finished session which did not end
// itself: headless or in a tab, on a task, goal or topic page.
//
// It closes through the Stop endpoint's Stopper and takes that Stopper's drive slot
// for the ask. A family whose flagged tick is disabled is not served, so one switch
// turns off everything that opens or closes that family's rows.
func newFinishedCloser(
	supervisor pkg.ChildLister,
	heartbeats pkg.HeartbeatReader,
	registry pkg.SessionRegistry,
	tabs pkg.TabClient,
	stopper *managerfleet.Stopper,
	families []pkg.FamilyConfig,
	attentionURL string,
	now libtime.CurrentDateTimeGetter,
) *managerfleet.FinishedCloser {
	joiner := pkg.NewWeztermPaneJoiner("")
	return &managerfleet.FinishedCloser{
		Rows: pkg.VaultAPIFlaggedRowsSource{
			Client:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
			Supervisor: supervisor,
			Heartbeats: heartbeats,
			Registry:   registry,
			Now:        now,
		},
		Registry:  registry,
		Closer:    stopper,
		Holds:     sessionholds.DefaultDeps(),
		OpenCards: openCardsFromURL(attentionURL),
		Deps:      managerfleet.NewEnvCloseDeps(*flaggedTickVaultAPIURL, joiner, tabs, now),
		Pane:      managerfleet.NewPane(joiner, tabs, now),
		Slot:      stopper.Driver,
		Serves: func(ctx context.Context, vault string) bool {
			for _, family := range families {
				if family.Interval > 0 && pkg.RefuseForeignVault(ctx, family.Vault, vault, "") == nil {
					return true
				}
			}
			return false
		},
		Now: now,
	}
}

// newStoodDownReaper builds the stood-down close, re-reading the marker store.
func newStoodDownReaper(
	supervisor pkg.Supervisor,
	pages pkg.VaultScopedTaskLister,
	vaults []pkg.Vault,
	verdicts func(context.Context) ([]pkg.LivenessVerdict, error),
) pkg.Reaper {
	candidates := func(ctx context.Context) ([]pkg.StoodDownCandidate, error) {
		out, _, runErr := managerLivenessRunner()(ctx, "--stood-down-past", "60")
		if runErr != nil {
			return nil, runErr
		}
		return pkg.ParseStoodDownCandidates(ctx, out)
	}
	sessionFor := func(ctx context.Context, base string) (string, error) {
		for _, vault := range vaults {
			for _, kind := range []string{pkg.OpenKindGoal, pkg.OpenKindTopic} {
				page := pkg.ReadOpenPage(ctx, pages, vault, kind, base)
				if page.Found && page.ReadErr == nil {
					return page.Fields["claude_session_id"], nil
				}
			}
		}
		return "", nil
	}
	live := func(ctx context.Context, sessionID string) (bool, error) {
		all, err := verdicts(ctx)
		if err != nil {
			return false, err
		}
		for _, verdict := range all {
			if verdict.SessionID == sessionID {
				return verdict.Liveness == pkg.LivenessLive, nil
			}
		}
		return false, nil
	}
	return &pkg.StoodDownCloseReaper{
		Supervisor: supervisor,
		Candidates: candidates,
		SessionFor: sessionFor,
		Live:       live,
	}
}
