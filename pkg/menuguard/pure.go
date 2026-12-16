// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package menuguard ports the manager-menu-guard PreToolUse hook.
package menuguard

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"

	"golang.org/x/text/cases"
)

// ManagerVerbs is the manager-owned action vocabulary. Adding to it is an operator decision.
var ManagerVerbs = []string{
	"open", "resume", "ready", "file", "repair",
	"create", "relay", "re-scope", "nudge", "abort", "flag", "clear", "retire",
	"disposition", "unlink", "add", "fix", "unpark", "split", "sync", "re-measure",
	"settle",
}

var verbForms = map[string]string{
	"open":        `open(?:s|ed|ing)?`,
	"resume":      `resum(?:e|es|ed|ing)`,
	"ready":       `read(?:y|ies|ied|ying)`,
	"file":        `fil(?:e|es|ed|ing)`,
	"repair":      `repair(?:s|ed|ing)?`,
	"create":      `creat(?:e|es|ed|ing)`,
	"relay":       `relay(?:s|ed|ing)?`,
	"re-scope":    `re-?scop(?:e|es|ed|ing)`,
	"nudge":       `nudg(?:e|es|ed|ing)`,
	"abort":       `abort(?:s|ed|ing)?`,
	"flag":        `flag(?:s|ged|ging)?`,
	"clear":       `clear(?:s|ed|ing)?`,
	"retire":      `retir(?:e|es|ed|ing)`,
	"disposition": `disposition(?:s|ed|ing)?`,
	"unlink":      `unlink(?:s|ed|ing)?`,
	"add":         `add(?:s|ed|ing)?`,
	"fix":         `fix(?:es|ed|ing)?`,
	"unpark":      `unpark(?:s|ed|ing)?`,
	"split":       `split(?:s|ting)?`,
	"sync":        `sync(?:s|ed|ing)?`,
	"re-measure":  `re-?measur(?:e|es|ed|ing)`,
	"settle":      `settl(?:e|es|ed|ing)`,
}

var groupNames = map[string]string{
	"re-scope":   "rescope",
	"re-measure": "remeasure",
}

var canonical = map[string]string{
	"rescope":   "re-scope",
	"remeasure": "re-measure",
}

var managerVerbRe = buildVerbRe()

func buildVerbRe() *regexp.Regexp {
	parts := make([]string, 0, len(ManagerVerbs))
	for _, verb := range ManagerVerbs {
		name := verb
		if mapped, ok := groupNames[verb]; ok {
			name = mapped
		}
		form := verbForms[verb]
		if form == "" {
			form = regexp.QuoteMeta(verb)
		}
		parts = append(parts, "(?P<"+name+">"+form+")")
	}
	return regexp.MustCompile(`(?i)\b(?:` + strings.Join(parts, "|") + `)\b`)
}

var managerObjectRe = regexp.MustCompile(`(?i)\b(?:row|task|page|box|goal)s?\b`)
var managerQuotedHeadRe = regexp.MustCompile(`^["'“”‘’][^"'“”‘’]`)
var properNounHeadRe = regexp.MustCompile(`^[A-Z]`)
var headWordRe = regexp.MustCompile(`[a-z][a-z'-]*`)
var apostropheSRe = regexp.MustCompile(`'s$`)

var timeWords = setOf(
	"today", "tomorrow", "tonight", "yesterday", "now", "later", "soon",
	"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
	"week", "weekend", "month", "quarter", "year",
)
var questionWords = setOf(
	"question", "questions", "how", "what", "which", "whether",
	"who", "whom", "whose", "when", "where", "why",
)
var prepositionWords = setOf(
	"about", "above", "across", "after", "against", "along", "among", "around", "as",
	"at", "before", "behind", "below", "beneath", "beside", "between", "beyond", "by",
	"down", "during", "except", "for", "from", "in", "inside", "into", "like", "near",
	"of", "off", "on", "onto", "out", "outside", "over", "past", "since", "through",
	"throughout", "to", "toward", "towards", "under", "underneath", "until", "up",
	"upon", "with", "within", "without",
)
var pronounWords = setOf(
	"i", "me", "my", "mine", "we", "us", "our", "ours", "you", "your", "yours",
	"he", "him", "his", "she", "her", "hers", "it", "its", "they", "them", "their",
	"theirs", "this", "that", "these", "those", "something", "anything", "nothing",
	"everything", "someone", "anyone", "nobody",
)

