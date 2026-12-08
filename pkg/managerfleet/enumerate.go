// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"sort"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// The two tiers whose manager has a subject page, and so a census row.
const (
	// KindGoal is a goal manager; its subject is a page in `24 Goals/`.
	KindGoal = "goal"
	// KindTopic is a topic manager; its subject is a page in `23 Topics/`.
	KindTopic = "topic"
)

// Manager is one live manager session and the subject it registered.
type Manager struct {
	// SessionID is the manager's session id.
	SessionID string
	// Name is the name the session registered under — its tab title.
	Name string
	// Kind is KindGoal or KindTopic, and empty when Unreadable is set.
	Kind string
	// Subject is the page name the registration names.
	Subject string
	// Vault is the registration's vault, folded to the live vault's name.
	Vault string
	// Unreadable is why the registration could not be read. A session whose
	// record exists and cannot be parsed is listed with this set rather than
	// dropped: its tier is unknown, and an invisible manager is the worse error.
	Unreadable string
}

// Enumerate returns every live manager session that has a subject page.
//
// A live manager is an entry of the session registry whose pid is running and
// whose session wrote a registration, `<workerManagerDir>/<session>.json`. Only
// the `goal` and `topic` tiers are returned: the fleet manager has no subject
// page and a `task` registration is a worker's, so neither is a census row. A
// session with no registration is a worker or a hand-opened tab and is skipped.
//
// The result is sorted by subject, then session id. An unreadable registry is an
// error, never an empty list: "no managers" and "could not ask" must differ.
func Enumerate(
	ctx context.Context,
	registry pkg.SessionRegistry,
	workerManagerDir string,
) ([]Manager, error) {
	live, err := registry.Live(ctx)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read live sessions")
	}
	managers := make([]Manager, 0)
	seen := make(map[string]bool, len(live))
	for _, entry := range live {
		// Two live entries can carry one session id; the session is one manager.
		if seen[entry.SessionID] {
			continue
		}
		seen[entry.SessionID] = true
		record, found, err := sweepgate.ReadRegistration(ctx, workerManagerDir, entry.SessionID)
		if err != nil {
			managers = append(managers, Manager{
				SessionID:  entry.SessionID,
				Name:       entry.Name,
				Unreadable: "manager registration is unreadable",
			})
			continue
		}
		if !found || (record.Branch != KindGoal && record.Branch != KindTopic) {
			continue
		}
		managers = append(managers, Manager{
			SessionID: entry.SessionID,
			Name:      entry.Name,
			Kind:      record.Branch,
			Subject:   record.Subject,
			Vault:     sweepgate.VaultName(record.Vault),
		})
	}
	sort.Slice(managers, func(i, j int) bool {
		if managers[i].Subject != managers[j].Subject {
			return managers[i].Subject < managers[j].Subject
		}
		return managers[i].SessionID < managers[j].SessionID
	})
	return managers, nil
}
