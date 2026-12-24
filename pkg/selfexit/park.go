// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// parkGuard refuses a park nothing will wake: "" when verdict is not a park, or
// when a registered park watch names the session.
//
// It has no "producer not installed" exemption. The watch is written by
// `park-event`, which ships with this binary.
func (d Deps) parkGuard(sid, label, verdict string) string {
	if !strings.HasPrefix(verdict, parkedPrefix) || d.watched(sid) {
		return ""
	}
	return fmt.Sprintf("%s: %s, but no registered park watch names session %s — a park with no watch never wakes;"+
		" register one with `park-event register`", label, verdict, sid)
}

// watched reports whether a registered park watch names the session. An absent
// store is "no watch": the first `register` creates it.
func (d Deps) watched(sid string) bool {
	store := firstNonEmpty(
		d.Getenv("PARK_EVENT_STATE_DIR"),
		filepath.Join(d.Home, ".claude", "state", "park-events"),
	)
	entries, err := os.ReadDir(store)
	if err != nil {
		return false
	}
	found := false
	for _, entry := range entries {
		// `*.lock` files are normal while a `register` runs.
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		path := filepath.Join(store, entry.Name())
		sessions, problem := readWatch(path)
		if problem != "" {
			d.warn(fmt.Sprintf("park watch %s %s", path, problem))
			continue
		}
		found = found || slices.Contains(sessions, any(sid))
	}
	return found
}

func readWatch(path string) (sessions []any, problem string) {
	raw, err := os.ReadFile(path) // #nosec G304 -- a listed park-watch record
	if err != nil {
		return nil, "is unreadable or malformed — skipped"
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, "is unreadable or malformed — skipped"
	}
	fields, _ := parsed.(map[string]any)
	members, ok := fields["sessions"]
	if !ok {
		return nil, "carries no `sessions` key — not a watch"
	}
	sessions, ok = members.([]any)
	if !ok {
		return nil, "has a non-list `sessions` value — not a watch"
	}
	return sessions, ""
}
