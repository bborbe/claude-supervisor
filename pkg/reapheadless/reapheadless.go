// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package reapheadless is the Go port of `scripts/reap-idle-headless.py`'s
// pure decision layer: the helper predicates and the `guard()` chain that
// decide whether an idle headless worker's process may be closed.
//
// The script's I/O half (registry reads, HTTP wrapper/attention reads, the
// pgrep/ps process-tree walk, SIGTERM and the deadline loop) is wired by the
// caller; everything here is a pure function over injected readings so the
// whole predicate is testable and replayable against the Python.
package reapheadless

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// IdleFloorSeconds is how long a worker must have been idle before its process
// may be closed (`IDLE_FLOOR`, the operator's 15-minute ruling).
const IdleFloorSeconds = 900.0

// PendingTurnLeakSeconds is how long a non-zero `pending_turns` may sit on a
// wrapper record before the count reads as LEAKED rather than live
// (`PENDING_TURN_LEAK_SECONDS`).
const PendingTurnLeakSeconds = 960.0

// SupervisorMCPDirSuffix is the `/server` suffix the supervisor's own MCP
// server checkout ends with (`SUPERVISOR_MCP_DIR_SUFFIX`).
const SupervisorMCPDirSuffix = "/server"

// Readings carries every value `guard()` would otherwise read from the system:
// the pid liveness probe, the wrapper record, the attention cards, the child
// processes and the in-flight tool marker.
type Readings struct {
	// Now is the current unix time in seconds.
	Now float64
	// PidAlive is the liveness verdict for the registry entry's pid.
	PidAlive bool
	// Wrapper is the wrapper record; nil means it could not be read.
	Wrapper map[string]any
	// Cards are the session's open attention cards.
	Cards []map[string]any
	// CardsReadable is false when the attention store could not be read.
	CardsReadable bool
	// Children are non-helper child pids; nil means the process tree could not
	// be read (an empty non-nil slice means it was read and holds none).
	Children []string
	// InFlight is the open tool marker's name; nil means no open tool marker.
	InFlight *string
}

// IsHelper reports whether a child's command line is one of the session's
// MCP / stdio / LSP helpers. Biased toward "not a helper": a helper read as a
// watcher costs one refusal, while a watcher read as a helper reaps a process
// that was still working.
func IsHelper(args string) bool {
	parts := strings.Fields(args)
	if len(parts) == 0 {
		return false
	}
	if strings.Contains(args, "--mcp-stdio") {
		return true
	}
	exe := filepath.Base(parts[0])
	if exe == "bun" && containsString(parts, "run") && containsString(parts, "--cwd") {
		cwd := ""
		if index := indexOfString(parts, "--cwd"); index+1 < len(parts) {
			cwd = parts[index+1]
		}
		trimmed := strings.TrimRight(cwd, "/")
		return strings.HasSuffix(trimmed, SupervisorMCPDirSuffix) &&
			strings.Contains(trimmed, "claude-supervisor")
	}
	if exe == "gopls" && len(parts) == 1 {
		return true
	}
	switch exe {
	case "uv", "uvx", "npm", "npx", "bun", "node":
	default:
		return false
	}
	if strings.Contains(args, "@playwright/mcp") ||
		strings.Contains(args, "@modelcontextprotocol/") {
		return true
	}
	for _, token := range parts {
		name := filepath.Base(token)
		if !strings.HasPrefix(name, "mcp-") && !strings.HasPrefix(name, "mcp-server-") {
			continue
		}
		if strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".mjs") ||
			strings.HasSuffix(name, ".cjs") || strings.HasSuffix(name, ".py") ||
			strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".sh") {
			continue
		}
		return true
	}
	return false
}

// IdleSeconds is the seconds since the registry last moved this session to
// `idle`, or ok=false when the record carries no usable stamp.
func IdleSeconds(rec map[string]any, now float64) (float64, bool) {
	stamp := rec["statusUpdatedAt"]
	if !truthy(stamp) {
		stamp = rec["updatedAt"]
	}
	value, ok := numberValue(stamp)
	if !ok {
		return 0, false
	}
	return math.Max(0, now-value/1000.0), true
}

