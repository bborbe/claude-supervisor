// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// Undriven-plan — ported from `scripts/undriven-plan.py`.
//
// The coverage step reports a box whose driving cell is `none`, with a proposal, and
// is read-only by design: "surface it, never decide it". No step decided it, so the
// operator had to visit every manager and ask what the next task should be
// (2026-11-13). Step 4d files the task and routes it by its door; this is that
// decision, so the routing has one derivation instead of one per manager.
//
// The door is the manager's judgment — this never classifies. It takes the label the
// manager wrote (with its reason) and turns it into a route:
//
//	two-way                 -> open        (below the soft cap of its spawn mode)
//	                        -> held-on-cap (at or above it — never carded)
//	one-way-self-contained  -> card        (the round's ONE approve card)
//	one-way-wide            -> talk-through (a `### Decision:` block and a card that
//	                                         asks for NO decision)
//	unsure                  -> treated as one-way-self-contained
//	proposal re-scope       -> operator-decision (never filed: it changes an SC)
//	manager_measurable      -> manager-ticks   (never filed: the manager measures the box
//	                                            with the row's one read-only `proof` and
//	                                            ticks it with the command and quoted result)
//	closing restatement     -> manager-ticks   (refused even on `proposal: create`: a box
//	                                            that only restates closing is the manager's
//	                                            own tick, never a filed task)
//
// Three invariants the routes encode:
//
//   - A wide-reach row's card carries no approve option.
//   - `open` requires `live < soft` on the row's mode axis.
//   - At most ONE file per goal per round, SC boxes before DoD boxes, page order
//     within each. Ranked, never bulk.
//   - `phase: todo` is the operator's inbox: only a row this step itself filed
//     (`planned_by: goal-plan-undriven`) AND labelled two-way may be approved by a
//     manager.
const (
	// UndrivenPlannedBy is the marker a row this step filed carries.
	UndrivenPlannedBy = "goal-plan-undriven"
	// UndrivenMaxFilesPerRound is the one-file-per-goal-per-round bound.
	UndrivenMaxFilesPerRound = 1
)

// undrivenFileProposals are the proposals that file a task.
var undrivenFileProposals = map[string]bool{"create": true, "split": true, "diagnosis-task": true}

// undrivenDoors are the four door labels a manager may write.
var undrivenDoors = map[string]bool{
	"two-way": true, "one-way-self-contained": true, "one-way-wide": true, "unsure": true,
}

// UndrivenClosingRestatements are the box phrases that restate closing itself — ticking
// or syncing another box or page is the manager's own read, never a filed task. A box
// matches when its whole normalized text equals a phrase — never a substring — so a box
// that merely mentions one of these phrases in passing is not refused. The most specific
// phrase comes first so the reason names it.
var UndrivenClosingRestatements = []string{
	"goal page synced (vault-cli goal complete)",
	"all success criteria checked",
	"goal page synced",
	"page synced",
}

// undrivenBoxLabel matches a leading box label such as "SC1:" or "DoD3:".
var undrivenBoxLabel = regexp.MustCompile(`^(sc|dod)\s*\d+\s*:\s*`)

// UndrivenTalkThroughOptions are the options a talk-through card carries.
var UndrivenTalkThroughOptions = []string{"talk-through scheduled", "not now"}

// UndrivenRow is one coverage row.
type UndrivenRow struct {
	Box         *string  `json:"box"`
	Kind        string   `json:"kind"`
	Order       *float64 `json:"order"`
	Driving     string   `json:"driving"`
	Proposal    string   `json:"proposal"`
	Door        string   `json:"door"`
	DoorReason  *string  `json:"door_reason"`
	DupOf       string   `json:"dup_of"`
	BlastRadius string   `json:"blast_radius"`
	Rollback    string   `json:"rollback"`
	// ManagerMeasurable marks a box the manager establishes with one read-only command or
	// vault read and ticks itself — the decision returns manager-ticks and never files it.
	ManagerMeasurable bool `json:"manager_measurable"`
	// Proof is the one read-only command or vault read the manager runs to establish the
	// box; it is the manager-ticks decision's reason. Required when ManagerMeasurable.
	Proof string `json:"proof"`
}

