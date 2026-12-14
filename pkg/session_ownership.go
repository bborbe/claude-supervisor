// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The ownership readers shared by the gate filter and adopt-orphans, ported from
// `scripts/session-ownership.py`. Three questions, one answer each, so the two
// callers cannot drift.

// SessionOwnershipRegistryDir is where the session registry lives.
const SessionOwnershipRegistryDir = "~/.claude/sessions"

// HeadlessKeyPrefix keys a pane-less headless row by its store item id.
const HeadlessKeyPrefix = "hst:"

// ReplayMark stamps a row the feed returned from its event-log fallback.
const ReplayMark = "⟳replay"

var (
	// ownershipPaneRow matches a digit pane row marker, padded.
	ownershipPaneRow = regexp.MustCompile(`^\s*\[\s*(\d+)\s*\]`)
	// ownershipHeadlessRow matches the pane-less headless row marker.
	ownershipHeadlessRow = regexp.MustCompile(`^\s*\[\s*hst\s*\]`)
	// ownershipRowMarker matches the start of any row.
	ownershipRowMarker = regexp.MustCompile(`^\s*\[`)
	// ownershipAnswerItem reads the store item id from the answer continuation.
	ownershipAnswerItem = regexp.MustCompile(`attention-answer\.py answer (\S+)`)
	// ownershipOwnerLine reads the owner line of a pane-less row.
	ownershipOwnerLine = regexp.MustCompile(`^\s*owner:\s*(\S+)\s*$`)
)

// LoadLedgerChecked returns the spawn records keyed by session id, or nil when
// the store could not be read.
//
// `nil` and an empty ledger are different answers: nil is "could not read it" —
// an unreachable controller, a non-200, or a body that is not a row array — and
// adopt-orphans must refuse on nil rather than adopt on no evidence.
func LoadLedgerChecked(endpoint string) SpawnLedger {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL"))
	}
	// io.Discard, never nil: ReadSpawnLedger's failure path writes its cause to
	// this writer, so a nil one panics instead of returning nil on an unreadable
	// ledger.
	return ReadSpawnLedger(endpoint, 15*time.Second, io.Discard, nil)
}

// SessionOwnershipClaimsPath resolves the claims store path: the env override,
// then `~/.claude/state/ownership-claims.json`.
func SessionOwnershipClaimsPath() string {
	return defaultOwnershipClaimsPath()
}

// LoadClaims opens ownership claims, keyed by gated session id, or an empty map
// when unreadable.
//
// Only entries carrying a non-empty `manager` are returned; a malformed entry is
// skipped rather than read as a claim held by nobody. An unreadable store fails
// open — a claim store that cannot be read must never silence a manager's watcher.
func LoadClaims(path string) map[string]string {
	if path == "" {
		path = SessionOwnershipClaimsPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return map[string]string{}
	}
	rawClaims, ok := top["claims"]
	if !ok {
		return map[string]string{}
	}
	var claims map[string]json.RawMessage
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(claims))
	for sid, raw := range claims {
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entry); err != nil {
			continue
		}
		var manager string
		if rawManager, ok := entry["manager"]; ok {
			if err := json.Unmarshal(rawManager, &manager); err != nil {
				continue
			}
		}
		if manager != "" {
			out[sid] = manager
		}
	}
	return out
}

// IsManager reports whether a spawner was never itself spawned, or was spawned AS
// a manager.
//
// Only an explicit `manager` role counts, and a record with no role reads as a
// worker — defaulting the other way would flip every pre-field record to manager
// and drop the whole fleet's gates.
func IsManager(sessionID string, ledger SpawnLedger) bool {
	if sessionID == "" {
		return false
	}
	record, ok := ledger[sessionID]
	if !ok {
		return true
	}
	role, _ := record["role"].(string)
	return role == "manager"
}

