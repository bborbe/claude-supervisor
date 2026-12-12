// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	// payloadToolName matches a valid tool name in a card payload.
	payloadToolName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// Verdict is the classifier's answer for one parked call.
//
// Form is nil when the call takes no operator-only form, so the JSON renders `null` exactly as
// the Python does.
type Verdict struct {
	Tier   string  `json:"tier"`
	Form   *string `json:"form"`
	Reason string  `json:"reason"`
}

// newVerdict builds a Verdict, mapping an empty form to nil.
func newVerdict(tier, form, reason string) Verdict {
	verdict := Verdict{Tier: tier, Reason: reason}
	if form != "" {
		verdict.Form = &form
	}
	return verdict
}

// TierFor returns the tier verdict for one parked call.
func TierFor(tool string, input map[string]any, entries []AllowlistEntry, context Context) Verdict {
	if tool == "Bash" {
		cmd, ok := input["command"].(string)
		if !ok || strings.TrimSpace(cmd) == "" {
			return newVerdict("operator", "unverifiable", "no command text")
		}
		form, err := ClassifyBash(cmd, 0)
		if err != nil {
			return newVerdict("operator", "unverifiable", reasonOf(err))
		}
		if form != "" {
			return newVerdict("operator", form, "operator-only form: "+form)
		}
		if entry := MatchAllowlist(entries, tool, cmd, context); entry != nil {
			return newVerdict("allowlist", "", "allowlist entry `"+entry.Prefix+"`")
		}
		return newVerdict("manager", "", "no operator-only form in any segment")
	}
	if form := ClassifyTool(tool, input); form != "" {
		return newVerdict("operator", form, "operator-only form: "+form)
	}
	return newVerdict("manager", "", tool+": no operator-only form")
}

// ParsePayload returns the tool and input from an attention-card payload `Tool: text`.
func ParsePayload(payload string) (string, map[string]any) {
	index := strings.Index(payload, ":")
	if index < 0 {
		return "", nil
	}
	tool := strings.TrimSpace(payload[:index])
	rest := strings.TrimLeft(payload[index+1:], " ")
	if !payloadToolName.MatchString(tool) {
		return "", nil
	}
	switch tool {
	case "Bash":
		return tool, map[string]any{"command": rest}
	case "Edit", "Write", "Read", "MultiEdit", "NotebookEdit":
		firstLine := rest
		if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
			firstLine = rest[:newline]
		}
		return tool, map[string]any{"file_path": strings.TrimSpace(firstLine)}
	case "Skill":
		name := rest
		args := ""
		if space := strings.IndexByte(rest, ' '); space >= 0 {
			name = rest[:space]
			args = rest[space+1:]
		}
		return tool, map[string]any{"skill": strings.TrimLeft(name, "/"), "args": args}
	}
	return tool, map[string]any{"raw": rest}
}

// TierForPayload classifies a card payload. capped says the caller's copy was cut at the store's
// cap.
//
// ⚠️ The cap belongs to the store: a payload READ BACK from the store at that length may be
// missing its tail, and the tail could carry the `git push --force`. It must NOT be applied to a
// payload the caller holds in full; capped=false is that caller's claim, and only a caller
// holding the full text may make it. The default stays fail-closed.
func TierForPayload(payload string, entries []AllowlistEntry, capped bool) Verdict {
	if capped && utf8.RuneCountInString(payload) >= PayloadCap {
		return newVerdict("operator", "unverifiable", "payload truncated at the store cap")
	}
	tool, input := ParsePayload(payload)
	if tool == "" {
		return newVerdict("operator", "unverifiable", "payload names no tool")
	}
	return TierFor(tool, input, entries, Context{})
}
