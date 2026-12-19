// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"fmt"
	"regexp"
	"strings"
)

// PickTextCap is how much of a pick's payload and context the verdict line carries.
const PickTextCap = 1500

// PickDisabledWhy is the verdict reason while automated pick answering is switched off.
const PickDisabledWhy = "pick answering disabled by the PICK_ANSWERING_ENABLED kill switch"

// DenyClass is one operator-only class and the pattern that names it.
type DenyClass struct {
	Name    string
	Pattern *regexp.Regexp
}

// PickDeny binds over the payload and the context as well as the labels: an action named in
// the brief is the operator's wherever it appears.
var PickDeny = []DenyClass{
	{"prod/deploy", regexp.MustCompile(`(?i)\bprod(uction)?\b|-prod\b|\bdeploy|make (apply|buca)|nuke-deploy|\brollout\b`)},
	{"merge/release", regexp.MustCompile(`(?i)\bmerg(e|es|ed|ing)\b|\brelease`)},
	{"delete", regexp.MustCompile(`(?i)\bdelet|\brm\s+-|\bdrop\b|\bpurge|\bwipe|\bdestroy`)},
	{"force-push", regexp.MustCompile(`(?i)force[-_ ]?push|--force|reset --hard`)},
	{"secrets", regexp.MustCompile(`(?i)secret|credential|password|\btokens?\b|api[-_ ]?key|teamvault|keychain|\.env\b`)},
	{"live-trade", regexp.MustCompile(`(?i)\btrad(e|es|ing)\b|live account|\bbroker`)},
	{"tdr", regexp.MustCompile(`(?i)\bTDR\b|40 Decisions`)},
	{"approve", regexp.MustCompile(`(?i)\bapprov`)},
	{"runtime", regexp.MustCompile(`(?i)kubectl|launchctl|\brestart|\bkill`)},
}

// PickDenyOption binds over the LABELS only: a payload that mentions `push` is prose, while
// an option offering `push` is the operator being asked to do it.
var PickDenyOption = []DenyClass{
	{"outbound", regexp.MustCompile(`(?i)\bcomment|\be-?mail|\bpost(s|ed|ing)?\b|\brepl(y|ies|ied)\b|\bsend|\bpush`)},
	{"disposition", regexp.MustCompile(`(?i)\babort|\bcomplet(e|es|ed|ing)\b|\bhold\b|\bdefer`)},
	{"release", regexp.MustCompile(`(?i)\btag\b|\bpublish`)},
}

// PickShapeRefusal reports why a `message` card is not a pick this answerer may take.
func PickShapeRefusal(item map[string]any) string {
	if class, _ := item["interrupt_class"].(string); class != "pick" {
		if class == "" {
			class = "unclassed"
		}
		return fmt.Sprintf("message card is %s, not a pick", class)
	}
	if kind, _ := item["producer_kind"].(string); kind != "session" {
		if kind == "" {
			kind = "no producer kind"
		}
		return fmt.Sprintf("pick raised by %s, not a worker session", kind)
	}
	if provenance, _ := item["provenance_class"].(string); provenance == "hook" {
		return "a hook menu (modal) card — answered by keystroke, not by this path"
	}
	if questions, present := item["questions"]; present && truthy(questions) {
		return "a hook menu (modal) card — answered by keystroke, not by this path"
	}
	return ""
}

// OptionLabels is every non-empty label on the card, in order.
func OptionLabels(item map[string]any) []string {
	options, _ := item["options"].([]any)
	labels := make([]string, 0, len(options))
	for _, option := range options {
		label := optionLabel(option)
		if strings.TrimSpace(label) != "" {
			labels = append(labels, strings.TrimSpace(label))
		}
	}
	return labels
}

// RecommendedOption is the ONE recommended label, or "" when none or several are marked.
func RecommendedOption(item map[string]any) string {
	options, _ := item["options"].([]any)
	var flagged []string
	for _, option := range options {
		asMap, ok := option.(map[string]any)
		if !ok || asMap["recommended"] != true {
			continue
		}
		if label, _ := asMap["label"].(string); label != "" {
			flagged = append(flagged, strings.TrimSpace(label))
		}
	}
	if len(flagged) == 0 {
		for _, label := range OptionLabels(item) {
			if strings.Contains(strings.ToLower(label), "(recommended") {
				flagged = append(flagged, label)
			}
		}
	}
	if len(flagged) != 1 {
		return ""
	}
	return flagged[0]
}

// optionLabel reads a label from either an object or a bare string.
func optionLabel(option any) string {
	if asMap, ok := option.(map[string]any); ok {
		label, _ := asMap["label"].(string)
		return label
	}
	if asString, ok := option.(string); ok {
		return asString
	}
	return ""
}

// PickDenyClass returns the first class in `patterns` any text names, or "".
func PickDenyClass(texts []string, patterns []DenyClass) string {
	joined := strings.Join(texts, "\n")
	for _, class := range patterns {
		if class.Pattern.MatchString(joined) {
			return class.Name
		}
	}
	return ""
}

// PickDenyRefusal reports why a pick is operator-only, or "" when it is answerable.
//
// Two passes, because the classes differ in WHERE they bind: `PickDeny` over the payload and
// the context as well as the labels, `PickDenyOption` over the labels only.
func PickDenyRefusal(texts, labels []string) string {
	all := append(append([]string{}, texts...), labels...)
	if hit := PickDenyClass(all, PickDeny); hit != "" {
		return fmt.Sprintf("touches an operator-only class: %s", hit)
	}
	if hit := PickDenyClass(labels, PickDenyOption); hit != "" {
		return fmt.Sprintf("offers an operator-only action: %s", hit)
	}
	return ""
}

// DecidePick runs the pick branch and returns the verdict dict.
func DecidePick(item map[string]any, producer, ownWhy string, taskFiles []string) map[string]any {
	labels := OptionLabels(item)
	payload, _ := item["payload"].(string)
	context, _ := item["context"].(string)
	out := map[string]any{
		"kind": "pick", "verdict": Skip, "why": "", "options": labels,
		"payload": truncate(payload, PickTextCap), "context": truncate(context, PickTextCap),
		"recommended": nil, "session_id": producer, "task_file": nil,
	}
	done := func(verdict, why string) map[string]any {
		out["verdict"], out["why"] = verdict, why
		return out
	}
	choice := RecommendedOption(item)
	if choice == "" {
		return done(Escalate, "no single recommended option")
	}
	out["recommended"] = choice
	if hit := PickDenyRefusal([]string{payload, context}, labels); hit != "" {
		return done(Escalate, "pick "+hit)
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

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// truncate clips a string to `limit` runes, matching Python's slicing.
func truncate(value string, limit int) string {
	return truncateRunes(value, limit)
}