// QuestionAgeSeconds is the seconds since the wrapper registered this park, or
// ok=false when it cannot be aged (the caller fails closed on it).
func QuestionAgeSeconds(question any, now float64) (float64, bool) {
	q, ok := question.(map[string]any)
	if !ok {
		return 0, false
	}
	raw, ok := q["requested_at"].(string)
	if !ok || raw == "" {
		return 0, false
	}
	stamp, ok := parseISO(raw)
	if !ok {
		return 0, false
	}
	return math.Max(0, now-float64(stamp.UnixNano())/1e9), true
}

// TranscriptPath is `~/.claude/projects/<escaped-cwd>/<sid>.jsonl` — both `/`
// and `.` munge to `-`.
func TranscriptPath(cwd, sessionID, projectsDir string) string {
	escaped := strings.ReplaceAll(cwd, "/", "-")
	escaped = strings.ReplaceAll(escaped, ".", "-")
	return filepath.Join(projectsDir, escaped, sessionID+".jsonl")
}

// StaleBusy reports whether a non-`idle` registry status is a stale claim, not
// a live turn: an idle wrapper record with no pending turn and no parked
// question, and no open tool marker.
func StaleBusy(wrapper map[string]any, inFlight *string) bool {
	if wrapper == nil {
		return false
	}
	if !pyEqual(wrapper["state"], "idle") {
		return false
	}
	if !isZero(wrapper["pending_turns"]) {
		return false
	}
	if truthy(wrapper["question"]) {
		return false
	}
	return inFlight == nil
}

// LeakedPendingTurn reports whether a non-zero `pending_turns` has outlived any
// plausible turn: an idle wrapper state, no parked question, a
// `last_event_age_seconds` past PendingTurnLeakSeconds, and no open tool marker.
func LeakedPendingTurn(wrapper map[string]any, inFlight *string) bool {
	if wrapper == nil {
		return false
	}
	pending, ok := intValue(wrapper["pending_turns"])
	if !ok || pending <= 0 {
		return false
	}
	if !pyEqual(wrapper["state"], "idle") {
		return false
	}
	if truthy(wrapper["question"]) {
		return false
	}
	age, ok := numberValue(wrapper["last_event_age_seconds"])
	if !ok {
		return false
	}
	if age < PendingTurnLeakSeconds {
		return false
	}
	return inFlight == nil
}

