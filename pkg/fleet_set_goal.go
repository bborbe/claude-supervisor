// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// GoalSetter delivers one validated `/goal` condition to one session and returns
// the delivery error, if any.
//
// It is the seam the fleet goal verb delegates through, so both transports reuse
// set_goal's own arming path rather than re-implementing a stdin write or a pane
// send.
type GoalSetter interface {
	Run(ctx context.Context, agentID string, condition string) error
}

// FleetGoalDeps is everything a fleet goal arming needs.
type FleetGoalDeps struct {
	Registry SessionRegistry
	Roster   Roster
	Goals    GoalSetter
	// Inbox, when set, receives the `/goal` command for a busy session instead
	// of the session being skipped outright. Nil keeps every busy session `busy`.
	Inbox InboxEnqueuer
}

// FleetGoalRequest is the two input shapes. Exactly one of the two fields must be
// set: `Condition` arms every live session, `Sessions` arms each named session
// with its own condition.
type FleetGoalRequest struct {
	Condition string            `json:"condition,omitempty"`
	Sessions  map[string]string `json:"sessions,omitempty"`
}

// FleetGoalReport is the whole run: one result per session plus the same
// population diff the sibling fleet verbs report.
type FleetGoalReport struct {
	Results []FleetCommandResult `json:"results"`
	Missing []string             `json:"missing,omitempty"`
	Extra   []string             `json:"extra,omitempty"`
}

// RunFleetGoal arms one `/goal` condition in every live session, or in each named
// session with its own condition, and reports one outcome per session.
//
// Validation runs once for the whole request, before any session is touched: a
// fleet of twenty with one bad per-session condition delivers nothing rather than
// nineteen goals. A single session's delivery failure never aborts the run.
//
// There is no `reloaded` analogue here: a `/goal` leaves no marker the daemon can
// read, so `delivered` means the command reached the session — never that the
// session is now under that goal. The manual check is the child's `<synthetic>`
// transcript turn, or the `/goal` line in a tab's pane text.
func RunFleetGoal(
	ctx context.Context,
	deps FleetGoalDeps,
	request FleetGoalRequest,
) (FleetGoalReport, error) {
	shared, perSession, err := splitFleetGoalRequest(ctx, request)
	if err != nil {
		return FleetGoalReport{}, err
	}
	fleetDeps := ReloadFleetDeps{
		Registry: deps.Registry,
		Roster:   deps.Roster,
		Inbox:    deps.Inbox,
	}
	only := make([]string, 0, len(perSession))
	for sessionID := range perSession {
		only = append(only, sessionID)
	}
	sort.Strings(only)
	sessions, err := liveSessions(ctx, fleetDeps, only)
	if err != nil {
		return FleetGoalReport{}, err
	}
	report := FleetGoalReport{Results: make([]FleetCommandResult, 0, len(sessions))}
	seen := make(map[string]struct{}, len(sessions))
	for _, session := range sessions {
		// One delivery can block for the composer deadline, so a whole run can take
		// minutes: stop between sessions when the caller has gone away.
		select {
		case <-ctx.Done():
			return report, errors.Wrapf(ctx, ctx.Err(), "fleet goal cancelled")
		default:
		}
		condition := shared
		if perSession != nil {
			condition = perSession[session.Entry.SessionID]
		}
		seen[session.Entry.SessionID] = struct{}{}
		report.Results = append(
			report.Results,
			runFleetGoalOne(ctx, deps, fleetDeps, session, condition),
		)
	}
	// A key that is not in the live population still appears in the report, so a
	// typo'd id is visible rather than silently dropped.
	for _, sessionID := range only {
		if _, ok := seen[sessionID]; ok {
			continue
		}
		report.Results = append(report.Results, FleetCommandResult{
			SessionID: sessionID,
			Outcome:   FleetNoPane,
			Detail:    "not a live session",
		})
	}
	missing, extra, err := crossCheck(ctx, deps.Registry, deps.Roster)
	if err != nil {
		return report, err
	}
	report.Missing, report.Extra = missing, extra
	return report, nil
}

// splitFleetGoalRequest validates the request's shape once and returns either the
// shared condition (perSession nil) or the per-session map (shared empty), plus
// the scoping ids. Every condition is validated here, before any delivery.
func splitFleetGoalRequest(
	ctx context.Context,
	request FleetGoalRequest,
) (shared string, perSession map[string]string, err error) {
	hasShared := strings.TrimSpace(request.Condition) != ""
	hasMap := len(request.Sessions) > 0
	if hasShared == hasMap {
		return "", nil, errors.Wrapf(
			ctx,
			ErrFleetGoalShape,
			"supply exactly one of `condition` (arm every live session) or "+
				"`sessions` (one condition per named session)",
		)
	}
	if hasShared {
		if _, err := ValidateGoalCondition(ctx, request.Condition); err != nil {
			return "", nil, err
		}
		return request.Condition, nil, nil
	}
	ids := make([]string, 0, len(request.Sessions))
	for sessionID := range request.Sessions {
		ids = append(ids, sessionID)
	}
	sort.Strings(ids)
	for _, sessionID := range ids {
		if _, err := ValidateGoalCondition(ctx, request.Sessions[sessionID]); err != nil {
			return "", nil, errors.Wrapf(ctx, err, "condition for session %s is invalid", sessionID)
		}
	}
	return "", request.Sessions, nil
}

