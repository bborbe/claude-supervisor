// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RegistryRecord is one registry record claiming a session id, with the file
// it came from.
type RegistryRecord struct {
	// Path is the registry file the record was read from.
	Path string
	// Record is the parsed JSON object.
	Record map[string]any
}

// RegistryEntries returns every registry record claiming sessionID, in
// file-name order. Unreadable or malformed files are skipped.
func RegistryEntries(sessionsDir, sessionID string) []RegistryRecord {
	out := make([]RegistryRecord, 0)
	for _, path := range registryPaths(sessionsDir) {
		rec, ok := readRegistryRecord(path)
		if !ok {
			continue
		}
		if sid, ok := rec["sessionId"].(string); ok && sid == sessionID {
			out = append(out, RegistryRecord{Path: path, Record: rec})
		}
	}
	return out
}

// CandidateSessionIDs returns every registry sessionId this verb can act on:
// headless (`sdk-cli`), and not provably mid-turn.
//
// A non-`idle` record past IdleFloorSeconds IS a candidate — the stale-status
// reading is decided by the guard, not here; the age test keeps a genuinely
// mid-turn worker out of the candidate set.
func CandidateSessionIDs(sessionsDir string) []string {
	now := float64(time.Now().UnixNano()) / 1e9
	ids := make([]string, 0)
	seen := map[string]bool{}
	for _, path := range registryPaths(sessionsDir) {
		rec, ok := readRegistryRecord(path)
		if !ok {
			continue
		}
		sessionID, ok := rec["sessionId"].(string)
		if !ok || sessionID == "" {
			continue
		}
		if entrypoint, ok := rec["entrypoint"].(string); !ok || entrypoint != "sdk-cli" {
			continue
		}
		if status, _ := rec["status"].(string); status != "idle" {
			age, ok := IdleSeconds(rec, now)
			if !ok || age < IdleFloorSeconds {
				continue
			}
		}
		if seen[sessionID] {
			continue
		}
		seen[sessionID] = true
		ids = append(ids, sessionID)
	}
	return ids
}

// ResolveTranscript returns the transcript this session actually wrote, or ""
// when none exists: the cwd-derived path when present, else the first
// `<projects>/*/<sid>.jsonl` hit.
func ResolveTranscript(cwd, sessionID, projectsDir string) string {
	derived := TranscriptPath(cwd, sessionID, projectsDir)
	if info, err := os.Stat(derived); err == nil && !info.IsDir() {
		return derived
	}
	hits, _ := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
	if len(hits) == 0 {
		return ""
	}
	sort.Strings(hits)
	return hits[0]
}

// registryPaths is the sorted `*.json` listing of the sessions directory.
func registryPaths(sessionsDir string) []string {
	paths, _ := filepath.Glob(filepath.Join(sessionsDir, "*.json"))
	sort.Strings(paths)
	return paths
}

// readRegistryRecord parses one registry file; malformed files are skipped.
func readRegistryRecord(path string) (map[string]any, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	rec, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	return rec, true
}