// IsHuman reports whether the gated session is the operator's own workspace.
//
// Only an explicit `human` role counts, and the default is the OPPOSITE of
// IsManager's: an unrecorded session is never silently excluded.
func IsHuman(sessionID string, ledger SpawnLedger) bool {
	if sessionID == "" {
		return false
	}
	record := ledger[sessionID]
	role, _ := record["role"].(string)
	return role == "human"
}

// IsHeadless reports whether the session was spawned headless.
//
// Only an explicit `mode: headless` counts — an unrecorded session is never
// silently excluded.
func IsHeadless(sessionID string, ledger SpawnLedger) bool {
	if sessionID == "" {
		return false
	}
	record := ledger[sessionID]
	mode, _ := record["mode"].(string)
	return mode == "headless"
}

// IsHeadlessKey reports whether pane is a pane-less headless key.
func IsHeadlessKey(pane string) bool {
	return strings.HasPrefix(pane, HeadlessKeyPrefix)
}

// HeadlessKey returns `hst:<store item id>` for the row at lines[index], or "".
//
// Reads the row's continuation lines only — up to the next `[...]` row marker —
// so an `answer:` line can never be borrowed from a neighbouring row.
func HeadlessKey(lines []string, index int) string {
	if index < 0 || index+1 >= len(lines) {
		return ""
	}
	for _, line := range lines[index+1:] {
		if ownershipRowMarker.MatchString(line) {
			return ""
		}
		if match := ownershipAnswerItem.FindStringSubmatch(line); match != nil {
			return HeadlessKeyPrefix + match[1]
		}
	}
	return ""
}

// OwnerOf returns the session id a pane-less row declares on its `owner:` line,
// or "".
//
// The scan stops at the next `[...]` row marker, so an `owner:` line can never
// be borrowed from a neighbouring row.
func OwnerOf(lines []string, index int) string {
	if index < 0 || index+1 >= len(lines) {
		return ""
	}
	for _, line := range lines[index+1:] {
		if ownershipRowMarker.MatchString(line) {
			return ""
		}
		if match := ownershipOwnerLine.FindStringSubmatch(line); match != nil {
			return match[1]
		}
	}
	return ""
}

// FeedRow is one row of a `who-needs-me` render: its identity and whether the
// feed marked it replayed.
type FeedRow struct {
	Pane     string
	Replayed bool
}

// FeedRows returns the (pane, replayed) pairs in a render, first-appearance order.
//
// A digit row is keyed by its pane id; a pane-less `[ hst]` row is keyed by
// `hst:<store item id>`. The replay mark is carried from the row line, never
// re-derived.
func FeedRows(lines []string) []FeedRow {
	out := []FeedRow{}
	seen := map[string]bool{}
	for index, line := range lines {
		var pane string
		if match := ownershipPaneRow.FindStringSubmatch(line); match != nil {
			pane = match[1]
		} else if ownershipHeadlessRow.MatchString(line) {
			pane = HeadlessKey(lines, index)
			if pane == "" {
				continue
			}
		} else {
			continue
		}
		if seen[pane] {
			continue
		}
		seen[pane] = true
		out = append(out, FeedRow{Pane: pane, Replayed: strings.Contains(line, ReplayMark)})
	}
	return out
}

// LiveIDs returns the session ids the registry lists, or nil when the registry is
// unreadable.
//
// nil is not "nothing is live": it is unknown, and the caller fails open.
func LiveIDs(registryDir string) map[string]bool {
	if registryDir == "" {
		registryDir = ownershipExpandHome(SessionOwnershipRegistryDir)
	}
	entries, err := os.ReadDir(registryDir)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(registryDir, entry.Name()))
		if err != nil {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(data, &record); err != nil {
			continue
		}
		sid, _ := record["sessionId"].(string)
		if sid == "" {
			sid, _ = record["session_id"].(string)
		}
		if sid != "" {
			out[sid] = true
		}
	}
	return out
}

// SortedLiveIDs returns the ids of a LiveIDs set, sorted, or nil.
func SortedLiveIDs(ids map[string]bool) []string {
	if ids == nil {
		return nil
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