// UndrivenPending is one todo row already on disk.
type UndrivenPending struct {
	Task            *string `json:"task"`
	PlannedBy       string  `json:"planned_by"`
	Door            string  `json:"door"`
	Phase           string  `json:"phase"`
	OperatorFlagged bool    `json:"operator_flagged"`
}

// UndrivenCap is the spawn mode's headroom.
type UndrivenCap struct {
	Mode *string  `json:"mode"`
	Live *float64 `json:"live"`
	Soft *float64 `json:"soft"`
}

// UndrivenCardState is whether the round's waiting-approval card is still open.
type UndrivenCardState struct {
	Open bool `json:"open"`
}

// UndrivenPayload is the JSON stdin document.
type UndrivenPayload struct {
	CoverageRan *bool              `json:"coverage_ran"`
	GoalPhase   *string            `json:"goal_phase"`
	Rows        *[]UndrivenRow     `json:"rows"`
	Pending     *[]UndrivenPending `json:"pending"`
	Cap         *UndrivenCap       `json:"cap"`
	Card        *UndrivenCardState `json:"card"`
}

// UndrivenDecision is one `decisions[]` entry.
type UndrivenDecision struct {
	Box    string `json:"box"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// UndrivenFile is one `file[]` entry.
type UndrivenFile struct {
	Box           string `json:"box"`
	Door          string `json:"door"`
	DoorReason    string `json:"door_reason"`
	Route         string `json:"route"`
	PlannedBy     string `json:"planned_by"`
	DecisionBlock bool   `json:"decision_block"`
}

// UndrivenOpen is one `open[]` entry.
type UndrivenOpen struct {
	Task string `json:"task"`
	Mode string `json:"mode"`
}

// UndrivenCardItem is one approve-card item.
type UndrivenCardItem struct {
	Box         string `json:"box"`
	BlastRadius string `json:"blast_radius"`
	Rollback    string `json:"rollback"`
}

// UndrivenTalkItem is one talk-through-card item.
type UndrivenTalkItem struct {
	Box string `json:"box"`
}

// UndrivenCard is the `card` entry of the output.
type UndrivenCard struct {
	Kind    string      `json:"kind"`
	Items   interface{} `json:"items"`
	Options []string    `json:"options,omitempty"`
}

// UndrivenOutput is the JSON stdout document, in the Python's key order.
type UndrivenOutput struct {
	Decisions        []UndrivenDecision `json:"decisions"`
	File             []UndrivenFile     `json:"file"`
	Open             []UndrivenOpen     `json:"open"`
	ApproveByManager []string           `json:"approve_by_manager"`
	HeldOnCap        []string           `json:"held_on_cap"`
	Card             *UndrivenCard      `json:"card"`
}

// UndrivenError is a refused payload: the message the CLI prints and its exit code.
type UndrivenError struct {
	Message string
}

func (e UndrivenError) Error() string { return e.Message }

// undrivenBelowSoftCap reports whether the spawn mode has headroom.
func undrivenBelowSoftCap(cap UndrivenCap) bool {
	return *cap.Live < *cap.Soft
}

// undrivenNormalizedBox lowercases a box and drops backticks, repeated whitespace, a
// leading SC/DoD label and trailing punctuation, so a closing-restatement phrase matches
// the box's own wording whether or not the page quotes its command.
func undrivenNormalizedBox(box string) string {
	normalized := strings.ToLower(strings.ReplaceAll(box, "`", ""))
	normalized = strings.Join(strings.Fields(normalized), " ")
	normalized = undrivenBoxLabel.ReplaceAllString(normalized, "")
	return strings.TrimRight(normalized, ". ;")
}

// undrivenClosingRestatement returns the closing-restatement phrase the box restates, or
// "" when the box is not one. The whole normalized box must equal a phrase — never a
// substring — so a box that only mentions the phrase in passing is not refused.
func undrivenClosingRestatement(box string) string {
	normalized := undrivenNormalizedBox(box)
	for _, phrase := range UndrivenClosingRestatements {
		if normalized == phrase {
			return phrase
		}
	}
	return ""
}

