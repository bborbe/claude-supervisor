// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// This file ports `manager-wake.py`'s manager resolution: `registered_candidates`,
// `live_session_ids` and `resolve_manager_session`.
//
// ⚠️ **Neither registry is complete on its own, so the union is the reading.**
// Measured 2026-11-15: the `.session` marker knew 11 of 12 live managers, while
// `worker-manager/` had no registration for the live Development Pipeline Throughput
// manager at all — its newest registration there named a session dead for 135 h, so
// every wake on that subject read NO-PANE against a dead session while the real
// manager went unwoken.
//
// ⚠️ **The `vault` field is deliberately NOT a filter.** The state files carry the old
// vault name while the live vault is renamed, so a vault match would refuse every
// manager.
const (
	// DefaultManagerStateDir holds the per-session subject registrations.
	DefaultManagerStateDir = "~/.claude/state/worker-manager"
	// ManagerStateDirEnv overrides it.
	ManagerStateDirEnv = "WORKER_MANAGER_STATE_DIR"
	// SessionMarkerDirEnv overrides the per-subject arm marker directory.
	SessionMarkerDirEnv = "MANAGER_LIVENESS_STATE_DIR"
)

// DefaultSessionMarkerDir holds the per-subject arm markers. Resolved at init rather
// than declared a const so it honours `XDG_STATE_HOME` as the Python side does.
var DefaultSessionMarkerDir = defaultSessionMarkerDir()

func defaultSessionMarkerDir() string {
	root := defaultStateRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "sweep-gate")
}

// wakeSessionIDShape is the uuid shape a registration's filename must carry. The
// directory also holds `last-<vault>.json` and other non-session records.
var wakeSessionIDShape = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ManagerCandidate is one registration naming a subject.
type ManagerCandidate struct {
	// ResolvedAt is the record's `resolved_at`, or the marker's mtime.
	ResolvedAt time.Time
	// SessionID is the session the registration names.
	SessionID string
	// Branch is the registration's branch.
	Branch string
}

// RegisteredCandidates lists every registration naming the subject, from BOTH
// registries, newest first.
//
//nolint:gocognit,nestif // mirrors registered_candidates over BOTH registries; the union spec pins it
func RegisteredCandidates(
	managerStateDir, sessionMarkerDir, subject, tier string,
) []ManagerCandidate {
	want := strings.ToLower(strings.TrimSpace(subject))
	out := []ManagerCandidate{}

	if entries, err := os.ReadDir(managerStateDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			sessionID := strings.TrimSuffix(entry.Name(), ".json")
			if !wakeSessionIDShape.MatchString(sessionID) {
				// `last-<vault>.json` and other non-session records live in this dir.
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(managerStateDir, entry.Name()))
			if readErr != nil {
				continue
			}
			var record map[string]any
			if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
				continue
			}
			recordSubject, _ := record["subject"].(string)
			if strings.ToLower(strings.TrimSpace(recordSubject)) != want {
				continue
			}
			branch := strings.ToLower(strings.TrimSpace(stringOf(record["branch"])))
			if branch == "" || (tier != "auto" && branch != tier) {
				continue
			}
			out = append(out, ManagerCandidate{
				ResolvedAt: parseRecordTime(record["resolved_at"]),
				SessionID:  sessionID,
				Branch:     branch,
			})
		}
	}

	base := BaseSlug(want)
	if base != "" {
		branches := []string{WakeValidBranchesGoal, WakeValidBranchesTopic, WakeValidBranchesFleet}
		if tier != "auto" {
			branches = []string{tier}
		}
		for _, branch := range branches {
			marker := filepath.Join(sessionMarkerDir, branch+"--"+base+".session")
			raw, readErr := os.ReadFile(marker)
			if readErr != nil {
				continue
			}
			sessionID := strings.TrimSpace(string(raw))
			if !wakeSessionIDShape.MatchString(sessionID) {
				continue
			}
			info, statErr := os.Stat(marker)
			if statErr != nil {
				continue
			}
			out = append(out, ManagerCandidate{
				ResolvedAt: info.ModTime(),
				SessionID:  sessionID,
				Branch:     branch,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ResolvedAt.After(out[j].ResolvedAt)
	})
	return out
}

// ResolveManagerSession answers the subject's manager.
//
// Among every registration in both registries, the NEWEST LIVE session wins and `live`
// is true. A dead registration never outranks a live one, however recent: a manager
// that died after re-registering is exactly the case that typed wakes into nothing.
//
// `live` is nil when the registry could not be read — liveness unknown, so the wake
// proceeds on recency and the pane lookup is the gate.
func ResolveManagerSession(
	managerStateDir, sessionMarkerDir, subject, tier string,
	liveIDs func() (map[string]bool, bool),
) (string, string, *bool) {
	candidates := RegisteredCandidates(managerStateDir, sessionMarkerDir, subject, tier)
	if len(candidates) == 0 {
		return "", "", nil
	}
	live, known := map[string]bool{}, false
	if liveIDs != nil {
		live, known = liveIDs()
	}
	if !known {
		newest := candidates[0]
		return newest.SessionID, newest.Branch, nil
	}
	for _, candidate := range candidates {
		// Candidates are newest first, so the first live one is the newest live one.
		if live[candidate.SessionID] {
			alive := true
			return candidate.SessionID, candidate.Branch, &alive
		}
	}
	dead := false
	newest := candidates[0]
	return newest.SessionID, newest.Branch, &dead
}

// LiveSessionIDs returns the session ids Claude Code's registry lists with a running
// pid. `known` false means the registry could not be read — never read as "none live".
func LiveSessionIDs(registryDir string) (map[string]bool, bool) {
	entries, err := os.ReadDir(registryDir)
	if err != nil {
		return nil, false
	}
	out := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(registryDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var record map[string]any
		if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
			// Half-written — possibly this very session mid-rewrite.
			continue
		}
		sessionID, _ := record["sessionId"].(string)
		if sessionID == "" {
			continue
		}
		if pidValueAlive(record["pid"]) {
			out[sessionID] = true
		}
	}
	return out, true
}

