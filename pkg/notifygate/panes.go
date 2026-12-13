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
)

// activityGlyph is the decoration WezTerm puts in front of a pane title (one or two non-word
// characters and a space). Decoration on the title, never part of the name.
var activityGlyph = regexp.MustCompile(`^[^[:alnum:]_[:space:]]{1,2}[[:space:]]+`)

// ReadPanes lists every WezTerm pane.
//
// ⚠️ **`ok=false` is a FAILED query, never an empty list.** A failed `wezterm cli list` cannot
// prove a pane is gone any more than it can prove one is live, so the caller must treat it as the
// unanswered third state. An EMPTY list with `ok=true` is reserved for a transport that answered
// with zero panes and for a machine with no `wezterm` binary at all — an absent transport has no
// panes, and the Hold window is a WezTerm concept. Only a missing binary reads that way; any
// other failure stays `ok=false`.
func ReadPanes(ctx context.Context, runner Runner) ([]Pane, bool) {
	result, err := runner(ctx, "wezterm", []string{"cli", "list", "--format", "json"}, "")
	if err != nil {
		// A missing binary is the ordinary "no wezterm here" case.
		if os.IsNotExist(err) {
			return []Pane{}, true
		}
		return nil, false
	}
	if result.ExitCode != 0 {
		return nil, false
	}
	var raw any
	if unmarshalErr := json.Unmarshal([]byte(result.Stdout), &raw); unmarshalErr != nil {
		return nil, false
	}
	list, isList := raw.([]any)
	if !isList {
		return nil, false
	}
	panes := make([]Pane, 0, len(list))
	for _, entry := range list {
		object, isObject := entry.(map[string]any)
		if !isObject {
			continue
		}
		panes = append(panes, Pane{
			PaneID:   object["pane_id"],
			WindowID: object["window_id"],
			Title:    stringOrEmpty(object["title"]),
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
