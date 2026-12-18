// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"sort"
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

// ListPayload builds the `session-liveness.py --list --json` payload from the identity
// registry and the endpoint's live rows.
//
// ⚠️ A session the endpoint holds no `live: true` row for is DEGRADED, not omitted — an
// omitted session reads to a caller as "no such session". ⚠️ Endpoint-only rows (no
// registry entry) are listed too.
func ListPayload(identity map[string]map[string]any, liveRows []map[string]any) ([]map[string]any, int, int) {
	liveByID := map[string]map[string]any{}
	for _, row := range liveRows {
		if sid, ok := row["session_id"].(string); ok && sid != "" {
			liveByID[sid] = row
		}
	}

	payload := make([]map[string]any, 0)
	registryLive := 0
	ids := make([]string, 0, len(identity))
	for sid := range identity {
		ids = append(ids, sid)
	}
	sort.Strings(ids)
	for _, sid := range ids {
		ident := identity[sid]
		if alive, ok := ident["alive"].(bool); ok && !alive {
			continue
		}
		registryLive++
		row, ok := liveByID[sid]
		if !ok {
			row = map[string]any{}
		}
		delete(liveByID, sid)
		source := stringField(row["source"])
		if source == "" {
			source = "none"
		}
		state := stringField(row["state"])
		if state == "" {
			state = "unstamped"
		}
		formerNames := ident["formerNames"]
		if formerNames == nil {
			formerNames = []any{}
		}
		payload = append(payload, map[string]any{
			"sessionId":   sid,
			"pid":         ident["pid"],
			"status":      defaultString(ident["status"], ""),
			"name":        defaultString(ident["name"], ""),
			"formerNames": formerNames,
			"cwd":         defaultString(ident["cwd"], ""),
			"nameSource":  defaultString(ident["nameSource"], ""),
			"alive":       true,
			"source":      source,
			"state":       state,
			"age_seconds": row["age_seconds"],
			"degraded":    !ok,
		})
	}

	remaining := make([]string, 0, len(liveByID))
	for sid := range liveByID {
		remaining = append(remaining, sid)
	}
	sort.Strings(remaining)
	for _, sid := range remaining {
		row := liveByID[sid]
		source := stringField(row["source"])
		if source == "" {
			source = "heartbeat"
		}
		state := stringField(row["state"])
		if state == "" {
			state = "live"
		}
		payload = append(payload, map[string]any{
			"sessionId":   sid,
			"pid":         nil,
			"status":      "",
			"name":        "",
			"formerNames": []any{},
			"cwd":         "",
			"nameSource":  "",
			"alive":       true,
			"source":      source,
			"state":       state,
			"age_seconds": row["age_seconds"],
			"degraded":    false,
		})
	}

	degraded := 0
	for _, rec := range payload {
		if d, _ := rec["degraded"].(bool); d {
			degraded++
		}
	}
	return payload, registryLive, degraded
}

func defaultString(v any, def string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return def
}
