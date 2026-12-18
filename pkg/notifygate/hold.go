// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
)

// Pane is one entry of a claude-wrapper pane-listing reading. Only the two fields the join
// uses are typed; the rest of the record is ignored.
type Pane struct {
	PaneID   any    `json:"pane_id"`
	WindowID any    `json:"window_id"`
	Title    string `json:"title"`
}

// PaneWindow is the WezTerm window id owning this pane, or nil when the listing has none.
//
// Read straight off the pane record with no name join, so it answers for a Hold-window pane whose
// title the registry does not know.
//
// ⚠️ **A non-integer `window_id` is nil, not a coercion.** `true` is an int in Python and a bool
// in Go; treating it as a window id would put a gate in a window numbered 1. The Python checked
// `isinstance(window, bool) or not isinstance(window, int)` for exactly that reason.
func PaneWindow(paneID any, listing []Pane) *int {
	wanted := paneDisplay(paneID)
	for _, pane := range listing {
		if paneDisplay(pane.PaneID) != wanted {
			continue
		}
		return windowID(pane.WindowID)
	}
	return nil
}

// HoldWindowID is the role map's Hold window id, or nil when it cannot be read.
//
// Read directly from the map's `Hold.window_id`, never through the server's role map: its `ROLES`
// deliberately excludes Hold, because the Hold window is a parking lot rather than a role and is
// never spawned into.
//
// nil covers BOTH "no role map / unreadable / no Hold key" and "Hold present but not an int", and
// that is deliberate: the caller's documented fallback for all of them is "explicit holds only",
// which answers False — not the unanswered third state.
func HoldWindowID(ctx context.Context, path string) *int {
	data, err := os.ReadFile(path) // #nosec G304 -- the role map path is operator config.
	if err != nil {
		return nil
	}
	var decoded any
	if unmarshalErr := json.Unmarshal(data, &decoded); unmarshalErr != nil {
		return nil
	}
	object, isObject := decoded.(map[string]any)
	if !isObject {
		return nil
	}
	entry, isEntry := object["Hold"].(map[string]any)
	if !isEntry {
		return nil
	}
	return windowID(entry["window_id"])
}

// windowID is the Python's `isinstance(w, bool) or not isinstance(w, int)` guard, plus the
// float-from-JSON case: a JSON `3` decodes to float64, which the Python's json module also
// produced as an int, so an integral float is accepted and anything else is nil.
func windowID(value any) *int {
	switch typed := value.(type) {
	case bool:
		// Python's bool IS an int, which is why the Python refused it explicitly.
		return nil
	case int:
		return &typed
	case float64:
		if typed != float64(int(typed)) {
			return nil
		}
		converted := int(typed)
		return &converted
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return nil
		}
		converted := int(parsed)
		return &converted
	default:
		return nil
	}
}

// paneDisplay renders a pane id the way `str(value)` did, so `7` and `"7"` compare equal.
func paneDisplay(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case json.Number:
		return typed.String()
	default:
		return pythonDisplay(value)
	}
}
