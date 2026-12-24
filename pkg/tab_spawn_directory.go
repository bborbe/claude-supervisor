// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"sync"
)

// TabSpawnDirectory remembers the role and owner a spawn call knew for a tab it
// opened, so the tab record writer's first post can carry both fields without
// waiting for the spawn ledger row.
//
// ⚠️ The spawn path registers the tab in the registry BEFORE it posts the
// ledger row (`open_tab.go` `resolveSessionID` then `postLedger`; `tab_spawn.go`
// `awaitRegistration` then `postLedger`), so the tab writer may adopt the session
// in a gap where the ledger answers 404. Without this directory the first post
// had no role — and no owner at all — for that window.
//
// ⚠️ Best effort, not a guarantee: the entry is written after registry
// registration and the owner resolution, so the writer's first post can race
// ahead of it (its ledger lookup covers that case). Entries are never cleared; a
// later goal/topic page stamp or fleet-manager registration still wins in
// `resolveTabIdentity`. A resume records nothing — the resumed session already
// has its own ledger row and page stamps.
type TabSpawnDirectory interface {
	// Record stores the spawn facts for sessionID.
	Record(sessionID, role, owner string)
	// Lookup returns the stored role and owner, ok=false when the session was
	// not spawned by this daemon.
	Lookup(sessionID string) (role, owner string, ok bool)
}

// NewTabSpawnDirectory creates an in-memory spawn directory.
func NewTabSpawnDirectory() *TabSpawnDirectoryMemory {
	return &TabSpawnDirectoryMemory{entries: map[string]tabSpawnEntry{}}
}

type tabSpawnEntry struct {
	role  string
	owner string
}

// TabSpawnDirectoryMemory is the in-memory TabSpawnDirectory.
type TabSpawnDirectoryMemory struct {
	mutex   sync.Mutex
	entries map[string]tabSpawnEntry
}

// Record implements TabSpawnDirectory.
func (d *TabSpawnDirectoryMemory) Record(sessionID, role, owner string) {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.entries == nil {
		d.entries = map[string]tabSpawnEntry{}
	}
	d.entries[sessionID] = tabSpawnEntry{role: role, owner: owner}
}

// Lookup implements TabSpawnDirectory.
func (d *TabSpawnDirectoryMemory) Lookup(sessionID string) (string, string, bool) {
	if d == nil || strings.TrimSpace(sessionID) == "" {
		return "", "", false
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	entry, ok := d.entries[sessionID]
	return entry.role, entry.owner, ok
}

// tabSpawnOwner returns the owner a tab spawn's role and spawner resolve to:
// a human tab is the operator's own workspace, a manager tab takes its subject
// when the caller named one (goal:/topic:), and any other tab walks the
// spawner's owner chain with `fleet` as the fallback.
func tabSpawnOwner(
	ctx context.Context,
	role, kind, subject, spawnerSessionID, cwd string,
	resolver OwnerResolver,
) string {
	if strings.TrimSpace(role) == RoleHuman {
		return ObservedOwnerOperator
	}
	if owner := ObservedOwnerFor(kind, subject); owner != "" {
		return owner
	}
	if resolver != nil && strings.TrimSpace(spawnerSessionID) != "" {
		if aware, ok := resolver.(SpawnOwnerResolver); ok {
			return aware.SpawnOwner(ctx, spawnerSessionID, cwd)
		}
		return resolver.ResolveOwner(ctx, spawnerSessionID)
	}
	return ObservedOwnerFleet
}
