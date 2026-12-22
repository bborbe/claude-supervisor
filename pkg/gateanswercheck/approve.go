// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// ApproveKeyPrefix is the dedup-key prefix a routine approve-run card carries.
// `interrupt_class: approve` alone is self-report; the key is what proves the card came from
// `cmd/approve-run`.
const ApproveKeyPrefix = "command-approval:"

var (
	// approveFenceRe finds the payload's first fenced block — the command.
	approveFenceRe = regexp.MustCompile("(?s)```[a-zA-Z0-9_-]*\n(.*?)\n```")
	// approveCwdRe finds the `cwd: `...`` line, which is excluded from the command.
	approveCwdRe = regexp.MustCompile("(?m)^cwd: `([^`]+)`$")
)

// IsApproveCard reports whether a `message` card is a routine approve-run card.
func IsApproveCard(item map[string]any) bool {
	mechanism, _ := item["answer_mechanism"].(string)
	class, _ := item["interrupt_class"].(string)
	key, _ := item["dedup_key"].(string)
	return mechanism == "message" && class == "approve" && strings.HasPrefix(key, ApproveKeyPrefix)
}

// ApproveCommand extracts `(command, cwd, ok)` from an approve card's payload — the ONE
// extraction rule, mirroring attention-controller's `ParseApprovePayload`. `ok` is false when
// the payload carries no fenced block, which is a refusal: there is no command to tier.
func ApproveCommand(payload string) (string, string, bool) {
	match := approveFenceRe.FindStringSubmatch(payload)
	if match == nil {
		return "", "", false
	}
	command := strings.TrimSpace(match[1])
	if command == "" {
		return "", "", false
	}
	if found := approveCwdRe.FindStringSubmatch(payload); found != nil {
		return command, strings.TrimSpace(found[1]), true
	}
	return command, "", true
}

// ManagerSubjects is the goal-only subject set, kept for callers that pass no topics or fleet
// flag; use ManagerSubjectsFor for goal, topic and fleet subjects.
func ManagerSubjects(goalTitles []string) map[string]bool {
	return ManagerSubjectsFor(goalTitles, nil, false)
}

// ManagerSubjectsFor returns the kinded subjects a manager serves: goal, topic, or fleet.
func ManagerSubjectsFor(goalTitles, topicTitles []string, isFleetManager bool) map[string]bool {
	if isFleetManager {
		return map[string]bool{"fleet": true}
	}
	subjects := make(map[string]bool, len(goalTitles)+len(topicTitles))
	for _, title := range goalTitles {
		subjects["goal:"+title] = true
	}
	for _, title := range topicTitles {
		subjects["topic:"+title] = true
	}
	return subjects
}

// ApproveInput is everything the approve clauses read.
type ApproveInput struct {
	// Item is the store card.
	Item map[string]any
	// GoalTitles are the goals this manager owns.
	GoalTitles []string
	// TopicTitles are the topics this manager owns.
	TopicTitles []string
	// IsFleetManager is true when this manager is the fleet manager.
	IsFleetManager bool
	// Entries is the manager allowlist the classifier reads.
	Entries []permissiontier.AllowlistEntry
	// TaskFiles are the vault pages stamping the producer.
	TaskFiles []string
	// Producer is the producing session id.
	Producer string
	// Why is the ownership verdict's reason.
	Why string
	// MaxTier is the caller's ceiling.
	MaxTier string
}

// DecideApprove runs the approve widening's clauses 2–4 and returns the verdict dict. Clause
// 1 (the key) is enforced at the routing site, before ownership; ownership still gates every
// clause, so a manager only answers a card raised by a worker in its own subject.
//
//nolint:funlen // one clause-per-block approve gate
func DecideApprove(in ApproveInput) map[string]any {
	out := map[string]any{
		"kind": "approve", "verdict": Skip, "why": "", "target": nil, "tier": nil, "form": nil,
		"command": nil, "command_truncated": false, "cwd": nil, "recommended": nil,
		"options": nil, "payload": nil, "context": nil, "session_id": in.Producer, "task_file": nil,
	}
	done := func(verdict, why string) map[string]any {
		out["verdict"], out["why"] = verdict, why
		return out
	}

	// Risk class — a card whose stored `risk` reads `risk` is the operator's, whatever its
	// target (fleet, goal or topic). A manager arm must not answer a risk-class approve card.
	// Absent or lower values keep the clauses below deciding.
	if risk, _ := in.Item["risk"].(string); risk == "risk" {
		return done(Escalate, "risk-class card — left for the operator, whatever the target")
	}

	// Clause 2 — the target names this manager's OWN kinded subject.
	target, _ := in.Item["target"].(string)
	subjects := ManagerSubjectsFor(in.GoalTitles, in.TopicTitles, in.IsFleetManager)
	if len(subjects) == 0 || !subjects[target] {
		named := target
		if named == "" {
			named = "unset"
		}
		return done(Escalate, fmt.Sprintf("target %s is not this manager's subject", pyRepr(named)))
	}
	out["target"] = target

	// Clause 3 — the fenced command classifies manager or allowlist, fail closed.
	payload, _ := in.Item["payload"].(string)
	command, cwd, ok := ApproveCommand(payload)
	if !ok {
		return done(Escalate, "approve card carries no fenced command")
	}
	if runesLen(command) > CommandCap {
		out["command"] = truncateRunes(command, CommandCap)
		out["command_truncated"] = true
		return done(Escalate, fmt.Sprintf("command truncated at %d chars — not judgeable in full", CommandCap))
	}
	out["command"] = command
	if cwd != "" {
		out["cwd"] = cwd
	}
	reading := tierMap(permissiontier.TierFor("Bash", map[string]any{"command": command}, in.Entries, permissiontier.Context{}))
	tier, _ := reading["tier"].(string)
	if tier != "allowlist" && tier != "manager" {
		reason, _ := reading["reason"].(string)
		if reason == "" {
			reason = "unclassified"
		}
		return done(Escalate, fmt.Sprintf("operator tier: %s", reason))
	}
	if verdict, why := TierCeiling(reading, in.MaxTier); verdict != "" {
		return done(verdict, why)
	}
	if RunsScriptFile(command, in.Entries) {
		// The permission arm refuses this at its own step; the same command must not ride an
		// approve card instead, where its body is code no check here has read.
		return done(Escalate, "Bash runs a script file — unseen code")
	}
	out["tier"], out["form"] = tier, reading["form"]

	// Clause 4 — exactly one recommended option, and it is the one the answer will carry.
	choice := RecommendedOption(in.Item)
	if choice == "" {
		return done(Escalate, "no single recommended option")
	}
	out["recommended"] = choice
	out["options"] = OptionLabels(in.Item)
	out["payload"] = truncateRunes(payload, PickTextCap)
	context, _ := in.Item["context"].(string)
	out["context"] = truncateRunes(context, PickTextCap)

	if in.TaskFiles == nil {
		return done(Escalate, "brief unreadable: vault pages could not be walked")
	}
	if len(in.TaskFiles) != 1 {
		return done(Escalate, fmt.Sprintf("brief unreadable: %d vault pages stamp %s", len(in.TaskFiles), truncateRunes(in.Producer, 8)))
	}
	out["task_file"] = in.TaskFiles[0]
	return done(Answerable, fmt.Sprintf("%s; approve card, target matches, %s tier, one recommended option", in.Why, tier))
}

// pyRepr renders a string the way the Python's `%r` did.
func pyRepr(value string) string {
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + value + "'"
}
