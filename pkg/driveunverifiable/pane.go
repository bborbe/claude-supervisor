// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveunverifiable

import "strings"

// SessionPane is one row of the service's session→pane answer.
type SessionPane struct {
	SessionID string
	Pane      string
}

// PaneForSession is the WezTerm pane id for a session, or "" when none resolves.
//
// ⚠️ **An ambiguous prefix resolves to "" rather than the first match.** Two sessions sharing a
// prefix are not interchangeable, and a guessed pane links the operator to the wrong tab. A
// failed read is "" too — the caller renders "no pane resolves", never a wrong one.
func PaneForSession(sessions []SessionPane, sid string) string {
	hits := make([]string, 0, 2)
	for _, row := range sessions {
		if !strings.HasPrefix(row.SessionID, sid) {
			continue
		}
		if pane := strings.TrimSpace(row.Pane); pane != "" {
			hits = append(hits, pane)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return ""
}

// ResolvePane reads the session→pane answer and resolves one session's pane.
//
// `fetch` is injected so the ambiguity rule is testable without a store: a read that fails must
// be "" (the caller renders "no pane resolves"), never a wrong pane.
func ResolvePane(fetch func() ([]SessionPane, error), sid string) string {
	sessions, err := fetch()
	if err != nil {
		return ""
	}
	return PaneForSession(sessions, sid)
}