func setOf(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

const objectWindow = 40

const decorationChars = " \t -*•·>#`'\""

var leadingDecorationRe = buildLeadingDecorationRe()

func buildLeadingDecorationRe() *regexp.Regexp {
	class := ""
	for _, ch := range decorationChars {
		quoted := regexp.QuoteMeta(string(ch))
		if ch == '-' || ch == ']' || ch == '^' || ch == '\\' {
			quoted = `\` + string(ch)
		}
		class += quoted
	}
	return regexp.MustCompile(`^[` + class + `]*(?:\d+[.)]\s*)?[` + class + `]*`)
}

func nonObjectHead(head string) bool {
	words := headWordRe.FindAllString(cases.Fold().String(head), -1)
	if len(words) == 0 {
		return false
	}
	first := apostropheSRe.ReplaceAllString(words[0], "")
	return timeWords[first] || questionWords[first] || prepositionWords[first] || pronounWords[first]
}

// OptionLabels returns every option label across every question of an AskUserQuestion payload.
func OptionLabels(toolInput any) []string {
	labels := []string{}
	object, ok := toolInput.(map[string]any)
	if !ok {
		return labels
	}
	questions, ok := object["questions"].([]any)
	if !ok {
		return labels
	}
	for _, questionValue := range questions {
		question, ok := questionValue.(map[string]any)
		if !ok {
			continue
		}
		options, ok := question["options"].([]any)
		if !ok {
			continue
		}
		for _, optionValue := range options {
			option, ok := optionValue.(map[string]any)
			if !ok {
				continue
			}
			label, ok := option["label"].(string)
			if ok && strings.TrimSpace(label) != "" {
				labels = append(labels, label)
			}
		}
	}
	return labels
}

// LeadingManagerVerb returns the verb and remaining text when label leads with a manager verb.
func LeadingManagerVerb(label string) (string, string, bool) {
	text := leadingDecorationRe.ReplaceAllString(label, "")
	loc := managerVerbRe.FindStringSubmatchIndex(text)
	if loc == nil || loc[0] != 0 {
		return "", "", false
	}
	names := managerVerbRe.SubexpNames()
	group := ""
	for i := 1; i < len(names); i++ {
		if loc[2*i] >= 0 {
			group = names[i]
			break
		}
	}
	if mapped, ok := canonical[group]; ok {
		group = mapped
	}
	return group, text[loc[1]:], true
}

// NamesManagerOwnedAction returns the manager-owned verb when label names a manager-owned action.
func NamesManagerOwnedAction(label string, pageTitles []string, taskTitleAtHead func(string) bool) (string, bool) {
	verb, rest, ok := LeadingManagerVerb(label)
	if !ok {
		return "", false
	}
	window := firstRunes(rest, objectWindow)
	if managerObjectRe.MatchString(window) {
		return verb, true
	}
	head := strings.TrimSpace(window)
	lowerHead := cases.Fold().String(head)
	for _, article := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(lowerHead, article) {
			head = head[len(article):]
			break
		}
	}
	if managerQuotedHeadRe.MatchString(head) {
		return verb, true
	}
	headLower := cases.Fold().String(head)
	for _, title := range pageTitles {
		if title != "" && strings.HasPrefix(headLower, cases.Fold().String(title)) {
			return verb, true
		}
	}
	if nonObjectHead(head) {
		return "", false
	}
	if properNounHeadRe.MatchString(head) {
		return verb, true
	}
	if taskTitleAtHead != nil && taskTitleAtHead(head) {
		return verb, true
	}
	return "", false
}

// ManagerOwnedActionsIn returns the manager-owned verbs the payload's options name.
func ManagerOwnedActionsIn(toolInput any, pageTitles []string, taskTitleAtHead func(string) bool) []string {
	found := []string{}
	for _, label := range OptionLabels(toolInput) {
		verb, ok := NamesManagerOwnedAction(label, pageTitles, taskTitleAtHead)
		if ok && !containsString(found, verb) {
			found = append(found, verb)
		}
	}
	return found
}

func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func containsString(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}

// PromptKind is the classification of a turn-starting prompt.
type PromptKind string

const (
	// PromptKindRound is an unattended manager round prompt.
	PromptKindRound PromptKind = "round"
	// PromptKindOperator is an operator-typed prompt.
	PromptKindOperator PromptKind = "operator"
	promptLabelMax                = 60
)

// PromptInfo is the classified prompt that started the current turn.
type PromptInfo struct {
	Kind  PromptKind `json:"kind"`
	Label string     `json:"label"`
}

var roundCommandRe = regexp.MustCompile(`^/supervisor:(?:fleet|goal|topic)-(?:drive|loop)$`)
var commandNameRe = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)

var roundTextPrefixes = []string{"attention gate:", "Parked gate wake:", "Fleet wake:"}
var transparentPrefixes = []string{
	"<task-notification>", "<local-command-stdout>", "<local-command-stderr>",
	"<local-command-caveat>", "<command-name>/compact", "<system-reminder>",
	"This session is being continued", "Another Claude session sent a message",
	"[Request interrupted",
}

func promptText(record map[string]any) (string, bool) {
	if textOf(record["type"]) != "user" || truthy(record["isMeta"]) {
		return "", false
	}
	message, _ := record["message"].(map[string]any)
	if message == nil {
		return "", false
	}
	content := message["content"]
	if blocks, ok := content.([]any); ok {
		for _, blockValue := range blocks {
			block, ok := blockValue.(map[string]any)
			if ok && textOf(block["type"]) == "tool_result" {
				return "", false
			}
		}
		parts := []string{}
		for _, blockValue := range blocks {
			block, ok := blockValue.(map[string]any)
			if !ok || textOf(block["type"]) != "text" {
				continue
			}
			parts = append(parts, textOf(block["text"]))
		}
		content = strings.Join(parts, "\n")
	}
	text, ok := content.(string)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	for _, prefix := range transparentPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return "", false
		}
	}
	return trimmed, true
}

// ClassifyPrompt returns kind and label for one turn-starting prompt.
func ClassifyPrompt(text string) (PromptKind, string) {
	if strings.HasPrefix(text, "<command-") {
		if match := commandNameRe.FindStringSubmatch(text); match != nil {
			command := strings.TrimSpace(match[1])
			if roundCommandRe.MatchString(command) {
				return PromptKindRound, command
			}
			return PromptKindOperator, command
		}
	}
	fields := strings.Fields(text)
	first := ""
	if len(fields) > 0 {
		first = fields[0]
	}
	if roundCommandRe.MatchString(first) {
		return PromptKindRound, first
	}
	for _, prefix := range roundTextPrefixes {
		if strings.HasPrefix(text, prefix) {
			return PromptKindRound, prefix
		}
	}
	label := strings.Join(fields, " ")
	runes := []rune(label)
	if len(runes) > promptLabelMax {
		label = string(runes[:promptLabelMax])
	}
	return PromptKindOperator, label
}

// TurnPrompt returns the classified prompt that started the current turn, or nil.
func TurnPrompt(path string, window, cap int) *PromptInfo {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil
	}
	size := info.Size()
	end := size
	read := 0
	var carry []byte
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	for end > 0 && read < cap {
		start := end - int64(window)
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil && err != io.EOF {
			return nil
		}
		if len(carry) > 0 {
			chunk = append(chunk, carry...)
		}
		read += int(end - start)
		lines := bytes.Split(chunk, []byte("\n"))
		if start > 0 && len(lines) > 0 {
			carry = append([]byte(nil), lines[0]...)
			lines = lines[1:]
		} else {
			carry = nil
		}
		for i := len(lines) - 1; i >= 0; i-- {
			line := lines[i]
			if !bytes.Contains(line, []byte(`"user"`)) {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal(line, &record); err != nil {
				continue
			}
			if text, ok := promptText(record); ok {
				kind, label := ClassifyPrompt(text)
				return &PromptInfo{Kind: kind, Label: label}
			}
		}
		end = start
	}
	return nil
}

func textOf(value any) string {
	text, _ := value.(string)
	return text
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	default:
		return true
	}
}
