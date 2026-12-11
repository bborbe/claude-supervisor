// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"regexp"
	"strings"
	"sync"

	"github.com/bborbe/claude-supervisor/pkg"
)

// anchorKinds are the three page kinds a session can be anchored to, in the same
// order the vault-api serves them.
var anchorKinds = []string{"task", "goal", "topic"}

// terminalStatuses are the statuses whose page still names a session but permits
// a close. It is `close-worker.py`'s TERMINAL, which includes `hold` — the
// operator's own decision, not an absence of one.
var terminalStatuses = map[string]bool{
	"completed": true,
	"aborted":   true,
	"hold":      true,
}

// productionTouchingMarker is the checkbox marker that declares an operator gate.
const productionTouchingMarker = "⚠️ production-touching"

// cardIDPattern is the 32-hex attention card id.
var cardIDPattern = regexp.MustCompile(`[0-9a-f]{32}`)

// VaultAnchor answers the close path's anchor questions from the vault API.
//
// It reads the row index ONCE and caches it, because the three questions are
// asked about one session in a single close and each would otherwise walk three
// kinds.
type VaultAnchor struct {
	Client pkg.VaultAPIClient

	once     sync.Once
	rows     map[string]pkg.VaultAPIRow
	kinds    map[string]string
	complete bool
}

// Sessions is `find_tasks` reduced to "which session ids does any page carry".
//
// `complete` false means a read failed: the search proved nothing, which is NOT
// the same as "nothing anchors it" and must read as `task-unresolved`.
func (a *VaultAnchor) Sessions(context.Context) (map[string]bool, bool) {
	a.load()
	carried := make(map[string]bool, len(a.rows))
	for sessionID := range a.rows {
		carried[sessionID] = true
	}
	return carried, a.complete
}

// Open reports whether the session's page is non-terminal.
func (a *VaultAnchor) Open(_ context.Context, sessionID string) bool {
	a.load()
	row, ok := a.rows[sessionID]
	if !ok {
		return false
	}
	return !terminalStatuses[strings.ToLower(strings.TrimSpace(row.Status))]
}

// GateUncarded is `uncarded_gate()`: a declared operator gate with no card.
//
// A page that cannot be read answers FALSE — "cannot tell" — so the caller falls
// through to the generic `task-not-terminal` refusal. That still refuses; it is
// only less specific, and inventing a gate would refuse a task that has none.
func (a *VaultAnchor) GateUncarded(ctx context.Context, sessionID string) bool {
	a.load()
	row, ok := a.rows[sessionID]
	if !ok {
		return false
	}
	kind, ok := a.kinds[sessionID]
	if !ok {
		return false
	}
	page, err := a.Client.Page(ctx, kind, row.ID)
	if err != nil {
		return false
	}
	if !GateDeclared(page.Body) {
		return false
	}
	return !CardRecorded(page.Frontmatter, page.Body)
}

// load reads the row index once.
func (a *VaultAnchor) load() {
	a.once.Do(func() {
		a.rows = map[string]pkg.VaultAPIRow{}
		a.kinds = map[string]string{}
		if a.Client == nil {
			return
		}
		complete := true
		for _, kind := range anchorKinds {
			// A background context is deliberate: load() is called from the three
			// interface methods, which do not all carry one, and the reads are
			// bounded by the client's own timeout.
			rows, err := a.Client.ListAll(context.Background(), kind)
			if err != nil {
				complete = false
				continue
			}
			for _, row := range rows {
				if row.SessionID == "" {
					continue
				}
				a.rows[row.SessionID] = row
				a.kinds[row.SessionID] = kind
			}
		}
		a.complete = complete
	})
}

// GateDeclared is `gate_declared()`: a task checkbox naming a production-touching
// or operator-only step.
func GateDeclared(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ] ") && strings.Contains(trimmed, productionTouchingMarker) {
			return true
		}
	}
	return false
}

// CardRecorded is `card_recorded()`: a card id by either convention — the
// frontmatter key, or a 32-hex token in the body's last progress line.
func CardRecorded(frontmatter map[string]any, body string) bool {
	if id, ok := frontmatter["card_id"].(string); ok && strings.TrimSpace(id) != "" {
		return true
	}
	return cardIDPattern.MatchString(body)
}
