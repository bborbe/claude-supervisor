// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file is slice 5 of the `scripts/flagged-rows.py` → Go port: the session
// name-normalisation helpers `strip_status_glyph()`, `manager_name_forms()` and
// `live_session_names()`.

var (
	// flaggedManagerSuffix is `\s+manager$` (IGNORECASE).
	flaggedManagerSuffix = regexp.MustCompile(`(?i)\s+manager$`)
	// flaggedTierManagerSuffix is `\s+(goal|topic)\s+manager$` (IGNORECASE).
	flaggedTierManagerSuffix = regexp.MustCompile(`(?i)\s+(goal|topic)\s+manager$`)
)

// StripStatusGlyph returns a session name without Claude Code's leading status
// marker — the port of `strip_status_glyph()`. It trims leading characters until
// the first that is alphanumeric or one of `/ ~ . _ -`.
func StripStatusGlyph(text string) string {
	trimmed := strings.TrimSpace(text)
	for len(trimmed) > 0 {
		r, size := utf8.DecodeRuneInString(trimmed)
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/~._-", r) {
			break
		}
		trimmed = strings.TrimLeftFunc(trimmed[size:], unicode.IsSpace)
	}
	return trimmed
}

// ManagerNameForms returns the name plus every subject title it may reduce to —
// the port of `manager_name_forms()`. `X Goal Manager` and `X Topic Manager`
// reduce to `X`, and the legacy `X Manager` reduces to `X`; both the bare strip
// and the tier strip are returned, because a subject title may itself end in
// `Goal` or `Topic`.
func ManagerNameForms(name string) []string {
	out := []string{name}
	for _, form := range []string{
		flaggedManagerSuffix.ReplaceAllString(name, ""),
		flaggedTierManagerSuffix.ReplaceAllString(name, ""),
	} {
		if form != name && !flaggedContainsString(out, form) {
			out = append(out, form)
		}
	}
	return out
}

// LiveSessionNames returns the set of subjects with a live session, manager names
// included both raw and glyph-stripped — the port of `live_session_names()`.
// sessions maps a session id to its registry name.
func LiveSessionNames(sessions map[string]string) map[string]bool {
	names := map[string]bool{}
	for _, name := range sessions {
		if name == "" {
			continue
		}
		for _, form := range []string{name, StripStatusGlyph(name)} {
			if form == "" {
				continue
			}
			for _, candidate := range ManagerNameForms(form) {
				names[candidate] = true
			}
		}
	}
	return names
}

// flaggedContainsString reports whether list holds value.
func flaggedContainsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
