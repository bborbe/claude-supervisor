// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"sort"
	"strings"
)

var (
	// prodWord matches a standalone `prod` in a Skill's arguments.
	prodWord = regexp.MustCompile(`\bprod\b`)
	// tradingWriteNames matches an MCP tool name that acts on a live trading account.
	tradingWriteNames = regexp.MustCompile(`(update|trigger|create|close|replay)`)
	// publishToolNames matches an MCP tool name that sends, publishes or merges.
	publishToolNames = regexp.MustCompile(
		`(send|post|reply|publish|merge|push|delete|transition|addcomment|create(issue|page|comment))`)
)

// fileTools are the tool calls that name a file path.
var fileTools = map[string]bool{
	"Write": true, "Edit": true, "MultiEdit": true, "NotebookEdit": true, "Read": true,
}

// ClassifyTool returns the operator form for a non-Bash tool call, or "".
func ClassifyTool(tool string, input map[string]any) string {
	if fileTools[tool] {
		filePath := stringField(input, "file_path")
		if filePath == "" {
			filePath = stringField(input, "notebook_path")
		}
		if secretPathHits(filePath) {
			return "secret"
		}
		if tool != "Read" && settingsPattern.MatchString(filePath) {
			return "permission-grant"
		}
		if tool != "Read" && prodPath.MatchString(filePath) {
			return "prod"
		}
		return ""
	}
	if tool == "Skill" {
		name := stringField(input, "skill")
		args := stringField(input, "args")
		short := name
		if index := strings.LastIndex(name, ":"); index >= 0 {
			short = name[index+1:]
		}
		if (short == "nuke-deploy" || short == "make-buca") && prodWord.MatchString(args) {
			return "prod"
		}
		if short == "github-release" {
			return "publish"
		}
		return ""
	}
	if strings.HasPrefix(tool, "mcp__") {
		low := strings.ToLower(tool)
		if strings.Contains(low, "trading-prod") && tradingWriteNames.MatchString(low) {
			return "live-trade"
		}
		if publishToolNames.MatchString(low) {
			return "publish"
		}
		// The NAME says what a tool is for; the INPUT says what it touches — same forms as a
		// redirect. Keys are sorted so the result does not depend on map iteration order.
		keys := make([]string, 0, len(input))
		for key := range input {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value, ok := input[key].(string)
			if !ok {
				continue
			}
			if settingsPattern.MatchString(value) {
				return "permission-grant"
			}
			if secretPathHits(value) {
				return "secret"
			}
		}
	}
	return ""
}

// stringField returns a string field from a tool input, or "".
func stringField(input map[string]any, key string) string {
	if input == nil {
		return ""
	}
	value, _ := input[key].(string)
	return value
}
