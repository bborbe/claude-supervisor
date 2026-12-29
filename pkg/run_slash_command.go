// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

// allowedSlashCommands is every fixed slash command run_slash_command will
// deliver.
//
// Fixed in code, exact match, no arguments: the tool writes a real command into
// a live worker, so what it can run has to be reviewable as a diff rather than
// supplied at call time — the same property the macro table rests on.
var allowedSlashCommands = StringList{"/compact", "/reload-plugins"}

// allowedMCPReconnectPattern is the one argument-bearing command the allowlist
// admits: `/mcp reconnect <server>`.
//
// A pattern rather than one entry per server because the server set is
// configuration, not code: `tts`, `semantic-search`, `semantic-search-brogrammers`
// and the next one are named in an MCP config file, so an exact-match list would
// need a release before any of them could be reconnected. Every MCP server's
// LaunchAgent restarts it (`KeepAlive`), and one restart orphans every live
// session's connection at once, so the remedy has to be deliverable fleet-wide
// in a single call.
//
// The admitted argument is a bare name token — lowercase letters, digits and
// hyphens, starting with a letter or digit — and nothing else: no whitespace, no
// shell metacharacter, no second word. What reaches a pane is therefore always a
// reconnect of one name the harness itself resolves against the configured
// servers, and the line cannot carry a second command. `$` is RE2's end-of-text
// anchor, so a trailing newline does not match.
var allowedMCPReconnectPattern = regexp.MustCompile(`^/mcp reconnect [a-z0-9][a-z0-9-]*$`)

// allowedEffortPattern admits `/effort <level>` for exactly the levels the
// harness lists.
//
// The set is the harness's own: `/effort bogus` answers `Unknown option: bogus.
// Options: low, medium, high, xhigh, max, auto` (Claude Code 2.1.337, read
// 2026-12-08). It is closed here rather than left to the harness because that
// answer arrives with `is_error: false` — a level the harness does not know
// would otherwise report as delivered.
var allowedEffortPattern = regexp.MustCompile(`^/effort (low|medium|high|xhigh|max|auto)$`)

// allowedModelPattern admits `/model <name>` for one bare name token.
//
// A pattern rather than a list because the model set is the router's
// configuration, not code. The token covers a full id (`claude-haiku-5-5`), an
// alias (`opus`), the context suffix (`claude-fable-5-2[1m]`) and the router's
// own spellings (`provider,model`, `provider/model`), and nothing that could
// carry a second word or a second command: no whitespace, no control character,
// no shell metacharacter. `@` is left out on purpose: a tab worker receives the
// line as typed keystrokes, and `@` opens the file-mention typeahead, which can
// swallow the Enter that should submit it. Whether the name is a
// model is the harness's answer: it validates the name and says so in its
// reply.
//
// This delivers the command and nothing more. set_model, on the daemon's `/mcp`
// face, stays the tool that reads back which model served the next turn.
var allowedModelPattern = regexp.MustCompile(`^/model [A-Za-z0-9][A-Za-z0-9._:,/\[\]-]*$`)

// allowedColorPattern admits `/color <colour>` for exactly the harness colour
// set the spawn path already mirrors in
// `pkg/resolvelauncher/resolvelauncher.go` `validChips`: red, blue, green,
// yellow, purple, orange, pink, cyan and default. It is closed here for the
// same reason `/effort` is: the harness answers an unknown colour with a
// message, not a refusal, so an unlisted value would otherwise report as
// delivered. `default` resets the session to the default colour.
var allowedColorPattern = regexp.MustCompile(`^/color (red|blue|green|yellow|purple|orange|pink|cyan|default)$`)

// allowedRenamePattern admits `/rename <name>` for one non-empty printable name.
//
// A name is free text, so the pattern bounds what can be typed into a pane: it
// starts and ends with a non-space printable character and may carry internal
// spaces and punctuation. It refuses control characters (newlines included, so
// the line cannot hold a second command) and `@` (a tab worker receives the
// line as typed keystrokes, and `@` opens the file-mention typeahead, which can
// swallow the Enter that should submit it).
var allowedRenamePattern = regexp.MustCompile(`^/rename [^\x00-\x1f\x7f@\s](?:[^\x00-\x1f\x7f@]*[^\x00-\x1f\x7f@\s])?$`)

// isAllowedSlashCommand reports whether command may be written into a live
// worker. The single-session path and the fleet path both call it, so the two
// surfaces cannot drift.
func isAllowedSlashCommand(command string) bool {
	return allowedSlashCommands.Contains(command) ||
		allowedMCPReconnectPattern.MatchString(command) ||
		needsNamedSessionsSlashCommand(command)
}