// runFleetGoalOne arms one session, or records why it did not.
func runFleetGoalOne(
	ctx context.Context,
	deps FleetGoalDeps,
	fleetDeps ReloadFleetDeps,
	session fleetSession,
	condition string,
) FleetCommandResult {
	result := FleetCommandResult{SessionID: session.Entry.SessionID}
	if session.Skip == skipBusy {
		result.Outcome = FleetBusy
		result.ItemID, result.Detail = queueBusy(ctx, fleetDeps, session, "/goal "+condition)
		if result.ItemID != "" {
			result.Outcome = FleetQueued
		}
		return result
	}
	if outcome, detail, skip := commandSkipOutcome(session); skip {
		result.Outcome, result.Detail = outcome, detail
		return result
	}
	if err := deps.Goals.Run(ctx, session.Entry.SessionID, condition); err != nil {
		result.Outcome = classifyFleetError(err)
		result.Detail = err.Error()
		return result
	}
	result.Outcome = FleetDelivered
	result.Detail = "goal armed; effect unobserved from the daemon"
	return result
}

// FleetSetGoalReport runs the fleet goal arming over this server's live sessions.
// Both the MCP tool and the REST route call it, so the two surfaces cannot drift.
func (s *RosterToolServer) FleetSetGoalReport(
	ctx context.Context,
	request FleetGoalRequest,
) (FleetGoalReport, error) {
	return RunFleetGoal(ctx, FleetGoalDeps{
		Registry: s.Registry,
		Roster:   s.Roster,
		Goals:    NewRosterGoalSetter(s),
		Inbox:    s.inboxEnqueuer(),
	}, request)
}

// rosterGoalSetter adapts (*RosterToolServer).setGoal to GoalSetter, so the fleet
// verb delegates through set_goal's own validation and transport path.
type rosterGoalSetter struct {
	Server *RosterToolServer
}

// NewRosterGoalSetter returns a GoalSetter over the given roster server.
func NewRosterGoalSetter(server *RosterToolServer) GoalSetter {
	return &rosterGoalSetter{Server: server}
}

// Run marshals the tool arguments and calls setGoal, discarding the JSON reply on
// success.
func (r *rosterGoalSetter) Run(ctx context.Context, agentID string, condition string) error {
	args, err := json.Marshal(map[string]string{"agent_id": agentID, "condition": condition})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal set_goal arguments failed")
	}
	_, err = r.Server.setGoal(ctx, args)
	return err
}

// fleetSetGoalToolDefinition is the MCP schema for the fleet goal verb.
func fleetSetGoalToolDefinition() any {
	return toolDef(ToolFleetSetGoal,
		"Arm a `/goal <condition>` in EVERY live local session — headless and tab — "+
			"in one call, or in each named session with its own condition. Supply "+
			"exactly one of `condition` (one condition for every live session) or "+
			"`sessions` (a session-id → condition map); both or neither is refused "+
			"before anything is delivered. Conditions are validated with set_goal's "+
			"rules — non-empty, no line break, at most 4000 characters — once for the "+
			"whole run. Outcomes: `delivered` / `refused` / `busy` / `queued` / "+
			"`no-pane` / `failed`. A busy headless child gets the command `queued` in "+
			"its inbox (the result's `item_id`); a busy tab is skipped as `busy`. "+
			"`delivered` means the command reached the session — a `/goal` leaves no "+
			"marker, so the effect is unobserved from the daemon and the check is the "+
			"child's `<synthetic>` transcript turn or the tab's pane text. A2A and "+
			"cluster workers are not in the population: this daemon holds neither "+
			"their stdin nor a pane.",
		map[string]any{
			"condition": stringProp(
				"the condition to arm in every live session, WITHOUT the `/goal ` prefix",
			),
			"sessions": map[string]any{
				"type": "object",
				"additionalProperties": map[string]any{
					"type":        "string",
					"description": "the condition for this session, without the `/goal ` prefix",
				},
				"description": "session id → condition; use instead of `condition`",
			},
		},
	)
}

// fleetSetGoal is the fleet goal MCP tool.
func (s *RosterToolServer) fleetSetGoal(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var request FleetGoalRequest
	if len(args) > 0 {
		if err := json.Unmarshal(args, &request); err != nil {
			return "", errors.Wrapf(ctx, err, "decode arguments failed")
		}
	}
	report, err := s.FleetSetGoalReport(ctx, request)
	if err != nil {
		return "", err
	}
	return marshalJSON(ctx, report)
}
