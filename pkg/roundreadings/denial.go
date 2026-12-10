// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// DenialMarker is one readable denial declaration and the session it came from.
type DenialMarker struct {
	SessionID string
	Record    map[string]interface{}
}

// DenialMarkers returns every readable denial declaration, in id order.
//
// A classifier denial raises **no** `permission` gate — the attention event log has
// no `answer`/`decision` field and its only kinds are idle/question/permission — so
// nothing parks, no card exists and the feed reads `clear`. The worker therefore
// writes the fact down itself, `<sid>.denial.json`, and reading that file is the
// only durable way a manager can see the denial.
//
// **All** of them, not the first: a row carries every id the task ever ran under
// (`claude_session_id` plus each `metrics_sessions` id), so returning one and
// stopping would let a stale marker on the first id mask a live marker on a later
// one — a false `none` for a worker that is still blocked. Each entry carries its
// session id, because whether a denial still blocks is decided against *that*
// session's transcript.
func DenialMarkers(sessionIDs []string, attentionDir string) []DenialMarker {
	out := make([]DenialMarker, 0, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		body, err := os.ReadFile(filepath.Join(attentionDir, sessionID+".denial.json"))
		if err != nil {
			continue
		}
		var decoded interface{}
		if err := json.Unmarshal(body, &decoded); err != nil {
			continue
		}
		record, ok := decoded.(map[string]interface{})
		if !ok {
			continue
		}
		out = append(out, DenialMarker{SessionID: sessionID, Record: record})
	}
	return out
}

// MarkerTS returns a marker's own timestamp, falling back to its file mtime.
//
// The writer stamps `ts`, but a marker written by an older build or by hand may
// not carry it. Falling back to the mtime keeps the TTL and the ordering check
// meaningful instead of silently disabling both.
//
// ⚠️ A JSON `true` is not a timestamp. Python had to exclude `bool` explicitly
// because it is an `int` subclass; Go's decoder already separates them, and the
// explicit case below keeps that contract visible rather than incidental.
func MarkerTS(record map[string]interface{}, attentionDir, sessionID string) (float64, bool) {
	if _, isBool := record["ts"].(bool); !isBool {
		if ts, ok := asNumber(record["ts"]); ok {
			return ts, true
		}
	}
	info, err := os.Stat(filepath.Join(attentionDir, sessionID+".denial.json"))
	if err != nil {
		return 0, false
	}
	return float64(info.ModTime().UnixNano()) / 1e9, true
}
