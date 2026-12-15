// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"strings"
)

// ParseLivenessRows parses the `session-liveness.py --list --json` stdout into rows.
//
// The render prints a `rows=… registry_live=… degraded=…` header before the JSON body,
// so parsing starts at the first `[` rather than at the whole stdout.
func ParseLivenessRows(stdout string) ([]map[string]any, bool) {
	start := strings.Index(stdout, "[")
	if start < 0 {
		return nil, false
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(stdout[start:]), &rows); err != nil {
		return nil, false
	}
	if rows == nil {
		return nil, false
	}
	return rows, true
}

// SubjectLive answers whether the subject session is live: true live, false absent,
// nil unknown (the read failed).
//
// ⚠️ Unknown is not absent. A nil rows slice returns nil, and the caller refuses
// nothing on an unknown — turning a broken probe into "no session there" would let
// every card through on the day the probe breaks.
func SubjectLive(subject string, rows []map[string]any) *bool {
	wanted := strings.ToLower(strings.TrimSpace(subject))
	if wanted == "" {
		return nil
	}
	if rows == nil {
		return nil
	}
	for _, row := range rows {
		sid := strings.ToLower(stringField(row["sessionId"]))
		if sid == "" {
			sid = strings.ToLower(stringField(row["session_id"]))
		}
		if strings.HasPrefix(sid, wanted) {
			alive, _ := row["alive"].(bool)
			return &alive
		}
	}
	absent := false
	return &absent
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}
