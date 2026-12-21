// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// HoldsPath is the operator's session-hold store.
//
// Inlined rather than shelling out to `claude-wrapper session-holds`: the plugin's scripts do not
// import each other, and a subprocess dependency on a plugin path is a fail-open.
func HoldsPath() string {
	if override := os.Getenv("SUPERVISOR_HOLDS"); override != "" {
		return override
	}
	current := serviceStateDir("session-holds.json")
	if _, err := os.Stat(current); err == nil {
		return current
	}
	if legacy := legacyHoldsPath(); legacy != "" {
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return current
}

// legacyHoldsPath is the pre-move hold store, read only when the moved store does not
// exist yet so an operator hold set before the move is not read as "not held".
func legacyHoldsPath() string {
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "session-holds.json")
}

// ReadHolds is the operator's session holds, keyed on session id. Empty on any read failure.
//
// ⚠️ **A missing or corrupt store reads as "nothing held", and that direction is chosen.**
// Inventing a hold would silence a real escalation; reading a real store as empty merely fails to
// honour a hold. The two costs are not symmetric, so the failure leans towards the gate still
// being published.
//
// Reads are lock-free because the writer lands every change through an atomic rename.
func ReadHolds(ctx context.Context, path string) map[string]any {
	data, err := os.ReadFile(path) // #nosec G304 -- the hold store path is operator config.
	if err != nil {
		return map[string]any{}
	}
	var decoded any
	if unmarshalErr := json.Unmarshal(data, &decoded); unmarshalErr != nil {
		return map[string]any{}
	}
	object, isObject := decoded.(map[string]any)
	if !isObject {
		return map[string]any{}
	}
	holds, isHolds := object["holds"].(map[string]any)
	if !isHolds {
		return map[string]any{}
	}
	return holds
}