// inboxOnlySlashCommands are the two steps of the compact macro that are not on the
// allowlist: with them attention-controller can queue an approved compaction in full.
// They stay off the fleet path, where no caller needs them.
var inboxOnlySlashCommands = StringList{"/vault-cli:prepare-compact", "/vault-cli:post-compact"}

// isAllowedInboxCommand reports whether the inbox may queue command.
func isAllowedInboxCommand(command string) bool {
	return isAllowedSlashCommand(command) ||
		inboxOnlySlashCommands.Contains(command) ||
		isAllowedGoalCommand(command)
}

// isAllowedGoalCommand reports whether command is a `/goal <condition>` line the
// goal path itself would accept.
//
// It is deliberately NOT folded into allowedSlashCommands: `/goal` carries free
// text, so admitting it there would let run_slash_command and fleet_slash_command
// arm a goal without set_goal's validation or the fleet goal verb's per-session
// report. The inbox is the one place that must accept the line, because a busy
// headless child's goal is written at its next turn boundary instead of now.
//
// The checks mirror ValidateGoalCondition: the prefix, a non-empty condition, no
// line break, and at most MaxGoalConditionLength runes.
func isAllowedGoalCommand(command string) bool {
	condition, ok := strings.CutPrefix(command, "/goal ")
	if !ok {
		return false
	}
	if strings.ContainsAny(condition, "\r\n") {
		return false
	}
	condition = strings.TrimSpace(condition)
	if condition == "" {
		return false
	}
	return utf8.RuneCountInString(condition) <= MaxGoalConditionLength
}

// needsNamedSessionsSlashCommand reports whether command changes a single
// session's own model, effort, name or colour.
//
// `/effort` and `/model` are singled out because a tab session saves the value
// as the default for every new session ("saved as your default for new
// sessions"), while a headless child applies it to itself only ("this session
// only"). A fleet run with no named sessions would therefore rewrite the
// operator's default once per idle tab. `/color` and `/rename` are per-session
// only, but applying one colour or one name to every live session is never a
// fleet-wide intent either. All four therefore need named sessions on the fleet
// path — see RunFleetCommand.
func needsNamedSessionsSlashCommand(command string) bool {
	return allowedEffortPattern.MatchString(command) ||
		allowedModelPattern.MatchString(command) ||
		allowedColorPattern.MatchString(command) ||
		allowedRenamePattern.MatchString(command)
}

// allowedSlashCommandSummary renders the allowlist for a refusal message, so a
// caller learns the pattern rather than a list now shorter than what is
// admitted.
func allowedSlashCommandSummary() string {
	return strings.Join(allowedSlashCommands, ", ") +
		", /mcp reconnect <server> where <server> matches ^[a-z0-9][a-z0-9-]*$" +
		", /effort <low|medium|high|xhigh|max|auto>" +
		", /model <name> where <name> matches ^[A-Za-z0-9][A-Za-z0-9._:,/\\[\\]-]*$" +
		", /color <red|blue|green|yellow|purple|orange|pink|cyan|default>" +
		", /rename <name> where <name> is non-empty, has no control characters or @, " +
		"and no leading or trailing space"
}

// slashCommandAllowlistDescription is the allowlist as the two MCP tool
// descriptions state it, kept in one place so they cannot drift.
const slashCommandAllowlistDescription = "`/compact`, `/reload-plugins`, " +
	"`/mcp reconnect <server>` where `<server>` matches `^[a-z0-9][a-z0-9-]*$`, " +
	"`/effort <level>` where `<level>` is one of `low`, `medium`, `high`, `xhigh`, " +
	"`max`, `auto`, `/model <name>` where `<name>` is one model id or alias " +
	"with no spaces, `/color <colour>` where `<colour>` is one of `red`, `blue`, " +
	"`green`, `yellow`, `purple`, `orange`, `pink`, `cyan`, `default`, and " +
	"`/rename <name>` where `<name>` is non-empty, printable, has no `@` and no " +
	"leading or trailing space. `/effort` and `/model` apply to a headless worker " +
	"for that session only; in a tab the harness also saves the value as the " +
	"default for new sessions. `/model` only delivers the command; which model " +
	"then served a turn is read back by `set_model` on the daemon's `/mcp` face, " +
	"not on this one."

