// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetcolours reads each session's live agent colour.
package fleetcolours

import (
	"encoding/json"
	"os"
	"strings"
)

// ProjectLabel is the short project label for a cwd.
//
// ⚠️ `/` and `Users` are dropped from the path before the last two segments are joined, so
// `/Users/bborbe/Documents/workspaces/x` reads `workspaces/x` rather than `workspaces/x`
// prefixed by the home dir — and `/Users/bborbe` alone collapses to `bborbe`.
func ProjectLabel(cwd string) string {
	if cwd == "" {
		return "—"
	}
	var parts []string
	for _, part := range strings.Split(cwd, "/") {
		if part == "" || part == "Users" {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "—"
}

// CountsOf counts rows by colour.
func CountsOf(rows []map[string]any) map[string]int {
	counts := map[string]int{}
	for _, row := range rows {
		if colour, ok := row["colour"].(string); ok {
			counts[colour]++
		}
	}
	return counts
}

// LastColour is the last agent-colour record in a transcript — the live colour.
//
// ⚠️ **Scan BACKWARDS and stop at the first line that parses with a colour.** That is
// exactly the line a forward pass would have kept last, and the forward loop cost 3.2 s of a
// fleet-board render over 45 live transcripts.
//
// ⚠️ **Match the quoted type VALUE, not `"type":"agent-color"`** — the latter assumes
// compact separators, so a serialization change upstream would silently report every session
// as `default`.
//
// A nil return means the transcript exists but carries no record: colour never set.
func LastColour(path string) *string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	text := string(raw)
	marker := `"agent-color"`
	end := len(text)
	for {
		at := strings.LastIndex(text[:end], marker)
		if at < 0 {
			return nil
		}
		start := strings.LastIndex(text[:at], "\n") + 1
		stop := strings.Index(text[at:], "\n")
		if stop < 0 {
			stop = len(text)
		} else {
			stop += at
		}
		var record map[string]any
		if json.Unmarshal([]byte(text[start:stop]), &record) == nil {
			if colour, ok := record["agentColor"].(string); ok && colour != "" {
				return &colour
			}
		}
		end = start
	}
}
