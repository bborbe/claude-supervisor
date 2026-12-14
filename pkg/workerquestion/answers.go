// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// negationPattern matches a cue that can govern a following label.
//
// A negation cue governs a label only when no comma sits between the two — a comma closes the
// cue's scope, so `not sure, feat/b` still names `feat/b` while `do not use feat/b` and
// `feat/a, not feat/b` do not.
var negationPattern = regexp.MustCompile(
	`(?i)\b(?:not|no|never|avoid|except|without|don't|do not|cannot|can't|instead of|rather than)\b`,
)

// answerPrefixes are the poll render's `<kind>: ` prefixes, stripped in this order before any
// label matching. `skip` carries no colon: it renders as a bare word.
var answerPrefixes = []string{"option:", "text:", "values:", "skip"}

// AnswerText is the answer with the poll render's `<kind>: ` prefix stripped.
//
// ⚠️ **The strip is not cosmetic.** `attention-ask.py poll` renders an answer as
// `<kind>: <value>`, so without it a short label like `a` would match the word `text` in the
// prefix itself rather than in the answer.
func AnswerText(answer string) string {
	text := strings.TrimSpace(answer)
	lower := strings.ToLower(text)
	for _, prefix := range answerPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(text[len(prefix):])
		}
	}
	return text
}

// Negated reports whether a negation cue governs the match beginning at `start`.
//
// The cue's scope is the clause containing `start` — the text after the last sentence
// terminator — and a comma between the cue and the match closes that scope.
func Negated(text string, start int) bool {
	if start < 0 || start > len(text) {
		return false
	}
	clause := text[:start]
	if cut := lastSentenceTerminator(clause); cut >= 0 {
		clause = clause[cut+1:]
	}
	locs := negationPattern.FindAllStringIndex(clause, -1)
	if len(locs) == 0 {
		return false
	}
	last := locs[len(locs)-1]
	return !strings.Contains(clause[last[1]:], ",")
}

// lastSentenceTerminator is the index of the final `.`, `!`, `?`, `;` or newline in `s`, or -1.
func lastSentenceTerminator(s string) int {
	return strings.LastIndexAny(s, ".!?;\n")
}

// LabelsInText returns every label named as a whole word and not governed by a negation, in
// option order.
//
// ⚠️ **Whole-word only, and the boundary is hand-checked because RE2 has no lookaround.**
// Python expressed it as `(?<![\w-])<label>(?![\w-])`; a substring hit is how `do not use
// feat/b` read as `feat/b`, and how `xfeat/a` and `feat/a-extra` would each read as `feat/a`.
// Labels shorter than three characters are skipped — they match too much to be evidence.
func LabelsInText(text string, options []string) []string {
	found := make(map[string]struct{}, len(options))
	for _, label := range options {
		core := strings.TrimSpace(label)
		if len(core) < 3 {
			continue
		}
		pattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(core))
		for _, loc := range pattern.FindAllStringIndex(text, -1) {
			if !wordBounded(text, loc[0], loc[1]) {
				continue
			}
			if !Negated(text, loc[0]) {
				found[label] = struct{}{}
			}
			break
		}
	}
	picked := make([]string, 0, len(found))
	for _, label := range options {
		if _, ok := found[label]; ok {
			picked = append(picked, label)
		}
	}
	return picked
}

// wordBounded reports whether text[start:end] is not flanked by a word character or a hyphen.
func wordBounded(text string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		if isWordish(before) {
			return false
		}
	}
	if end < len(text) {
		after, _ := utf8.DecodeRuneInString(text[end:])
		if isWordish(after) {
			return false
		}
	}
	return true
}

// isWordish mirrors Python's `[\w-]`: a letter, a digit, an underscore or a hyphen.
func isWordish(r rune) bool {
	return r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// PickOptions returns the option labels `answer` names — all of them for a multi-select
// question.
//
// The match runs widest-last: an exact label, then a case-insensitive one, then (multi only) the
// answer's own `, `-joined value shape, then a label named inside free text.
func PickOptions(answer string, options []string, multi bool) []string {
	text := AnswerText(answer)
	if text == "" {
		return nil
	}
	for _, label := range options {
		if strings.TrimSpace(label) == text {
			return []string{label}
		}
	}
	lowerText := strings.ToLower(text)
	for _, label := range options {
		if strings.ToLower(strings.TrimSpace(label)) == lowerText {
			return []string{label}
		}
	}
	if multi {
		parts := make(map[string]struct{})
		for _, part := range strings.Split(text, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				parts[strings.ToLower(trimmed)] = struct{}{}
			}
		}
		picked := make([]string, 0, len(options))
		for _, label := range options {
			if _, ok := parts[strings.ToLower(strings.TrimSpace(label))]; ok {
				picked = append(picked, label)
			}
		}
		if len(picked) > 0 {
			return picked
		}
	}
	picked := LabelsInText(text, options)
	if multi {
		return picked
	}
	if len(picked) > 1 {
		return picked[:1]
	}
	return picked
}
