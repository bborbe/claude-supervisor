// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package causeresolve resolves ONE session's cause-of-end from that session's own
// sources, or says `unverified`.
//
// The defect it replaces is measured, not hypothetical: a fleet round "corrected" a
// session's cause to `reaper` by quoting a reap tick that named a **different** session,
// and a second round produced `drain` from a line that named the session but described a
// turn boundary. Both assembled a cause from whatever text was nearest, not from a line
// that both names the session and states the action.
//
// So the resolver reads exactly two things — the target session's own `events.jsonl` and
// the state ledger — and never opens a sibling's directory. A cause it cannot find is
// reported as `unverified`, which is a first-class verdict: a round that has no evidence
// says so instead of borrowing one.
//
// ⚠️ **The ledger is context, never a cause.** It records that a session closed and why it
// was judged absent, not the mechanism that removed it, so no cause is derived from it.
package causeresolve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// SessionEventsName is the only file read inside a session directory.
const SessionEventsName = "events.jsonl"

// ReapRefusalOutcomes are the reaper's own refusals: the reaper looked at the session and
// declined, which is evidence it did NOT reap and therefore cannot license a `reaper`
// cause.
var ReapRefusalOutcomes = map[string]bool{
	"not-idle-long-enough": true,
	"busy-target":          true,
	"changed-since-list":   true,
	"stop-failed":          true,
	"refused":              true,
	"skipped":              true,
}

const sidPattern = `(?P<sid>[0-9a-f]{8}(?:-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?)`

// ReapTick is the retired Python tick. `verb=reap outcome=<o>` is the assertion;
// `session=<sid>` ties it to a target, and both must sit on one line.
var ReapTick = regexp.MustCompile(
	`idle-reaper-tick\s+session=` + sidPattern + `\s+verb=reap\s+outcome=(?P<outcome>\S+)`)

// ReapClosed is the current Go tick, one line per session it actually closed.
var ReapClosed = regexp.MustCompile(`job=idle-reaper\s+action=closed\s+sid=` + sidPattern)

// DrainBoundary names the session and states an observation. Deliberately NOT a cause:
// the drain observes a turn boundary and never kills a child.
var DrainBoundary = regexp.MustCompile(`drain:\s+session\s+` + sidPattern + `\s+at turn boundary`)

// Result is the resolver's verdict, rendered either as text or as JSON.
type Result struct {
	Sid        string         `json:"sid"`
	Verdict    string         `json:"verdict"`
	Cause      *string        `json:"cause"`
	Line       *string        `json:"line"`
	Reason     *string        `json:"reason"`
	Ledger     map[string]any `json:"ledger"`
	EventsPath string         `json:"events_path"`
}

// DefaultSessionsRoot is where the wrapper keeps one directory per session.
func DefaultSessionsRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "claude-wrapper", "sessions")
}

// DefaultLedger is TODAY's ledger file, derived from the clock at call time: the ledger is
// written per day, and a resolver pinned to one date would answer "no record" for every
// session that ended after midnight.
func DefaultLedger() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	day := time.Now().UTC().Format("2006-01-02")
	return filepath.Join(home, ".claude", "state", "state-ledger", "events-"+day+".jsonl")
}

// sidMatches accepts the 8-char short form on either side: a log line may carry the short
// id while the caller holds the full one, or the caller may be given the short one.
func sidMatches(candidate, target string) bool {
	if candidate == "" || target == "" {
		return false
	}
	return candidate == target || strings.HasPrefix(target, candidate) ||
		strings.HasPrefix(candidate, target)
}

// eventTexts yields every text payload in one event, in file order. `content` is a string
// in the common case but the API also emits a list of blocks, and a tool_result's content
// nests the same way — so a nested block is descended rather than skipped.
func eventTexts(event any) []string {
	record, ok := event.(map[string]any)
	if !ok {
		return nil
	}
	switch message := record["message"].(type) {
	case string:
		return []string{message}
	case map[string]any:
		return blockTexts(message["content"])
	}
	return nil
}

func blockTexts(content any) []string {
	switch value := content.(type) {
	case string:
		return []string{value}
	case []any:
		var texts []string
		for _, block := range value {
			switch entry := block.(type) {
			case string:
				texts = append(texts, entry)
			case map[string]any:
				texts = append(texts, blockTexts(entry["text"])...)
				texts = append(texts, blockTexts(entry["content"])...)
			}
		}
		return texts
	}
	return nil
}

// iterLogLines yields every string in one session's events file that could be a log line.
// A candidate is yielded whole rather than split on whitespace: the patterns match a tick
// entry, and splitting would break `session=<sid> verb=reap` across candidates.
func iterLogLines(path string) []string {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var lines []string
	for _, raw := range splitLines(string(body)) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var event any
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			// A non-JSON line is still text worth scanning: a truncated or hand-written
			// log must not read as "no cause found" by default.
			lines = append(lines, raw)
			continue
		}
		lines = append(lines, eventTexts(event)...)
	}
	return lines
}