// runSlashCommandToolDefinition is the MCP schema for run_slash_command.
func runSlashCommandToolDefinition() any {
	return toolDef(ToolRunSlashCommand,
		"Run one allowlisted slash command in a local worker, as a real command "+
			"rather than a message. A HEADLESS worker receives it as a user turn on "+
			"its stdin; a TAB worker has it typed into its pane. Allowlist: "+
			slashCommandAllowlistDescription+" Anything else is "+
			"refused with `not allowlisted`. A2A and cluster workers are refused: "+
			"this daemon holds neither their stdin nor a pane. Use it where "+
			"`send_agent_message` would only hand back a `SendMessage` name, which "+
			"delivers a peer message that runs no command.",
		map[string]any{
			"agent_id": stringProp("id of the local worker to run the command in"),
			"command": stringProp(
				"exactly `/compact`, `/reload-plugins`, `/mcp reconnect <server>`, " +
					"`/effort <level>`, `/model <name>`, `/color <colour>` or " +
					"`/rename <name>`",
			),
		},
		"agent_id", "command")
}

// runSlashCommand delivers one allowlisted slash command to a local worker.
//
// A headless worker is addressed through the supervisor, which holds its stdin:
// a slash command written as a user turn runs as the command (measured
// 2026-11-17 — `/reload-plugins` answers `Reloaded: …` from a `<synthetic>`
// turn, `/compact` emits `compact_boundary` with `trigger: manual`). That is the
// path send_agent_message lacks: for a headless worker it hands back a
// `SendMessage` name, and a peer message is not a user turn.
func (s *RosterToolServer) runSlashCommand(
	ctx context.Context,
	args json.RawMessage,
) (string, error) {
	var body struct {
		AgentID string `json:"agent_id"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &body); err != nil {
		return "", errors.Wrapf(ctx, err, "decode arguments failed")
	}
	if body.AgentID == "" {
		return "", errors.Errorf(ctx, "agent_id is required")
	}
	if !isAllowedSlashCommand(body.Command) {
		return "", errors.Wrapf(
			ctx,
			ErrSlashCommandNotAllowed,
			"command %q is not allowlisted (allowed: %s)",
			body.Command,
			allowedSlashCommandSummary(),
		)
	}
	if handled, response, err := s.runSlashCommandOnStdin(ctx, body.AgentID, body.Command); handled {
		return response, err
	}
	if handled, response, err := s.runSlashCommandInPane(ctx, body.AgentID, body.Command); handled {
		return response, err
	}
	return "", errors.Errorf(
		ctx,
		"agent %s is not a local tab or headless worker of this daemon — run_slash_command "+
			"reaches only those; an A2A or cluster worker has no stdin or pane here",
		body.AgentID,
	)
}

// runSlashCommandOnStdin writes the command as a user turn to a headless child
// the supervisor holds. It reports handled=false for an id the supervisor does
// not hold, so the pane arm can try; any other read failure is surfaced rather
// than falling through, because a pane send would then act on a guess.
func (s *RosterToolServer) runSlashCommandOnStdin(
	ctx context.Context,
	agentID string,
	command string,
) (bool, string, error) {
	if s.Supervisor == nil {
		return false, "", nil
	}
	if _, err := s.Supervisor.Get(ctx, agentID); err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return false, "", nil
		}
		return true, "", errors.Wrapf(ctx, err, "look up worker %s failed", agentID)
	}
	if s.Locks == nil {
		return true, "", errors.Errorf(ctx, "run_slash_command on a headless worker is not wired")
	}
	// TryAcquire, the same fail-fast set_agent_permission_mode uses: a running
	// sequence counts the child's turns, and a turn written into the middle of
	// it would be read as one of its steps.
	release, ok := s.Locks.TryAcquire(agentID)
	if !ok {
		return true, "", errors.Errorf(ctx, "session %q is running a sequence", agentID)
	}
	defer release()
	if err := s.Supervisor.Send(ctx, agentID, command); err != nil {
		return true, "", errors.Wrapf(
			ctx, err, "send %s to headless worker %s failed", command, agentID,
		)
	}
	response, err := marshalJSON(ctx, map[string]any{
		"agent_id": agentID,
		"command":  command,
		"sent":     true,
		"channel":  "stdin",
	})
	return true, response, err
}

// runSlashCommandInPane types the command into a local tab worker's pane.
//
// A local row with no pane is answered here rather than passed on: it is this
// daemon's own spawn, so "nothing to type into" is the true answer, and the
// generic refusal would misname it as a remote worker.
//
// The send is ready-gated by PaneIsReady, not ComposerReady: a tab worker idle for
// more than a moment always paints Claude Code's dim next-prompt suggestion after
// the `❯` glyph, which ComposerReady reads as typed content and refuses — exactly
// the population a fleet reload targets. PaneIsReady accepts the dim suggestion
// and still refuses text a person typed. SubmissionConfirmed is the same
// confirmation SendWhenReady used, so only the readiness rule changes.
func (s *RosterToolServer) runSlashCommandInPane(
	ctx context.Context,
	agentID string,
	command string,
) (bool, string, error) {
	if s.Tabs == nil {
		return false, "", nil
	}
	paneID, mode, sessionID, ok := s.resolvePane(ctx, agentID)
	if !ok {
		return false, "", nil
	}
	if paneID == "" {
		return true, "", errors.Errorf(
			ctx,
			"agent %s is a %s worker with no pane and no live child in this daemon — "+
				"there is nothing to run %s in",
			agentID,
			mode,
			command,
		)
	}
	if err := SendWhenReadyWith(
		ctx, s.Tabs, paneID, command, s.currentDateTime(), PaneIsReady, SubmissionConfirmedVisible,
	); err != nil {
		return true, "", err
	}
	// A `/model` send in a tab leaves the harness asking "Switch model?" — the
	// command is typed and submitted but the switch does not happen until the
	// dialog is answered. Every other allowlisted command lands on its own.
	if err := ConfirmModelSwitch(ctx, s.Tabs, paneID, command); err != nil {
		return true, "", err
	}
	response, err := marshalJSON(ctx, map[string]any{
		"agent_id":   agentID,
		"command":    command,
		"sent":       true,
		"channel":    "pane",
		"pane_id":    paneID,
		"session_id": sessionID,
	})
	return true, response, err
}

// resolvePane resolves agentID to a pane: the ledger row first, then the
// pid→pane join for a tab absent from the ledger. ok=false means this daemon
// does not own the agent at all (an A2A or cluster worker), which is the
// caller's cue to refuse it by name rather than answer a pane send.
func (s *RosterToolServer) resolvePane(
	ctx context.Context,
	agentID string,
) (paneID string, mode string, sessionID string, ok bool) {
	if row, found := s.localLedgerRow(ctx, agentID); found {
		return row.PaneID, row.Mode, row.SessionID, true
	}
	pid, found := s.pidForSession(ctx, agentID)
	if !found {
		return "", "", "", false
	}
	// A live pid with no ledger row is a tab this daemon did not spawn. Join it
	// to its pane; if the join misses, the empty pane is the honest answer and
	// runSlashCommandInPane reports "no pane and no live child".
	if s.PaneJoiner == nil {
		return "", "interactive", agentID, true
	}
	panes, err := s.PaneJoiner.PanesForPIDs(ctx, []int{pid})
	if err != nil {
		return "", "interactive", agentID, true
	}
	if pane, ok := panes[pid]; ok && pane != "" {
		return pane, "interactive", agentID, true
	}
	return "", "interactive", agentID, true
}

// pidForSession returns the live pid registered for a session id, if any.
func (s *RosterToolServer) pidForSession(
	ctx context.Context,
	sessionID string,
) (int, bool) {
	if s.Registry == nil {
		return 0, false
	}
	entries, err := s.Registry.Live(ctx)
	if err != nil {
		return 0, false
	}
	for _, entry := range entries {
		if entry.SessionID == sessionID {
			return entry.PID, true
		}
	}
	return 0, false
}

// localLedgerRow resolves an agent id to the ledger row of a worker this daemon
// spawned locally: any row carrying a pane, or a pane-less `interactive` /
// `headless` row.
//
// The agent id is matched against the roster's session id and against the row's
// own session id, so both the roster's agent id and a bare session id resolve.
// `cluster` and `a2a` rows carry no pane either but belong to a remote
// controller, so they never resolve here — claiming them would answer an A2A
// worker as unreachable before the A2A arm ever ran.
func (s *RosterToolServer) localLedgerRow(
	ctx context.Context,
	agentID string,
) (LedgerRow, bool) {
	if s.Roster == nil || s.Ledger == nil {
		return LedgerRow{}, false
	}
	sessionID := ""
	if rows, err := s.Roster.List(ctx); err != nil {
		// A roster that cannot be read must not read as "not a tab worker": the
		// caller would then be told the agent is unknown, which is a different
		// and false fact. Degrade loudly, as the roster itself does.
		log.Printf(
			"WARNING: the roster could not be read (%v) — resolving agent %q against the ledger only",
			err,
			agentID,
		)
	} else {
		for _, row := range rows {
			if row.AgentID == agentID {
				sessionID = row.SessionID
				break
			}
		}
	}
	ledgerRows, err := s.Ledger.Rows(ctx)
	if err != nil {
		return LedgerRow{}, false
	}
	for _, ledgerRow := range ledgerRows {
		if ledgerRow.SessionID != sessionID && ledgerRow.SessionID != agentID {
			continue
		}
		if ledgerRow.PaneID == "" &&
			ledgerRow.Mode != "interactive" && ledgerRow.Mode != "headless" {
			continue
		}
		return ledgerRow, true
	}
	return LedgerRow{}, false
}
