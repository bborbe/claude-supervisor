// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DigestPath is the sweep-gate loop's state file for one vault and subject, under
// the gate-loop state directory (`MANAGER_GATE_LOOP_STATE_DIR`, default
// `~/Library/Application Support/attention-controller/sweep-gate-loop` — the
// controller's own root, because its notify job is the folder's writer).
func DigestPath(stateDir, subject, vault string) string {
	return filepath.Join(stateDir, strings.ToLower(vault), Slug(subject)+".json")
}

// ResetDigest clears the loop's digest so the next tick renders a full sweep.
//
// The three report lines are the whole contract: what the digest was, what it becomes, and how
// many `busy_since` entries are kept. A dry run reports the same `after` value and says it was
// not written, so the operator can see exactly what would change.
func ResetDigest(stateDir, subject, vault string, dry bool, now time.Time) ([]string, error) {
	path := DigestPath(stateDir, subject, vault)
	if _, err := filepath.Glob(path); err != nil {
		return nil, err
	}
	if !fileExists(path) {
		return []string{
			"  before   " + path + " absent",
			"  after    absent — next tick is a first-run full sweep",
		}, nil
	}
	data := ReadJSON(path)
	before := "(no digest key)"
	if value, ok := data["digest"].(string); ok && value != "" {
		before = value
	}
	after := "reset-" + NowISO(now)
	if !dry {
		data["digest"] = after
		data["reset_at"] = NowISO(now)
		if err := WriteJSON(path, data); err != nil {
			return nil, err
		}
	}
	suffix := ""
	if dry {
		suffix = " (dry-run, not written)"
	}
	return []string{
		"  before   " + path + " digest " + before,
		"  after    digest " + after + suffix + " — next tick renders a full sweep",
		"  kept     busy_since (" + strconv.Itoa(len(busySince(data))) + " entries)",
	}, nil
}

// busySince is the digest's kept-entries map, or nil.
func busySince(data map[string]any) map[string]any {
	value, _ := data["busy_since"].(map[string]any)
	return value
}

// fileExists reports whether path names an existing file.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