// undrivenRouteFor maps a door to its route.
func undrivenRouteFor(door, goalPhase string, cap UndrivenCap) string {
	switch door {
	case "two-way":
		if goalPhase != "execution" {
			return "card"
		}
		if undrivenBelowSoftCap(cap) {
			return "open"
		}
		return "held-on-cap"
	case "one-way-wide":
		return "talk-through"
	default:
		return "card"
	}
}

// UndrivenDecide applies the routes to one payload.
func UndrivenDecide(payload UndrivenPayload) (UndrivenOutput, error) {
	required := []struct {
		name    string
		present bool
	}{
		{"coverage_ran", payload.CoverageRan != nil},
		{"goal_phase", payload.GoalPhase != nil},
		{"rows", payload.Rows != nil},
		{"pending", payload.Pending != nil},
		{"cap", payload.Cap != nil},
		{"card", payload.Card != nil},
	}
	for _, key := range required {
		if !key.present {
			return UndrivenOutput{}, UndrivenError{Message: "missing key: " + key.name}
		}
	}
	cap := payload.Cap
	if cap.Mode == nil || cap.Live == nil || cap.Soft == nil {
		return UndrivenOutput{}, UndrivenError{Message: "cap needs mode, live, soft"}
	}

	out := UndrivenOutput{
		Decisions:        []UndrivenDecision{},
		File:             []UndrivenFile{},
		Open:             []UndrivenOpen{},
		ApproveByManager: []string{},
		HeldOnCap:        []string{},
	}
	cardOpen := payload.Card.Open

	// Pending rows: only this step's own two-way rows may be approved by a manager.
	for _, pending := range *payload.Pending {
		if pending.Phase != "todo" || pending.PlannedBy != UndrivenPlannedBy {
			continue
		}
		// An operator-flagged row is already approved: never write `approved_*` for it.
		if pending.OperatorFlagged {
			continue
		}
		if pending.Door != "two-way" || *payload.GoalPhase != "execution" {
			continue
		}
		if pending.Task == nil {
			return UndrivenOutput{}, UndrivenError{Message: "malformed payload entry: pending row names no task"}
		}
		if undrivenBelowSoftCap(*cap) {
			out.ApproveByManager = append(out.ApproveByManager, *pending.Task)
			out.Open = append(out.Open, UndrivenOpen{Task: *pending.Task, Mode: *cap.Mode})
		} else {
			out.HeldOnCap = append(out.HeldOnCap, *pending.Task)
		}
	}

	if !*payload.CoverageRan {
		return out, nil
	}

	var undriven []UndrivenRow
	for _, row := range *payload.Rows {
		if row.Driving == "none" {
			undriven = append(undriven, row)
		}
	}
	sort.SliceStable(undriven, func(i, j int) bool {
		left, right := undriven[i], undriven[j]
		if undrivenKindRank(left.Kind) != undrivenKindRank(right.Kind) {
			return undrivenKindRank(left.Kind) < undrivenKindRank(right.Kind)
		}
		return undrivenOrder(left.Order) < undrivenOrder(right.Order)
	})

	var cardItems []UndrivenCardItem
	var talkItems []UndrivenTalkItem
	for _, row := range undriven {
		if row.Box == nil {
			return UndrivenOutput{}, UndrivenError{Message: "malformed payload entry: row names no box"}
		}
		box := *row.Box
		// A manager-measurable box is the manager's own read-and-tick: never filed,
		// whatever the proposal asks, and its supplied proof is the reason.
		if row.ManagerMeasurable {
			proof := strings.TrimSpace(row.Proof)
			if proof == "" {
				out.Decisions = append(out.Decisions, UndrivenDecision{
					Box: box, Action: "skip", Reason: "proof-missing"})
				continue
			}
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "manager-ticks", Reason: proof})
			continue
		}
		// A box that restates closing is refused as manager-ticks even on proposal
		// create: a supplied proof is the command, and without one the read is the goal
		// page itself.
		if phrase := undrivenClosingRestatement(box); phrase != "" {
			reason := strings.TrimSpace(row.Proof)
			if reason == "" {
				reason = "closing restatement: " + phrase
			}
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "manager-ticks", Reason: reason})
			continue
		}
		if row.Proposal == "re-scope" {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "operator-decision", Reason: "re-scope changes an SC"})
			continue
		}
		if !undrivenFileProposals[row.Proposal] {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "skip", Reason: "proposal-unknown"})
			continue
		}
		if row.DupOf != "" {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "dedup-linked", Reason: row.DupOf})
			continue
		}
		if !undrivenDoors[row.Door] {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "skip", Reason: "door-unknown"})
			continue
		}
		doorReason := ""
		if row.DoorReason != nil {
			doorReason = strings.TrimSpace(*row.DoorReason)
		}
		if doorReason == "" {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "skip", Reason: "door-reason-missing"})
			continue
		}
		door := row.Door
		if door == "unsure" {
			door = "one-way-self-contained"
		}
		route := undrivenRouteFor(door, *payload.GoalPhase, *cap)
		if (route == "card" || route == "talk-through") &&
			(row.BlastRadius == "" || row.Rollback == "") {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "skip", Reason: "card-fields-missing"})
			continue
		}
		if len(out.File) >= UndrivenMaxFilesPerRound {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "next-round", Reason: "one file per goal per round"})
			continue
		}
		if route == "card" && cardOpen {
			out.Decisions = append(out.Decisions, UndrivenDecision{
				Box: box, Action: "card-pending", Reason: "the round's card is still open"})
			continue
		}
		out.File = append(out.File, UndrivenFile{
			Box: box, Door: door, DoorReason: doorReason, Route: route,
			PlannedBy: UndrivenPlannedBy, DecisionBlock: route == "talk-through",
		})
		out.Decisions = append(out.Decisions, UndrivenDecision{
			Box: box, Action: "file", Reason: route})
		if route == "card" {
			cardItems = append(cardItems, UndrivenCardItem{
				Box: box, BlastRadius: row.BlastRadius, Rollback: row.Rollback})
		} else if route == "talk-through" {
			talkItems = append(talkItems, UndrivenTalkItem{Box: box})
		}
	}

	if len(cardItems) > 0 {
		out.Card = &UndrivenCard{Kind: "approve", Items: cardItems}
	} else if len(talkItems) > 0 {
		out.Card = &UndrivenCard{
			Kind: "talk-through", Items: talkItems, Options: UndrivenTalkThroughOptions}
	}
	return out, nil
}

