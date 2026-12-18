// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// activityGlyph is the decoration WezTerm puts in front of a pane title (one or two non-word
// characters and a space). Decoration on the title, never part of the name.
var activityGlyph = regexp.MustCompile(`^[^[:alnum:]_[:space:]]{1,2}[[:space:]]+`)

// ReadPanes lists every WezTerm pane through the claude-wrapper pane route.
//
// ⚠️ **`ok=false` is a FAILED query, never an empty list.** A failed pane-list read cannot
// prove a pane is gone any more than it can prove one is live, so the caller must treat it as the
// unanswered third state. An EMPTY list with `ok=true` is reserved for a transport that answered
// with zero panes — and for an absent daemon (connection refused), the absent-transport case
// of docs/pane-reads.md; any other failure stays `ok=false`.
func ReadPanes(ctx context.Context) ([]Pane, bool) {
	list, err := paneclient.FromEnv().List(ctx)
	if err != nil {
		if errors.Is(err, paneclient.ErrPaneTransportAbsent) {
			return []Pane{}, true
		}
		return nil, false
	}
	panes := make([]Pane, 0, len(list))
	for _, row := range list {
		panes = append(panes, Pane{
			PaneID:   row.PaneID,
			WindowID: row.WindowID,
			Title:    row.Title,
		})
	}
	return panes, true
}

// RegistryNames maps a session NAME to its session id, for the pane join. A later entry wins on a
// clash, which is what the Python's dict assignment did.
func RegistryNames(ctx context.Context, dir string) map[string]string {
	names := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name())) // #nosec G304 -- operator state dir.
		if readErr != nil {
			continue
		}
		var decoded map[string]any
		if unmarshalErr := json.Unmarshal(data, &decoded); unmarshalErr != nil {
			continue
		}
		sessionID := stringOrEmpty(decoded["sessionId"])
		if sessionID == "" {
			sessionID = stringOrEmpty(decoded["session_id"])
		}
		name := stringOrEmpty(decoded["name"])
		if sessionID != "" && name != "" {
			names[name] = sessionID
		}
	}
	return names
}

// SessionPane is the pane currently showing this session, or nil when the listing has none.
//
// The registry carries no pane id, so a session id joins to its pane through the registry NAME,
// which is what the tab TITLE carries — and the title may be decorated with WezTerm's activity
// glyph, which is stripped only when the decorated form is not itself a registered name.
func SessionPane(sessionID string, listing []Pane, names map[string]string) any {
	for _, pane := range listing {
		name := pane.Title
		if _, known := names[name]; !known {
			name = activityGlyph.ReplaceAllString(name, "")
		}
		if names[name] == sessionID {
			return pane.PaneID
		}
	}
	return nil
}

// stringOrEmpty reads a JSON string, treating a missing or non-string value as empty.
func stringOrEmpty(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}