// splitLines mirrors Python's str.splitlines(): a trailing newline does NOT yield a final
// empty element, which strings.Split would.
func splitLines(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// narrow returns the single line of text carrying needle, or text when it is already one
// line. A candidate is routinely a multi-line log tail; quoting all of it would put five
// unrelated lines in the round's report and let one line's evidence be read as another's.
func narrow(text, needle string) string {
	if needle != "" && strings.Contains(text, "\n") {
		for _, line := range splitLines(text) {
			if strings.Contains(line, needle) {
				return strings.TrimSpace(line)
			}
		}
	}
	return strings.TrimSpace(text)
}

// FindAssertion returns the cause and line for the first line that names sid AND states an
// action. It scans only this session's own file — the sibling-borrow regression is exactly
// what a glob over the sessions root would reintroduce.
func FindAssertion(eventsPath, sid string) (string, string) {
	for _, text := range iterLogLines(eventsPath) {
		for _, match := range ReapClosed.FindAllStringSubmatch(text, -1) {
			if sidMatches(match[1], sid) {
				return "reaper", narrow(text, match[0])
			}
		}
		for _, match := range ReapTick.FindAllStringSubmatch(text, -1) {
			if !sidMatches(match[1], sid) {
				continue
			}
			if ReapRefusalOutcomes[match[2]] {
				continue
			}
			return "reaper", narrow(text, match[0])
		}
	}
	return "", ""
}

// FindNonAssertion returns the first line that names sid but does not assert an end.
func FindNonAssertion(eventsPath, sid string) string {
	for _, text := range iterLogLines(eventsPath) {
		for _, match := range DrainBoundary.FindAllStringSubmatch(text, -1) {
			if sidMatches(match[1], sid) {
				return narrow(text, match[0])
			}
		}
	}
	return ""
}

// ReadLedger returns the last transition record for sid, or nil. Read for context only.
func ReadLedger(ledgerPath, sid string) map[string]any {
	if ledgerPath == "" {
		return nil
	}
	body, err := os.ReadFile(ledgerPath)
	if err != nil {
		return nil
	}
	var found map[string]any
	for _, raw := range splitLines(string(body)) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			continue
		}
		if record["kind"] != "transition" {
			continue
		}
		candidate, _ := record["sid"].(string)
		if !sidMatches(candidate, sid) {
			continue
		}
		found = record
	}
	return found
}

// Resolve is the whole verdict for one session.
func Resolve(sid, sessionsRoot, ledgerPath string) Result {
	eventsPath := filepath.Join(sessionsRoot, sid, SessionEventsName)
	cause, line := FindAssertion(eventsPath, sid)
	ledger := ReadLedger(ledgerPath, sid)

	if cause != "" {
		return Result{
			Sid:        sid,
			Verdict:    "asserted",
			Cause:      &cause,
			Line:       &line,
			Reason:     nil,
			Ledger:     ledger,
			EventsPath: eventsPath,
		}
	}

	namedButNotAsserted := FindNonAssertion(eventsPath, sid)
	var reason string
	switch {
	case namedButNotAsserted != "":
		reason = fmt.Sprintf(
			"names-but-does-not-assert: %s names the session but describes a turn "+
				"boundary, not an end", pythonRepr(namedButNotAsserted))
	case !fileExists(eventsPath):
		reason = fmt.Sprintf(
			"no own log at %s — the session directory is absent (reaped or never written)",
			eventsPath)
	default:
		reason = "no line in the session's own log names it and states an action"
	}

	return Result{
		Sid:        sid,
		Verdict:    "unverified",
		Cause:      nil,
		Line:       nil,
		Reason:     &reason,
		Ledger:     ledger,
		EventsPath: eventsPath,
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Render is the text form, one fact per line.
func Render(result Result) string {
	var lines []string
	if result.Verdict == "asserted" {
		lines = append(lines, "asserted: "+*result.Cause)
		lines = append(lines, "line: "+*result.Line)
	} else {
		lines = append(lines, "unverified: "+*result.Reason)
	}
	lines = append(lines, "session: "+result.Sid)
	if result.Ledger != nil {
		lines = append(lines, fmt.Sprintf("ledger: %s/%s at %s",
			pythonStr(result.Ledger["state"]),
			pythonStr(result.Ledger["reason"]),
			pythonStr(result.Ledger["recorded_at"])))
	} else {
		lines = append(lines, "ledger: no transition record")
	}
	return strings.Join(lines, "\n")
}

// pythonStr renders a value the way Python's `%s` does — `None` for a missing key, `True`
// / `False` for booleans — because the ledger is decoded JSON and its fields are not
// guaranteed to be strings.
func pythonStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		return trimFloat(typed)
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprintf("%v", typed)
	}
}

func trimFloat(value float64) string {
	if value == float64(int64(value)) {
		return fmt.Sprintf("%d", int64(value))
	}
	return fmt.Sprintf("%v", value)
}

// pythonRepr renders a string the way Python's `repr()` does, because the reason string
// quotes the offending line and the parity fixture pins that quote.
func pythonRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			out.WriteString(`\\`)
		case rune(quote):
			out.WriteByte('\\')
			out.WriteRune(char)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			out.WriteRune(char)
		}
	}
	out.WriteByte(quote)
	return out.String()
}