// pidValueAlive adapts the package's pidAlive to a JSON field. ⚠️ An unreadable pid
// is NOT death: the package's pidAlive already treats EPERM as live.
func pidValueAlive(value any) bool {
	switch typed := value.(type) {
	case float64:
		return pidAlive(int(typed))
	case string:
		pid := 0
		for _, ch := range typed {
			if ch < '0' || ch > '9' {
				return true
			}
			pid = pid*10 + int(ch-'0')
		}
		return pidAlive(pid)
	default:
		return true
	}
}

// stringOf reads a string field, empty when absent.
func stringOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// parseRecordTime reads an RFC3339 `resolved_at`, zero when absent or unparseable.
func parseRecordTime(value any) time.Time {
	text := stringOf(value)
	if text == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return parsed
	}
	return time.Time{}
}

// LiveSessionIDsWithHeartbeats is `live_session_ids()`: the registry UNION the
// heartbeat store, as a set of session ids.
//
// It exists because the registry alone is not the fleet's live population. A
// session can be live in the heartbeat store while absent from the registry (the
// registry is written per pid and is deleted on exit, so a session that exited
// between the two reads appears in one and not the other), and `adopt-orphans.py`
// — the source of this join — unions both for exactly that reason.
//
// `known` false means the REGISTRY could not be read, never "none live". The
// heartbeat store's own failure is the caller's to detect: it holds the
// `Rows(ctx)` error, and passing a nil slice must not be read as "no heartbeats",
// so this function deliberately does not take that decision away from it.
func LiveSessionIDsWithHeartbeats(
	registryDir string,
	heartbeats []HeartbeatRow,
) (map[string]bool, bool) {
	live, known := LiveSessionIDs(registryDir)
	if !known {
		return nil, false
	}
	for _, row := range heartbeats {
		// The store computes `Live` itself (now - at inside the staleness window);
		// a row it marked dead is not evidence of a live session.
		if row.SessionID != "" && row.Live {
			live[row.SessionID] = true
		}
	}
	return live, true
}
