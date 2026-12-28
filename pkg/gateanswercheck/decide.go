// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"fmt"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// FreshnessSkewSeconds is how far a card may predate the park it would settle.
const FreshnessSkewSeconds = 5.0

// ApproveHash is the `--expect` hash for an approve card: id, key, target, payload and options.
func ApproveHash(item map[string]any) string {
	return sha256Hex(pythonDumps(map[string]any{
		"item_id":   item["item_id"],
		"dedup_key": item["dedup_key"],
		"target":    item["target"],
		"payload":   item["payload"],
		"options":   item["options"],
	}))
}

// FreshnessRefusal reports why the card cannot be tied to this park, or "".
func FreshnessRefusal(item, question map[string]any) string {
	created, createdOK := ParseTS(item["created_at"])
	requested, requestedOK := ParseTS(question["requested_at"])
	if !createdOK || !requestedOK {
		return "freshness unverifiable: card created_at or park requested_at missing"
	}
	if requested.Sub(created).Seconds() > FreshnessSkewSeconds {
		return "card predates the park it would settle — an answer for an earlier gate"
	}
	return ""
}

// QuestionOption is one option of an AskUserQuestion park.
type QuestionOption struct {
	// Label is the option's display label.
	Label string
	// Recommended is true when the option carries the recommended flag.
	Recommended bool
}

// QuestionOptions reads the first question's options from an AskUserQuestion park.
func QuestionOptions(question map[string]any) []QuestionOption {
	input, _ := question["input"].(map[string]any)
	qs, _ := input["questions"].([]any)
	if len(qs) == 0 {
		return nil
	}
	first, _ := qs[0].(map[string]any)
	opts, _ := first["options"].([]any)
	out := make([]QuestionOption, 0, len(opts))
	for _, option := range opts {
		asMap, ok := option.(map[string]any)
		if !ok {
			continue
		}
		label, _ := asMap["label"].(string)
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		recommended, _ := asMap["recommended"].(bool)
		out = append(out, QuestionOption{Label: label, Recommended: recommended})
	}
	return out
}

// DecideQuestion judges an AskUserQuestion park under the pick rules.
func DecideQuestion(question, item map[string]any, out map[string]any, ownWhy string, taskFiles []string, producer string) map[string]any {
	done := func(verdict, why string) map[string]any {
		out["verdict"], out["why"] = verdict, why
		return out
	}
	input, _ := question["input"].(map[string]any)
	qs, _ := input["questions"].([]any)
	if len(qs) != 1 {
		return done(Escalate, fmt.Sprintf("question park holds %d questions — exactly one is answerable", len(qs)))
	}
	first, ok := qs[0].(map[string]any)
	if !ok {
		return done(Escalate, "question park holds 1 questions — exactly one is answerable")
	}
	if truthy(first["multiSelect"]) {
		return done(Escalate, "multi-select question — no single answer")
	}
	pairs := QuestionOptions(question)
	labels := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		labels = append(labels, pair.Label)
	}
	out["options"] = labels
	questionText, _ := first["question"].(string)
	payload := truncateRunes(questionText, PickTextCap)
	out["payload"] = payload
	itemPayload, _ := item["payload"].(string)
	contextText := truncateRunes(itemPayload, PickTextCap)
	out["context"] = contextText
	var flagged []string
	for _, pair := range pairs {
		if pair.Recommended {
			flagged = append(flagged, pair.Label)
		}
	}
	if len(flagged) == 0 {
		for _, label := range labels {
			if strings.Contains(strings.ToLower(label), "(recommended") {
				flagged = append(flagged, label)
			}
		}
	}
	if len(flagged) != 1 {
		return done(Escalate, fmt.Sprintf("question carries %d recommended options", len(flagged)))
	}
	out["recommended"] = flagged[0]
	if hit := pickDenyRefusal([]string{payload, contextText}, labels); hit != "" {
		return done(Escalate, "question "+hit)
	}
	if taskFiles == nil {
		return done(Escalate, "brief unreadable: vault pages could not be walked")
	}
	if len(taskFiles) != 1 {
		return done(Escalate, fmt.Sprintf("brief unreadable: %d vault pages stamp %s", len(taskFiles), truncateRunes(producer, 8)))
	}
	out["task_file"] = taskFiles[0]
	return done(Answerable, ownWhy+"; one recommended option, no operator-only class")
}

