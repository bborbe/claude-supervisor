// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
// headless (`sdk-cli`), and not provably mid-turn. `now` is the unix time in
// seconds (injected so the age test is deterministic).
//
// A non-`idle` record past IdleFloorSeconds IS a candidate — the stale-status
// reading is decided by the guard, not here; the age test keeps a genuinely
// mid-turn worker out of the candidate set.
func CandidateSessionIDs(sessionsDir string, now float64) []string {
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
	hits, _ := filepath.Glob(filepath.Join(projectsDir, "*", globEscape(sessionID)+".jsonl"))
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
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	// Python's json.load rejects trailing data after the value; so do we.
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, false
	}
	rec, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	return rec, true
}

// globEscape is Python's `glob.escape`: each `*`, `?` and `[` is wrapped once,
// so a session id containing them matches itself literally, never as a pattern.
func globEscape(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '*':
			b.WriteString("[*]")
		case '?':
			b.WriteString("[?]")
		case '[':
			b.WriteString("[[]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
