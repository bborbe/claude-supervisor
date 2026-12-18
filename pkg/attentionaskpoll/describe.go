// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpoll

import (
	"os"
	"strings"
)

// osGetenv is the environment reader ConfigFromEnv uses; a variable so tests can stub it.
var osGetenv = os.Getenv

// describeOne renders one `answer` / `answers` entry, or nil when it carries no kind.
func describeOne(answer map[string]any) *string {
	kind, _ := answer["kind"].(string)
	if kind == "" {
		return nil
	}
	if values, ok := answer["values"].([]any); ok && len(values) > 0 {
		parts := make([]string, 0, len(values))
		for _, value := range values {
			parts = append(parts, pyStr(value))
		}
		out := kind + ": " + strings.Join(parts, ", ")
		return &out
	}
	if value := answer["value"]; truthy(value) {
		out := kind + ": " + pyStr(value)
		return &out
	}
	return &kind
}

// describeAnswer renders the stored answer, or nil when the item carries no answer content.
// `answers` (multi-question) is read first; `decision` is deliberately not read here.
func describeAnswer(item map[string]any) *string {
	if answers, ok := item["answers"].([]any); ok && len(answers) > 0 {
		rendered := make([]string, 0, len(answers))
		for _, entry := range answers {
			answer, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			described := describeOne(answer)
			if described == nil {
				continue
			}
			rendered = append(rendered, pyStr(answer["question"])+": "+*described)
		}
		if len(rendered) > 0 {
			out := strings.Join(rendered, "; ")
			return &out
		}
	}
	if answer, ok := item["answer"].(map[string]any); ok {
		return describeOne(answer)
	}
	return nil
}

// describeClient renders the store-recorded answering client, or "" when it recorded none.
func describeClient(item map[string]any) string {
	client, ok := item["answered_client"].(map[string]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, 2)
	if truthy(client["user_agent"]) {
		parts = append(parts, pyStr(client["user_agent"]))
	}
	if truthy(client["remote_addr"]) {
		parts = append(parts, "@ "+pyStr(client["remote_addr"]))
	}
	rendered := strings.Join(parts, " ")
	if truthy(client["forwarded_for"]) {
		forwarded := pyStr(client["forwarded_for"])
		if rendered != "" {
			rendered = rendered + " (forwarded_for: " + forwarded + ")"
		} else {
			rendered = "forwarded_for: " + forwarded
		}
	}
	return rendered
}

// describeTarget is the item's target, with the schema's fail-open reading of an empty one
// as `operator`.
func describeTarget(item map[string]any) string {
	raw, _ := item["target"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "operator"
	}
	return raw
}