// DecideInput is every input one verdict reads. A nil map/slice means unreadable, not empty.
type DecideInput struct {
	// ItemID is the store item id.
	ItemID string
	// Item is the store card; nil when unreadable, empty when absent.
	Item map[string]any
	// SelfID is this manager's session id.
	SelfID string
	// Ledger is the spawn ledger.
	Ledger pkg.SpawnLedger
	// Claims maps a producer to the session that adopted it.
	Claims map[string]string
	// Holds maps a held session to true.
	Holds map[string]bool
	// Sessions is the wrapper's session list.
	Sessions []map[string]any
	// TaskFiles are the vault pages stamping the producer.
	TaskFiles []string
	// GoalTitles are the goals this manager owns.
	GoalTitles []string
	// TopicTitles are the topics this manager owns.
	TopicTitles []string
	// IsFleetManager is true when this manager is the fleet manager.
	IsFleetManager bool
	// Allowlist is the manager allowlist the classifier reads.
	Allowlist []permissiontier.AllowlistEntry
	// Live maps a session id to liveness.
	Live map[string]bool
	// Seen is this manager's dedup ledger.
	Seen map[string]Entry
	// SeenUnreadable is true when the dedup ledger could not be read.
	SeenUnreadable bool
	// Answering is the `--answer` re-check.
	Answering bool
	// Expect is the hash the caller handed back.
	Expect string
	// MaxTier is the caller's ceiling.
	MaxTier string
	// RoleHuman is true when the producer's ledger entry says `role: human`.
	RoleHuman bool
	// SpawnEdge is the spawn-edge probe; nil fails closed.
	SpawnEdge SpawnEdge
	// ScopeAdmission decides whether the producer falls in this manager's subject.
	ScopeAdmission func(producer, target string) (bool, string)
	// ParkByRequestID resolves the wrapper's own record for the gate a card is
	// BOUND to (`item["request_id"]`), when that gate is not the session's
	// current question. A worker can hold more than one pending permission
	// request (its own park plus a helper's), and the session list reports only
	// the one registered LAST — so the park the card belongs to is not always
	// `row["question"]`. nil falls back to the current question.
	ParkByRequestID func(producer, requestID string) *BoundPark
}

// BoundPark is the wrapper's record for one pending request id.
type BoundPark struct {
	// Question is the parked question, nil when the request is unknown.
	Question map[string]any
	// Answered is true when the park was already settled.
	Answered bool
}

