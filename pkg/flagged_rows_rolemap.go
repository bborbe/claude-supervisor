// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
)

// This file is slice 8 of the `scripts/flagged-rows.py` → Go port: `role_map()`.

// FlaggedRoleMap reads a role-map JSON file, or returns nil when it cannot be read
// or parsed — the port of `role_map()`. A nil map is the Python's `None`.
func FlaggedRoleMap(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}
