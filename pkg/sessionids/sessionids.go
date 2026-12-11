// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionids reads a task page's session-id set BY FIELD, and refuses a
// `task_identifier` that a shape match would sweep in.
//
// Read by field, the set is exactly the real sessions. Read by shape — any bare
// uuid in the file — it also sweeps in `task_identifier`, a uuid of exactly the
// same shape carried by nearly every task file, which hands a task with no
// session a phantom owner and silently drops it out of `ready-to-start`.
//
// ⚠️ `scripts/manager-predispatch.py` still carries its own copy of the extractor
// for its own callers, which have not ported yet. The two are held together by
// this package's parity fixture, captured from that Python before this command was
// ported: the fixture is the oracle and is never regenerated from this code.
package sessionids

import (
	"os"
	"regexp"
	"strings"
)

// The field set the probe may read. `task_identifier` is deliberately ABSENT —
// its absence is the whole point, and a reader should see the field the guard is
// about without having to read the extractor.
const (
	// FieldClaudeSessionID is the page's primary session stamp.
	FieldClaudeSessionID = "claude_session_id"
	// FieldTaskIdentifier is the phantom the guard refuses.
	FieldTaskIdentifier = "task_identifier"
)

// The exit codes `session-ids.py` documents.
const (
	ExitOK         = 0
	ExitRejected   = 1
	ExitUnreadable = 2
	ExitNotOwns    = 3
)

// frontmatterPattern matches the leading `---` block. Non-greedy, so it stops at
// the FIRST closing delimiter — a file with `---` inside its body still reads its
// own frontmatter.
var frontmatterPattern = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)

// metricsSessionPattern is unanchored on purpose: `metrics_sessions` entries are
// indented (`    - session_id: …`), so a line-anchored match collects only the
// frontmatter id and silently reproduces the bug this exists to fix.
var metricsSessionPattern = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)

// SplitFrontmatter returns the file's frontmatter block.
//
// The second return is false when the file carries none, and that is NOT an empty
// string: a file with no frontmatter cannot be read for ids, and reporting it as
// an empty set would read as "this task has no session" — the direction that
// silently drops a live row out of `ready-to-start`.
func SplitFrontmatter(text string) (string, bool) {
	match := frontmatterPattern.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// Field returns one scalar's value, trimmed, or "" when the key is absent.
//
// `\s*` is deliberate rather than tidy: it matches the Python's own regex, whose
// `\s` also spans a newline, so an EMPTY value captures the next line. Changing it
// to `[ \t]*` would make this port disagree with the oracle on exactly the files
// that carry an empty stamp.
func Field(frontmatter, key string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.*)$`)
	match := pattern.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// Set returns the page's WHOLE id set: `claude_session_id` plus every
// `metrics_sessions` id, in frontmatter order, de-duplicated.
func Set(frontmatter string) []string {
	ids := make([]string, 0, 4)
	primary := strings.Trim(Field(frontmatter, FieldClaudeSessionID), `'"`)
	if primary != "" {
		ids = append(ids, primary)
	}
	for _, match := range metricsSessionPattern.FindAllStringSubmatch(frontmatter, -1) {
		sessionID := strings.Trim(match[1], `'"`)
		if sessionID != "" && !contains(ids, sessionID) {
			ids = append(ids, sessionID)
		}
	}
	return ids
}

// PhantomIDs returns every value the file carries in a phantom field, in field
// order.
//
// Read from the FRONTMATTER, so a `task_identifier` named in `# Progress` prose is
// not a phantom id — only the field the vault writes can hand a task a phantom
// owner.
func PhantomIDs(frontmatter string) []string {
	value := strings.Trim(strings.TrimSpace(Field(frontmatter, FieldTaskIdentifier)), `'"`)
	if value == "" {
		return nil
	}
	return []string{value}
}

// Refusal returns the refusal line when the set is poisoned.
//
// ⚠️ This REFUSES rather than filters. Dropping the offending id would leave a
// caller holding a set it believes was read correctly — the silent direction, and
// the exact shape this whole change exists to remove. A field-scoped read cannot
// produce one of these, so the guard firing is itself the signal that the
// extraction is not the one this command declares.
func Refusal(frontmatter string, ids []string) (string, bool) {
	for _, phantom := range PhantomIDs(frontmatter) {
		if contains(ids, phantom) {
			return "REJECTED: " + phantom + " is this task's `task_identifier`, not a session id. " +
				"A shape match sweeps it in — a uuid of exactly the same shape, which " +
				"gives a task with no session a PHANTOM OWNER. Read the set by field " +
				"(" + FieldClaudeSessionID + ", metrics_sessions[].session_id); never by shape.", true
		}
	}
	return "", false
}

// ReadIDs reads one file's id set.
//
// Exactly one of refusal and err is non-empty on a bad read.
func ReadIDs(path string) (ids []string, refusal string, err error) {
	body, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, "", readErr
	}
	frontmatter, found := SplitFrontmatter(normaliseNewlines(string(body)))
	if !found {
		return nil, "", errNoFrontmatter{path: path}
	}
	ids = Set(frontmatter)
	if refusal, refused := Refusal(frontmatter, ids); refused {
		return ids, refusal, nil
	}
	return ids, "", nil
}

// normaliseNewlines mirrors Python's universal-newline TEXT read, where `\r\n` and a
// lone `\r` both arrive as `\n`. Without it a CRLF task page — which the vault can
// hold — reads as "no frontmatter", and that is the direction that reports an empty id
// set for a page whose ids are right there.
func normaliseNewlines(text string) string {
	if !strings.ContainsRune(text, '\r') {
		return text
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// errNoFrontmatter is its own error so the caller can word it as the Python did.
type errNoFrontmatter struct{ path string }

func (e errNoFrontmatter) Error() string {
	return "no frontmatter in " + e.path + " — cannot read an id set from it"
}

// contains reports whether values already holds value.
func contains(values []string, value string) bool {
	for _, existing := range values {
		if existing == value {
			return true
		}
	}
	return false
}