// Decide returns one verdict dict in the Python's shape.
//
//nolint:funlen,gocognit,gocyclo,maintidx,nestif // one verdict dispatch over approve, pick, question and permission arms
func Decide(in DecideInput) map[string]any {
	out := map[string]any{
		"item_id": in.ItemID, "kind": nil, "verdict": Skip, "why": "", "tier": nil,
		"form": nil, "tool": nil, "command": nil, "command_truncated": false,
		"file_path": nil, "session_id": nil, "task_file": nil, "cwd": nil,
		"expect": nil, "recommended": nil, "options": nil, "payload": nil,
		"context": nil, "target": nil,
	}
	done := func(verdict, why string) map[string]any {
		out["verdict"], out["why"] = verdict, why
		return out
	}
	maxTier := in.MaxTier
	if maxTier == "" {
		maxTier = "operator"
	}
	entry, hasEntry := in.Seen[in.ItemID]
	if in.SeenUnreadable {
		hasEntry = true
		entry = Entry{State: "ledger-unreadable", Verdict: "unknown"}
	}
	if in.Answering {
		if !hasEntry || (entry.State != "checked" && entry.State != "failed") || entry.Verdict != Answerable {
			state := "no entry"
			if hasEntry && entry.State != "" {
				state = entry.State
			}
			return done(Skip, fmt.Sprintf("not checked answerable by this manager first (ledger: %s)", state))
		}
	} else if hasEntry {
		return done(Skip, fmt.Sprintf("already handled by this manager (%s %s)", entry.State, entry.Verdict))
	}
	if in.Item == nil {
		return done(Skip, "store unreadable")
	}
	if len(in.Item) == 0 {
		return done(Skip, "not a store item")
	}
	if state, _ := in.Item["state"].(string); state != "open" {
		named := state
		if named == "" {
			named = "no state"
		}
		return done(Skip, fmt.Sprintf("card not open (%s)", named))
	}
	mech, _ := in.Item["answer_mechanism"].(string)
	switch mech {
	case "message":
		class, _ := in.Item["interrupt_class"].(string)
		if class == "approve" {
			if !PickAnsweringEnabled {
				return done(Skip, PickDisabledWhy)
			}
			if !IsApproveCard(in.Item) {
				return done(Escalate, fmt.Sprintf("approve card without a %s key — not this path's", ApproveKeyPrefix))
			}
			out["kind"] = "approve"
		} else {
			out["kind"] = "pick"
			if !PickAnsweringEnabled {
				return done(Skip, PickDisabledWhy)
			}
			if refusal := PickShapeRefusal(in.Item); refusal != "" {
				return done(Escalate, refusal)
			}
		}
	case "permission":
		out["kind"] = "permission"
	default:
		named := mech
		if named == "" {
			named = "no mechanism"
		}
		return done(Escalate, fmt.Sprintf("not a permission or pick card (%s)", named))
	}
	producer, _ := in.Item["producer_id"].(string)
	if producer != "" {
		out["session_id"] = producer
	}
	if producer == "" {
		return done(Escalate, "card names no producing session")
	}
	if in.RoleHuman {
		return done(Escalate, "role: human — the operator's own workspace, never a manager's")
	}
	if in.Holds == nil {
		return done(Escalate, "hold store unreadable")
	}
	if in.Holds[producer] {
		return done(Escalate, "session carries an operator hold")
	}
	own, why := DecideOwnership(OwnershipInput{
		SelfID: in.SelfID, Producer: producer, Holds: nil, Claims: in.Claims, SpawnEdge: in.SpawnEdge,
	})
	if !own && in.SelfID != "" && in.ScopeAdmission != nil {
		target, _ := in.Item["target"].(string)
		if admit, reason := in.ScopeAdmission(producer, target); admit {
			own, why = true, "in this manager's subject — "+reason
		} else {
			why = why + "; " + reason
		}
	}
	if !own {
		if in.Claims[producer] == in.SelfID && in.SelfID != "" {
			why = "adopted by this session (ownership claim)"
		} else {
			adopted := ""
			row, found := in.Ledger[producer]
			spawner := pkg.SpawnerOf(row)
			if producer != in.SelfID && in.SelfID != "" && in.Live != nil && in.Ledger != nil {
				if !found {
					adopted = fmt.Sprintf("adopted: no ledger row for producer %s", shortID(producer))
				} else if spawner != "" && !in.Live[spawner] {
					adopted = fmt.Sprintf("adopted: spawner %s not live", shortID(spawner))
				}
			}
			if adopted == "" {
				return done(Escalate, "not this session's worker: "+why)
			}
			why = adopted
		}
	}
	if out["kind"] == "approve" {
		expect := ApproveHash(in.Item)
		out["expect"] = expect
		if in.Answering && in.Expect != expect {
			return done(Skip, "expect mismatch: the card changed since it was judged")
		}
		result := DecideApprove(ApproveInput{
			Item: in.Item, GoalTitles: in.GoalTitles, TopicTitles: in.TopicTitles,
			IsFleetManager: in.IsFleetManager, Entries: in.Allowlist, TaskFiles: in.TaskFiles,
			Producer: producer, Why: why, MaxTier: maxTier,
		})
		return mergeVerdict(out, result)
	}
	if out["kind"] == "pick" {
		expect := PickHash(in.Item)
		out["expect"] = expect
		if in.Answering && in.Expect != expect {
			return done(Skip, "expect mismatch: the card changed since it was judged")
		}
		return mergeVerdict(out, DecidePick(in.Item, producer, why, in.TaskFiles))
	}
	if in.Sessions == nil {
		return done(Skip, "wrapper session list unreadable")
	}
	var row map[string]any
	for _, session := range in.Sessions {
		if id, _ := session["id"].(string); id == producer {
			row = session
			break
		}
	}
	if row == nil {
		return done(Skip, fmt.Sprintf("wrapper holds no session %s", shortID(producer)))
	}
	question, _ := row["question"].(map[string]any)
	// A card that names its own gate is judged against THAT park, not against
	// whatever park the session registered last. The freshness refusal exists to
	// stop an answer for an earlier gate settling a newer one; comparing the
	// card to the current question instead of the bound gate refused cards whose
	// own gate was still pending behind another park.
	cardRequestID, _ := in.Item["request_id"].(string)
	currentRequestID, _ := question["request_id"].(string)
	if cardRequestID != "" && cardRequestID != currentRequestID && in.ParkByRequestID != nil {
		if bound := in.ParkByRequestID(producer, cardRequestID); bound != nil && bound.Question != nil {
			if id, _ := bound.Question["request_id"].(string); id == cardRequestID {
				if bound.Answered {
					return done(Skip, fmt.Sprintf("gate %s already answered — nothing to answer", cardRequestID))
				}
				question = bound.Question
			}
		}
	}
	if question == nil {
		return done(Skip, fmt.Sprintf("wrapper holds no parked question for %s", shortID(producer)))
	}
	if reqID, _ := question["request_id"].(string); reqID == "" {
		return done(Skip, fmt.Sprintf("wrapper holds no parked question for %s", shortID(producer)))
	}
	if kind, _ := question["kind"].(string); kind == "question" {
		out["kind"] = "question"
		if !PickAnsweringEnabled {
			return done(Skip, PickDisabledWhy)
		}
		expect := QuestionHash(question)
		out["expect"] = expect
		if in.Answering && in.Expect != expect {
			return done(Skip, "expect mismatch: the parked call changed since it was judged")
		}
		return DecideQuestion(question, in.Item, out, why, in.TaskFiles, producer)
	} else if kind != "permission" {
		named := kind
		if named == "" {
			named = "typeless"
		}
		return done(Escalate, fmt.Sprintf("wrapper park is a %s, not a permission", named))
	}
	cwd, _ := row["cwd"].(string)
	if cwd == "" {
		out["cwd"] = nil
	} else {
		out["cwd"] = cwd
	}
	result := DecidePermission(PermissionInput{
		Item: in.Item, Question: question, Cwd: cwd, Entries: in.Allowlist,
		TaskFiles: in.TaskFiles, Producer: producer, Why: why, MaxTier: maxTier,
		Answering: in.Answering, Expect: in.Expect,
	})
	if cwd == "" {
		result["cwd"] = nil
	}
	return mergeVerdict(out, result)
}

// mergeVerdict copies the fields a branch helper set into the full verdict map.
func mergeVerdict(out, result map[string]any) map[string]any {
	for key, value := range result {
		if key == "item_id" && out["item_id"] != nil {
			continue
		}
		out[key] = value
	}
	return out
}

func shortID(id string) string {
	return truncateRunes(id, 8)
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
