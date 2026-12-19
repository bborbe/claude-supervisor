// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetreset clears a fleet's per-session state.
//
// This is the read-side core of `scripts/fleet-reset.py`: the helpers that decide
// which pages are touched and what is removed. The task pages are read through
// vault-api's typed row projection, and the strip's writes go through vault-cli
// (`vault-cli task clear`), so the package parses no frontmatter and rewrites no
// page itself.
package fleetreset

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LinkKeys are the frontmatter keys whose presence marks a page as linked.
var LinkKeys = []string{"claude_session_id", "metrics_sessions"}

// ReadJSON reads a JSON object, or an empty map when the file is absent, unreadable or
// not an object.
//
// ⚠️ **A non-object and an unreadable file both read as `{}`.** A caller counting entries
// cannot tell "no file" from "not an object", and that is deliberate: both mean "nothing
// to clear", which is the safe answer for a reset.
func ReadJSON(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil || data == nil {
		return map[string]any{}
	}
	return data
}

// CountJSONs is the number of `*.json` files directly in the directory.
func CountJSONs(directory string) int {
	paths := globVisible(filepath.Join(directory, "*.json"))
	return len(paths)
}

// CountHolds is the number of hold ENTRIES, not the size of the file. An absent or
// unreadable store counts as zero.
func CountHolds(path string) int {
	holds, ok := ReadJSON(path)["holds"].(map[string]any)
	if !ok {
		return 0
	}
	return len(holds)
}

// FileCount is 1 when the path exists, 0 otherwise.
func FileCount(path string) int {
	if _, err := os.Stat(path); err == nil {
		return 1
	}
	return 0
}

// RegistryEntry is one parsable registry file.
type RegistryEntry struct {
	Path   string
	Record map[string]any
}

// RegistryEntries returns every parsable registry file, sorted by path. Unreadable files
// are skipped rather than reported — a half-written record is not a session to stop.
func RegistryEntries(directory string) []RegistryEntry {
	paths := globVisible(filepath.Join(directory, "*.json"))
	sort.Strings(paths)
	out := make([]RegistryEntry, 0, len(paths))
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		var record map[string]any
		if json.Unmarshal(raw, &record) != nil || record == nil {
			continue
		}
		out = append(out, RegistryEntry{Path: path, Record: record})
	}
	return out
}

// expandHome expands a leading ~ to the user's home directory.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

// globVisible matches paths like filepath.Glob but skips dotfiles, matching Python's glob.
func globVisible(pattern string) []string {
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.HasPrefix(filepath.Base(path), ".") {
			continue
		}
		out = append(out, path)
	}
	return out
}
