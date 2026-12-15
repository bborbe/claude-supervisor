// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// PayloadCap is the Python's `PAYLOAD_CAP`: the store truncates a card payload to 2000
// runes on ingest.
const PayloadCap = 2000

// payloadToolRE is the Python's `[A-Za-z_][\w-]*` full match on the tool name.
var payloadToolRE = regexp.MustCompile(`^[A-Za-z_][\w-]*$`)

// ParsePayload returns (tool, input) from an attention-card payload `Tool: text`, or
// ("", nil) when the payload names no tool.
func ParsePayload(payload string) (string, map[string]any) {
	if !strings.Contains(payload, ":") {
		return "", nil
	}
	tool, rest, _ := strings.Cut(payload, ":")
	tool = strings.TrimSpace(tool)
	rest = strings.TrimLeft(rest, " ")
	if !payloadToolRE.MatchString(tool) {
		return "", nil
	}
	switch tool {
	case "Bash":
		return tool, map[string]any{"command": rest}
	case "Edit", "Write", "Read", "MultiEdit", "NotebookEdit":
		first := rest
		if idx := strings.Index(first, "\n"); idx >= 0 {
			first = first[:idx]
		}
		return tool, map[string]any{"file_path": strings.TrimSpace(first)}
	case "Skill":
		name, args, _ := strings.Cut(rest, " ")
		return tool, map[string]any{"skill": strings.TrimLeft(name, "/"), "args": args}
	default:
		return tool, map[string]any{"raw": rest}
	}
}

// PayloadTruncatedAtCap reports whether the payload reached the store's 2000-rune cap.
//
// ⚠️ `capped` belongs to the store, not this function: `post` classifies the
// producer's OWN payload, which no store has touched, and must pass capped=false — a
// 2500-character ask was refused as truncated when nothing had truncated it.
func PayloadTruncatedAtCap(payload string, capped bool) bool {
	return capped && utf8.RuneCountInString(payload) >= PayloadCap
}
