// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"
)

// clock is the wall clock seam; a test can replace it to pin pending-digest staleness.
var clock = libtime.NewCurrentDateTime

const (
	// pendingMaxAge is how long a `--check`'s pending digest stays promotable. A
	// check→save pair lives inside one round (minutes); a pending older than this is a
	// crashed round's leftover and must never be recorded as the baseline.
	pendingMaxAge = 30 * 60
)

func homeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return home
}

func xdgStateHome() string {
	if value := os.Getenv("XDG_STATE_HOME"); value != "" {
		return expandUser(value)
	}
	return expandUser("~/.local/state")
}

func expandUser(path string) string {
	if path == "~" {
		return homeDir()
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir(), path[2:])
	}
	return path
}

func defaultStateDir() string {
	return filepath.Join(xdgStateHome(), "claude-supervisor", "fleet-readings")
}

func legacyStateDir() string {
	return expandUser("~/.claude/state/fleet-readings")
}

func defaultStatePath(session string) string {
	slug := strings.TrimSpace(session)
	if slug == "" {
		slug = "unkeyed"
	}
	return filepath.Join(defaultStateDir(), "fleet-"+slug+".json")
}

func legacyStatePath(session string) string {
	slug := strings.TrimSpace(session)
	if slug == "" {
		slug = "unkeyed"
	}
	return filepath.Join(legacyStateDir(), "fleet-"+slug+".json")
}

// storedDigest mirrors `_stored_digest`: the stored digest, or nil for anything
// unreadable — including valid JSON that is not an object.
func storedDigest(path string) *string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	digest, ok := object["digest"].(string)
	if !ok || digest == "" {
		return nil
	}
	return &digest
}

func timestampNow() string {
	return clock().Now().Time().UTC().Format("2006-01-02T15:04:05") + "+00:00"
}

// saveState mirrors `_save`: an atomic write of the sorted-key, two-space-indented
// JSON document the store carries.
func saveState(path, digest, basis string) error {
	if err := pythonMakedirs(filepath.Dir(path)); err != nil {
		return err
	}
	tmp := path + ".tmp"
	content := "{\n" +
		"  \"basis\": " + jsonQuote(basis) + ",\n" +
		"  \"digest\": " + jsonQuote(digest) + ",\n" +
		"  \"saved_at\": " + jsonQuote(timestampNow()) + "\n" +
		"}\n"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return pyOSError(err, tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		return pyOSError(err, tmp)
	}
	return nil
}

func pendingPath(state string) string {
	return state + ".pending"
}

// writePending mirrors `_write_pending`: record the digest THIS `--check` computed,
// for the later `--save` to promote.
func writePending(state, digest string) error {
	if err := pythonMakedirs(filepath.Dir(state)); err != nil {
		return err
	}
	content := "{\"checked_at\": " + jsonQuote(timestampNow()) +
		", \"digest\": " + jsonQuote(digest) + "}\n"
	if err := os.WriteFile(pendingPath(state), []byte(content), 0o600); err != nil {
		return pyOSError(err, pendingPath(state))
	}
	return nil
}

// pendingDigest mirrors `_pending_digest`: the digest the last `--check` computed, or
// nil when absent, unreadable or STALE.
func pendingDigest(state string) *string {
	raw, err := os.ReadFile(pendingPath(state))
	if err != nil {
		return nil
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	digest, ok := object["digest"].(string)
	if !ok || digest == "" {
		return nil
	}
	checkedAt := parseDT(pythonStr(object["checked_at"]))
	if checkedAt == nil {
		return nil
	}
	if clock().Now().Time().Sub(*checkedAt).Seconds() > pendingMaxAge {
		return nil
	}
	return &digest
}

func clearPending(state string) {
	_ = os.Remove(pendingPath(state))
}

// jsonQuote renders a JSON string the way Python's json.dumps does for ASCII/UTF-8
// text: no HTML escaping.
func jsonQuote(value string) string {
	encoded, err := encodeCompactJSON(value)
	if err != nil {
		return "\"\""
	}
	return encoded
}
