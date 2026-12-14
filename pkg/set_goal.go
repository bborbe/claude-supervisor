// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

// MaxGoalConditionLength is the character cap a `/goal` condition is held to.
//
// The command itself accepts 4,000 characters, so a longer condition is
// truncated rather than refused — which would arm a goal whose tail nobody
// wrote, typically the last Success Criteria bullet. Refusing here keeps the
// armed condition the one the caller sent.
const MaxGoalConditionLength = 4000

// setGoalToolDefinition is the MCP schema for set_goal.
func setGoalToolDefinition() any {
	return toolDef(ToolSetGoal,
		"Arm a `/goal <condition>` in a local session this daemon holds, so the "+
			"session runs to its own completion condition instead of being driven "+
			"turn by turn. A HEADLESS worker receives `/goal <condition>` as a user "+
			"turn on its stdin; a TAB worker has it typed into its pane. The "+
			"condition is free text but is held to a shape: no line breaks (one "+
			"message is one command, and a second line would submit a second turn) "+
			"and at most 4000 characters. This is the arming counterpart to "+
			"`run_slash_command`, whose allowlist is exact-match by design and so "+
			"cannot carry a condition. It arms a goal; it never clears one.",
		map[string]any{
			"agent_id": stringProp("id of the local worker to arm"),
			"condition": stringProp(
				"the completion condition, WITHOUT the `/goal ` prefix — no line " +
					"breaks, at most 4000 characters",
			),
		},
		"agent_id", "condition")
}

// setGoal arms a goal condition in a local worker.
//
// It reuses the slash path's two transports rather than growing a third: the
// stdin arm and the pane arm both take the command as a string, so what differs
// is only how the command is built and validated. That keeps one definition of
// "reaches a headless child" and one of "reaches a tab pane".
//
// The condition is validated inline rather than behind a helper, matching
// runSlashCommand's own shape: the checks are three guards over the caller's
// argument, not a capability another call site could ever want.
//
// The line-break refusal is the load-bearing one: one submitted message is one
// command (measured 2026-10-22 — a `/goal` carrying the work command behind it
// parsed as a single goal, the command never ran, and the pane read `Goal
// achieved` with no work done), so a second line would either fold into the
// condition or submit a turn the caller never asked for.
func (s *RosterToolServer) setGoal(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var body struct {
		AgentID   string `json:"agent_id"`
		Condition string `json:"condition"`
	}
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	condition, err := ValidateGoalCondition(ctx, body.Condition)
	if err != nil {
		return "", err
	}
	command := "/goal " + condition
	if handled, response, err := s.runSlashCommandOnStdin(ctx, body.AgentID, command); handled {
		return response, err
	}
	if handled, response, err := s.runSlashCommandInPane(ctx, body.AgentID, command); handled {
		return response, err
	}
	return "", errors.Errorf(
		ctx,
		"agent %s is not a local tab or headless worker of this daemon — set_goal "+
			"reaches only those; an A2A or cluster worker has no stdin or pane here",
		body.AgentID,
	)
}

// ValidateGoalCondition trims and validates one `/goal` condition, returning the
// trimmed text.
//
// Exported because the fleet verb arms the same condition in many sessions: it
// has to refuse with these three messages rather than growing a second copy of
// them, and one invalid condition must refuse the whole run before anything is
// delivered.
func ValidateGoalCondition(ctx context.Context, raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n") {
		return "", errors.Errorf(
			ctx,
			"condition contains a line break — one message is one command, and a "+
				"second line would submit a second turn",
		)
	}
	condition := strings.TrimSpace(raw)
	if condition == "" {
		return "", errors.Errorf(ctx, "condition is required")
	}
	if length := utf8.RuneCountInString(condition); length > MaxGoalConditionLength {
		return "", errors.Errorf(
			ctx,
			"condition is %d characters, over the %d-character cap — a longer one is "+
				"truncated by the command, which would arm a condition nobody wrote",
			length,
			MaxGoalConditionLength,
		)
	}
	return condition, nil
}