// Guard returns the first failing refusal token and its detail, or ok=true
// when the close may proceed. Order matters: identity, liveness, cheap state
// reads, then the watcher.
func Guard(rec map[string]any, r Readings) (token, detail string, ok bool) {
	pid, pidOK := intValue(rec["pid"])
	if !pidOK {
		return "ambiguous-pid", "the registry entry carries no integer pid", false
	}
	if !r.PidAlive {
		return "already-gone", "pid " + strconv.Itoa(pid) + " is not alive; nothing to reap", false
	}
	entrypoint := strings.TrimSpace(stringValue(rec["entrypoint"]))
	if entrypoint != "sdk-cli" {
		return "not-headless",
			"entrypoint is " + pyRepr(orNone(entrypoint)) +
				", not 'sdk-cli'; use close-worker.py", false
	}
	status := strings.TrimSpace(stringValue(rec["status"]))
	if status != "idle" && !StaleBusy(r.Wrapper, r.InFlight) {
		return "busy-target",
			"registry status is " + pyRepr(orNone(status)) + ", not 'idle'", false
	}
	var question any
	if r.Wrapper != nil {
		question = r.Wrapper["question"]
	}
	if truthy(question) {
		parkAge, ok := QuestionAgeSeconds(question, r.Now)
		if !ok {
			return "wrapper-busy",
				"a question is parked on the wrapper record and its requested_at cannot be aged",
				false
		}
		if parkAge < IdleFloorSeconds {
			return "wrapper-busy",
				"a question has been parked for " + strconv.Itoa(int(parkAge)) +
					"s < " + strconv.Itoa(int(IdleFloorSeconds)) + "s floor", false
		}
	} else {
		idle, ok := IdleSeconds(rec, r.Now)
		if !ok {
			return "not-idle-long-enough", "the entry carries no statusUpdatedAt/updatedAt", false
		}
		if idle < IdleFloorSeconds {
			return "not-idle-long-enough",
				"idle " + strconv.Itoa(int(idle)) + "s < " +
					strconv.Itoa(int(IdleFloorSeconds)) + "s floor", false
		}
	}
	if r.Wrapper == nil {
		return "wrapper-busy", "the wrapper record could not be read", false
	}
	if !pyEqual(r.Wrapper["state"], "idle") {
		return "wrapper-busy",
			"wrapper state " + pyRepr(r.Wrapper["state"]) + ", not 'idle'", false
	}
	if !isZero(r.Wrapper["pending_turns"]) && !LeakedPendingTurn(r.Wrapper, r.InFlight) {
		return "wrapper-busy",
			"wrapper pending_turns " + pyRepr(r.Wrapper["pending_turns"]) + ", expected 0", false
	}
	if !r.CardsReadable {
		return "gate-held", "the attention store could not be read; failing closed", false
	}
	if len(r.Cards) > 0 {
		return "gate-held",
			strconv.Itoa(len(r.Cards)) + " open attention card(s): " + pyStr(r.Cards[0]["item_id"]),
			false
	}
	if r.Children == nil {
		return "watcher-alive",
			"the process tree could not be read, so a background watcher cannot be ruled out",
			false
	}
	if len(r.Children) > 0 {
		return "watcher-alive",
			"non-helper child(ren) still running: " + strings.Join(r.Children, " "), false
	}
	return "", "", true
}

// containsString reports whether values holds target.
func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// indexOfString is the first index of target in values, or -1.
func indexOfString(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

// parseISO parses the ISO-8601 shapes Python's `datetime.fromisoformat` accepts
// for a park timestamp; a naive stamp is read as UTC.
func parseISO(raw string) (time.Time, bool) {
	value := strings.Replace(raw, "Z", "+00:00", 1)
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if stamp, err := time.Parse(layout, value); err == nil {
			return stamp.UTC(), true
		}
	}
	return time.Time{}, false
}

// numberValue reads a JSON number (json.Number, float64 or int) as a float.
func numberValue(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(t.String(), 64)
		return f, err == nil
	case float64:
		return t, true
	case int:
		return float64(t), true
	default:
		return 0, false
	}
}

// intValue reads a JSON integer (Python `isinstance(x, int)` — a float or a
// bool is not an int).
func intValue(v any) (int, bool) {
	switch t := v.(type) {
	case json.Number:
		raw := t.String()
		if strings.ContainsAny(raw, ".eE") {
			return 0, false
		}
		n, err := strconv.Atoi(raw)
		return n, err == nil
	case int:
		return t, true
	default:
		return 0, false
	}
}

// isZero is Python's `value == 0` for a JSON-decoded value.
func isZero(v any) bool {
	n, ok := numberValue(v)
	return ok && n == 0
}

// pyEqual is Python's `value == "idle"`.
func pyEqual(v any, target string) bool {
	s, ok := v.(string)
	return ok && s == target
}

// stringValue is Python's `value or ""` for a string field.
func stringValue(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

// orNone is Python's `value or "(none)"`.
func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// truthy is Python's truthiness for a JSON-decoded value.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		raw := t.String()
		if !strings.ContainsAny(raw, ".eE") {
			return raw != "0" && raw != "-0"
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return raw != ""
		}
		return f != 0
	case float64:
		return t != 0
	case map[string]any:
		return len(t) > 0
	case []any:
		return len(t) > 0
	default:
		return true
	}
}

// pyStr is Python's `"%s" % value`.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case int:
		return strconv.Itoa(t)
	default:
		return ""
	}
}

// pyRepr is Python's `repr(value)` for the shapes a registry/wrapper record
// carries.
func pyRepr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case string:
		return "'" + strings.ReplaceAll(t, "'", "\\'") + "'"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	default:
		return pyStr(v)
	}
}
