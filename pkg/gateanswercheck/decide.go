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

// ManagerPrefix is the manager's own voice in an answer body.
const ManagerPrefix = "Manager answer, via supervisor:"

// FreshnessSkewSeconds is how far a card may predate the park it would settle.
const FreshnessSkewSeconds = 5.0

// PickAnsweringEnabled is the kill switch for automated pick answering.
const PickAnsweringEnabled = true

// AnswerableVerdict reports whether the verdict carries a tier.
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
	Label       string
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
	if multi, _ := first["multiSelect"].(bool); multi {
		return done(Escalate, "multi-select question — no single answer")
	}
	pairs := QuestionOptions(question)
	labels := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		labels = append(labels, pair.Label)
	}
	out["options"] = labels
	questionText, _ := first["question"].(string)
	out["payload"] = truncateRunes(questionText, PickTextCap)
	itemPayload, _ := item["payload"].(string)
	out["context"] = truncateRunes(itemPayload, PickTextCap)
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
	if hit := PickDenyRefusal([]string{questionText, itemPayload}, labels); hit != "" {
		return done(Escalate, "question "+hit)
	}
	if taskFiles == nil {
		return done(Escalate, "brief unreadable: vault pages could not be walked")
	}
	if len(taskFiles) != 1 {
		prefix := producer
		if len(prefix) > 8 {
			prefix = prefix[:8]
		}
		return done(Escalate, fmt.Sprintf("brief unreadable: %d vault pages stamp %s", len(taskFiles), prefix))
	}
	out["task_file"] = taskFiles[0]
	return done(Answerable, ownWhy+"; one recommended option, no operator-only class")
}

// DecideInput is every input one verdict reads. A nil map/slice means unreadable, not empty.
type DecideInput struct {
	ItemID         string
	Item           map[string]any
	SelfID         string
	Ledger         pkg.SpawnLedger
	Claims         map[string]string
	Holds          map[string]bool
	Sessions       []map[string]any
	TaskFiles      []string
	GoalTitles     []string
	TopicTitles    []string
	IsFleetManager bool
	Allowlist      []permissiontier.AllowlistEntry
	Live           map[string]bool
	Seen           map[string]Entry
	SeenUnreadable bool
	Answering      bool
	Expect         string
	MaxTier        string
	RoleHuman      bool
	SpawnEdge      SpawnEdge
}

// Decide returns one verdict dict in the Python's shape.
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
	tool, _ := question["tool_name"].(string)
	out["tool"] = tool
	if !UnattendedTools[tool] {
		named := tool
		if named == "" {
			named = "unnamed"
		}
		return done(Escalate, fmt.Sprintf("tool not unattended-answerable: %s", named))
	}
	cardTool, _ := permissiontier.ParsePayload(payloadOf(in.Item))
	if cardTool != tool {
		return done(Escalate, fmt.Sprintf("card names tool %s but the park is %s", cardTool, tool))
	}
	if stale := FreshnessRefusal(in.Item, question); stale != "" {
		return done(Escalate, stale)
	}
	text := commandText(question)
	if runesLen(text) > CommandCap {
		out["command"] = truncateRunes(text, CommandCap)
		out["command_truncated"] = true
	} else {
		out["command"] = text
	}
	questionInput, _ := question["input"].(map[string]any)
	if path, ok := questionInput["file_path"].(string); ok && path != "" {
		out["file_path"] = path
	}
	if cwd, ok := row["cwd"].(string); ok && cwd != "" {
		out["cwd"] = cwd
	}
	full := permissiontier.TierFor(tool, questionInput, in.Allowlist, permissiontier.Context{})
	card := permissiontier.TierForPayload(payloadOf(in.Item), in.Allowlist, false)
	reading := Stricter(tierMap(full), tierMap(card))
	out["tier"], out["form"] = reading["tier"], reading["form"]
	if verdict, why := TierCeiling(reading, maxTier); verdict != "" {
		return done(verdict, why)
	}
	if truncated, _ := out["command_truncated"].(bool); truncated {
		return done(Escalate, fmt.Sprintf("%s input truncated at %d chars — not judgeable in full", tool, CommandCap))
	}
	cwd, _ := out["cwd"].(string)
	if outside := WriteTargetRefusal(tool, questionInput, cwd); outside != "" {
		return done(Escalate, outside)
	}
	if tool == "Bash" && runsScriptFile(text) {
		return done(Escalate, "Bash runs a script file — unseen code")
	}
	if in.TaskFiles == nil {
		return done(Escalate, "brief unreadable: vault pages could not be walked")
	}
	if len(in.TaskFiles) != 1 {
		return done(Escalate, fmt.Sprintf("brief unreadable: %d vault pages stamp %s", len(in.TaskFiles), shortID(producer)))
	}
	out["task_file"] = in.TaskFiles[0]
	expect := QuestionHash(question)
	out["expect"] = expect
	if in.Answering && in.Expect != expect {
		return done(Skip, "expect mismatch: the parked call changed since it was judged")
	}
	bound, _ := in.Item["request_id"].(string)
	parkRequestID, _ := question["request_id"].(string)
	if mismatch := RequestIDMismatch(bound, parkRequestID); mismatch != "" {
		return done(Escalate, mismatch)
	}
	cardToolParsed, cardInput := permissiontier.ParsePayload(payloadOf(in.Item))
	if mismatch := CommandMismatch(cardToolParsed, cardInput, questionInput, payloadOf(in.Item)); mismatch != "" {
		return done(Escalate, mismatch)
	}
	reason, _ := reading["reason"].(string)
	return done(Answerable, fmt.Sprintf("%s; %s", why, reason))
}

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
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func runesLen(value string) int {
	return len([]rune(value))
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
