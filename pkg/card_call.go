// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "regexp"

// A permission card's payload is the hook's `redact("<Tool>: <detail>")`
// (`~/.claude/hooks/attention-log.py`, `open_item`); attention-controller's
// `pkg/attnlog/redact.go` mirrors the same two patterns. The store stamps a
// card with its gate only when the answer route carries one, so a card can
// reach delivery with no `request_id` at all. Its displayed call is then the
// only per-request identity it has: the park's own call is rendered through the
// same redaction and the two are compared exactly.
//
// ⚠️ A private copy of the hook's patterns, kept deliberately: the payload the
// store holds was rendered by the hook, so a comparison against a different
// rendering would refuse every card whose command carries a credential.
var (
	// cardSecretPattern is the hook's `_SECRET`: `name: value` and `name=value`
	// header-shaped credentials.
	cardSecretPattern = regexp.MustCompile(
		`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[-_]?key` +
			`|access[-_]?token|refresh[-_]?token|bearer|password|passwd|secret|private[-_]?key` +
			`|client[-_]?secret)\b\s*[:=]\s*(?:Bearer\s+|Basic\s+)?\S+`,
	)
	// cardBearerPattern is the hook's `_BEARER`: a bare token outside a header.
	cardBearerPattern = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

// redactCardText applies the hook's two redactions in its order, so a park's
// raw call renders the way its card does.
func redactCardText(text string) string {
	text = cardSecretPattern.ReplaceAllString(text, "$1: [REDACTED]")
	return cardBearerPattern.ReplaceAllString(text, "Bearer [REDACTED]")
}

// cardDetailFields are the input fields the hook's `tool_detail()` renders into
// a card's `<Tool>: <detail>`, in the order it reads them: a non-empty
// `command`, then `description`, then `file_path`. An input carrying none of
// them renders a truncated JSON blob, which cannot be reproduced exactly here —
// such a card cannot prove which call it shows.
var cardDetailFields = []string{"command", "description", "file_path"}

// parkCallDetail returns the detail this park's permission card displays, or
// false when the park's input has no field the card renders.
func parkCallDetail(question Question) (string, bool) {
	for _, field := range cardDetailFields {
		value, ok := question.Input[field]
		if !ok {
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" {
			continue
		}
		return text, true
	}
	return "", false
}

// cardSettlesPermissionPark reports whether a card that names no gate was raised
// for this park.
//
// ⚠️ Exact equality on the whole payload, never a prefix: one producer runs
// many parks over its life and two of them can share a leading stanza, so a
// prefix match would accept the earlier card for the later park — the defect
// this closes. A payload the store truncated, or one whose detail cannot be
// reproduced, cannot prove which call it shows and is refused rather than
// settled on the session match alone.
func cardSettlesPermissionPark(item BoardItem, question Question) bool {
	detail, ok := parkCallDetail(question)
	if !ok {
		return false
	}
	return item.Payload == redactCardText(question.ToolName+": "+detail)
}
