// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"fmt"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// CommandCap is the longest command shown in full; anything longer is not judgeable.
const CommandCap = 2000

// unattendedTools are the tools a manager may settle. Every `mcp__*`, `WebFetch`, `Agent`
// and the like is the operator's, because the tier classifier cannot read what an MCP call
// reaches.
var unattendedTools = map[string]bool{
	"Bash": true, "Write": true, "Edit": true, "MultiEdit": true, "Read": true, "NotebookRead": true,
}

// PermissionInput is everything checks 7–11 read. The ownership checks (4–6) arrive already
// decided: a caller that has not established ownership must not call this.
type PermissionInput struct {
	// Item is the store card.
	Item map[string]any
	// Question is the wrapper's parked permission question.
	Question map[string]any
	// Cwd is the producing row's working directory.
	Cwd string
	// Entries is the manager allowlist the classifier reads.
	Entries []permissiontier.AllowlistEntry
	// TaskFiles are the vault pages stamping the producer as their claude_session_id.
	TaskFiles []string
	// Producer is the producing session id.
	Producer string
	// Why is the ownership verdict's reason, carried into the answerable line.
	Why string
	// MaxTier is the caller's ceiling.
	MaxTier string
	// Answering is the `--answer` re-check.
	Answering bool
	// Expect is the hash the caller handed back.
	Expect string
}

// DecidePermission runs the tool, tier, freshness, script-file and brief gates — checks 7–11
// of the Python's list — and returns the verdict dict in the Python's own shape.
//
// ⚠️ Every refusal is an ESCALATE (or a SKIP for the ceiling), never an allow: an answer
// this session cannot justify is the act the answerer exists never to take.
//
//nolint:funlen,gocognit // one gate-after-gate permission check
func DecidePermission(in PermissionInput) map[string]any {
	cwd := any(nil)
	if in.Cwd != "" {
		cwd = in.Cwd
	}
	out := map[string]any{
		"kind": "permission", "verdict": Skip, "why": "", "tier": nil, "form": nil,
		"tool": nil, "command": nil, "command_truncated": false, "file_path": nil,
		"session_id": in.Producer, "task_file": nil, "cwd": cwd, "expect": nil,
	}
	done := func(verdict, why string) map[string]any {
		out["verdict"], out["why"] = verdict, why
		return out
	}

	if kind, _ := in.Question["kind"].(string); kind != "permission" {
		if kind == "" {
			kind = "typeless"
		}
		return done(Escalate, fmt.Sprintf("wrapper park is a %s, not a permission", kind))
	}
	tool, _ := in.Question["tool_name"].(string)
	out["tool"] = tool
	if !unattendedTools[tool] {
		named := tool
		if named == "" {
			named = "unnamed"
		}
		return done(Escalate, fmt.Sprintf("tool not unattended-answerable: %s", named))
	}
	// The card's parsed input is read by the command-mismatch check below.
	cardTool, _ := permissiontier.ParsePayload(payloadOf(in.Item))
	if cardTool != tool {
		return done(Escalate, fmt.Sprintf("card names tool %s but the park is %s", cardTool, tool))
	}
	if stale := FreshnessRefusal(in.Item, in.Question); stale != "" {
		return done(Escalate, stale)
	}

	questionInput, _ := in.Question["input"].(map[string]any)
	text := commandText(in.Question)
	if runesLen(text) > CommandCap {
		out["command"] = truncateRunes(text, CommandCap)
		out["command_truncated"] = true
	} else {
		out["command"] = text
	}
	if raw, ok := questionInput["file_path"]; ok && truthy(raw) {
		out["file_path"] = fmt.Sprint(raw)
	}

	// The tier is read from BOTH the parked call and the card payload, the stricter winning:
	// the `expect` hash covers only the call, so a payload edit can raise the tier while the
	// hash still matches.
	full := permissiontier.TierFor(tool, questionInput, in.Entries, permissiontier.Context{})
	card := permissiontier.TierForPayload(payloadOf(in.Item), in.Entries, true)
	reading := Stricter(tierMap(full), tierMap(card))
	out["tier"], out["form"] = reading["tier"], reading["form"]
	if verdict, why := TierCeiling(reading, in.MaxTier); verdict != "" {
		return done(verdict, why)
	}
	if truncated, _ := out["command_truncated"].(bool); truncated {
		return done(Escalate, fmt.Sprintf("%s input truncated at %d chars — not judgeable in full", tool, CommandCap))
	}
	if outside := WriteTargetRefusal(tool, questionInput, in.Cwd); outside != "" {
		return done(Escalate, outside)
	}
	if tool == "Bash" && RunsScriptFile(text, in.Entries) {
		return done(Escalate, "Bash runs a script file — unseen code")
	}
	if in.TaskFiles == nil {
		return done(Escalate, "brief unreadable: vault pages could not be walked")
	}
	if len(in.TaskFiles) != 1 {
		return done(Escalate, fmt.Sprintf("brief unreadable: %d vault pages stamp %s", len(in.TaskFiles), truncateRunes(in.Producer, 8)))
	}
	out["task_file"] = in.TaskFiles[0]
	out["expect"] = QuestionHash(in.Question)
	if in.Answering && in.Expect != out["expect"] {
		return done(Skip, "expect mismatch: the parked call changed since it was judged")
	}
	// ⚠️ LAST gate, deliberately. Everything above joins on the producer and the tool NAME;
	// one producer runs many parks over its life, and a card carrying no `request_id` has
	// nothing else to join on. Without these two an answer for an EARLIER park releases THIS
	// one. Placed after the reason-bearing gates so a card that is also operator-tier,
	// truncated or a script still reports THAT reason; either way it is refused.
	cardRequestID := ""
	if raw, ok := in.Item["request_id"]; ok && truthy(raw) {
		cardRequestID = fmt.Sprint(raw)
	}
	parkRequestID := ""
	if raw, ok := in.Question["request_id"]; ok && raw != nil {
		parkRequestID = fmt.Sprint(raw)
	}
	if mismatch := RequestIDMismatch(cardRequestID, parkRequestID); mismatch != "" {
		return done(Escalate, mismatch)
	}
	cardToolParsed, cardInput := permissiontier.ParsePayload(payloadOf(in.Item))
	if mismatch := CommandMismatch(cardToolParsed, cardInput, questionInput, payloadOf(in.Item)); mismatch != "" {
		return done(Escalate, mismatch)
	}
	return done(Answerable, fmt.Sprintf("%s; %v", in.Why, reading["reason"]))
}

// payloadOf reads the card's payload as a string.
func payloadOf(item map[string]any) string {
	payload, _ := item["payload"].(string)
	return payload
}

// tierMap converts a classifier verdict into the reading the gates compare.
func tierMap(verdict permissiontier.Verdict) map[string]any {
	return map[string]any{"tier": verdict.Tier, "form": verdict.Form, "reason": verdict.Reason}
}

// commandText is the command shown in full, from the park's own input.
//
//nolint:nestif // one Python-parity type switch over the parked input
func commandText(question map[string]any) string {
	raw, present := question["input"]
	if !present || raw == nil {
		return ""
	}
	if tool, _ := question["tool_name"].(string); tool == "Bash" {
		if input, ok := raw.(map[string]any); ok {
			command, exists := input["command"]
			if !exists || command == nil {
				return ""
			}
			if text, ok := command.(string); ok {
				return text
			}
			return fmt.Sprint(command)
		}
	}
	return pythonDumps(raw)
}