// undrivenKindRank sorts SC boxes before DoD boxes.
func undrivenKindRank(kind string) int {
	if kind == "sc" {
		return 0
	}
	return 1
}

// undrivenOrder is the row's page order, 0 when absent.
func undrivenOrder(order *float64) float64 {
	if order == nil {
		return 0
	}
	return *order
}

// RunUndrivenPlan is the `undriven-plan decide` CLI. It reads the payload from
// stdin and writes the decision to stdout. Exit 2 on malformed input — a planner
// that guesses on a bad payload files the wrong task.
func RunUndrivenPlan(args []string, stdin io.Reader, out, errOut io.Writer) int {
	if len(args) != 1 || args[0] != "decide" {
		fmt.Fprintln(errOut, "undriven-plan: usage: undriven-plan decide < payload.json")
		return 2
	}
	var payload UndrivenPayload
	decoder := json.NewDecoder(stdin)
	if err := decoder.Decode(&payload); err != nil {
		fmt.Fprintf(errOut, "undriven-plan: malformed payload entry: %v\n", err)
		return 2
	}
	result, err := UndrivenDecide(payload)
	if err != nil {
		fmt.Fprintf(errOut, "undriven-plan: %v\n", err)
		return 2
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", " ")
	if err := encoder.Encode(result); err != nil {
		return 2
	}
	return 0
}
