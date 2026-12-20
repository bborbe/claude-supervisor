// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import "fmt"

// ManagerPrefix is the manager's own voice in an answer body.
const ManagerPrefix = "Manager answer, via supervisor:"

// PickAnsweringEnabled is the kill switch for automated pick answering.
const PickAnsweringEnabled = true

// AnswerArgv builds the `claude-wrapper attention-answer answer` argv for a verdict, or nil.
func AnswerArgv(verdict map[string]any, by string) []string {
	if by == "" {
		by = DefaultAnsweredBy
	}
	if v, _ := verdict["verdict"].(string); v != Answerable {
		return nil
	}
	itemID, _ := verdict["item_id"].(string)
	base := []string{"claude-wrapper", "attention-answer", "answer", itemID, "--by", by}
	kind, _ := verdict["kind"].(string)
	recommended, _ := verdict["recommended"].(string)
	switch kind {
	case "permission":
		return append(base, "--decision", "allow")
	case "question":
		if recommended != "" && PickAnsweringEnabled {
			return append(base, "--decision", "deny", "--answer-text", fmt.Sprintf("%s %s", ManagerPrefix, recommended), "--answerer", "manager")
		}
	case "approve":
		if recommended != "" && PickAnsweringEnabled {
			return append(base, "--answer-text", recommended, "--answerer", "manager")
		}
	case "pick":
		if recommended != "" && PickAnsweringEnabled {
			return append(base, "--answer-text", fmt.Sprintf("%s %s", ManagerPrefix, recommended), "--answerer", "manager")
		}
	}
	return nil
}

// LedgerStateForExit maps the answer arm's exit code to the ledger state and delivery.
func LedgerStateForExit(rc int) (string, string) {
	switch rc {
	case 0:
		return "answered", "delivered"
	case 3:
		return "answered", "unconfirmed"
	default:
		return "failed", ""
	}
}

func runesLen(value string) int {
	return len([]rune(value))
}
