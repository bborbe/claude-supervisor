// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package stuckidle is the Go port of `scripts/stuck-idle.py`: the decision
// whether a headless worker is IDLE WITH NO WAIT — and it never acts on it.
//
// Three conjuncts, all required:
//
//  1. the transcript has not moved for two consecutive rounds;
//  2. no tool call is in flight;
//  3. the session declared no wait.
//
// Every conjunct is a separate read because each has its own false positive.
// Transcript age alone flags a worker mid-analysis that has not written yet —
// hence (2). A frozen transcript with a declared wait is a healthy park — hence
// (3). Dropping either turns this into a restarter that kills working sessions.
//
// The package decides nothing about the remedy. It prints a verdict; the ladder is
// `claude-wrapper stuck-heal` and the caller is the fleet round.
package stuckidle

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// TailBytes is how much of the transcript tail is parsed.
const TailBytes = 256 * 1024

// UnchangedRoundsRequired is the number of consecutive unchanged rounds a stuck
// verdict needs.
const UnchangedRoundsRequired = 2

// The wait markers the fleet writes into a task's `# Progress` and its closer.
var waitMarkers = []string{"🟡 WAITING", "⏰ Ends:"}

// The three verdicts.
const (
	// VerdictStuck is idle with no wait, on the second unchanged round.
	VerdictStuck = "stuck"
	// VerdictNotStuck is any conjunct failing.
	VerdictNotStuck = "not-stuck"
	// VerdictUnverifiable is a probe that could not run — never `not-stuck`.
	VerdictUnverifiable = "unverifiable"
)

// WaitWindow is how many trailing lines of a task file are scanned for a wait.
const WaitWindow = 40

// ResolveTranscript returns the session's transcript path, or "" when no file
// carries the id.
//
// The exact basename is the only safe match: a prefix match would pick whichever
// sibling the shell expanded first. A RESUMED session has one transcript per
// project dir it ran in, and the live one is the newest — returning "" on that tie
// makes every resumed worker read `unverifiable` for ever.
func ResolveTranscript(sessionID, projectsRoot string) string {
	root := projectsRoot
	if root == "" {
		root = expandUser("~/.claude/projects")
	}
	matches, err := filepath.Glob(filepath.Join(root, "*", sessionID+".jsonl"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	// A plain max scan on nanosecond mtimes: two transcripts of a resumed session
	// can be written within the same second, and a second-precise or unstable
	// comparison would pick between them arbitrarily.
	best, bestTime := matches[0], modTimeNano(matches[0])
	for _, candidate := range matches[1:] {
		if when := modTimeNano(candidate); when > bestTime {
			best, bestTime = candidate, when
		}
	}
	return best
}

// TranscriptMTime returns the transcript's mtime in epoch seconds, and whether it
// could be read.
func TranscriptMTime(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return info.ModTime().Unix(), true
}

// InFlightTool returns the name of the LAST tool call with no matching result, or
// "" when nothing is in flight.
//
// "In flight" means the last call, not any unmatched one: an interrupted call
// leaves an unmatched tool_use behind and the conversation carries on, so a scan
// that reports any of them names a call the worker abandoned.
func InFlightTool(path string) string {
	pending := pendingCalls(path)
	if len(pending) == 0 {
		return ""
	}
	return pending[len(pending)-1].name
}

// DeclaredWait reports whether the task's own tail declares a wait the fleet
// should leave alone, and whether the task file could be read at all.
//
// The second return is the distinction that matters: an unreadable task file
// proves nothing about whether a wait was declared, and reading it as "no wait"
// would resume a worker that is legitimately parked.
func DeclaredWait(taskFile string) (declared bool, readable bool) {
	body, err := os.ReadFile(taskFile)
	if err != nil {
		return false, false
	}
	lines := splitLines(string(body))
	tail := lines
	if len(tail) > WaitWindow {
		tail = tail[len(tail)-WaitWindow:]
	}
	joined := strings.Join(tail, "\n")
	for _, marker := range waitMarkers {
		if strings.Contains(joined, marker) {
			return true, true
		}
	}
	return false, true
}

// UnchangedRounds is how many rounds the transcript has read the same — 2 when it
// matches the previous reading, else 1.
//
// One definition, called by Decide and by the render: the rule that decides the
// verdict and the number printed beside it must not be computed twice.
func UnchangedRounds(mtime int64, haveMTime bool, previous *int64) int {
	if haveMTime && previous != nil && *previous == mtime {
		return UnchangedRoundsRequired
	}
	return 1
}

// Decide is the verdict, as a table — every conjunct required.
//
// An unreadable transcript (`haveMTime` false) or an unreadable task file is
// `unverifiable`: an unreadable probe and a clean one must never render the same.
func Decide(mtime int64, haveMTime bool, previous *int64, inFlight string, waitDeclared, waitReadable bool) string {
	if !haveMTime || !waitReadable {
		return VerdictUnverifiable
	}
	if UnchangedRounds(mtime, haveMTime, previous) < UnchangedRoundsRequired {
		return VerdictNotStuck
	}
	if inFlight != "" {
		return VerdictNotStuck
	}
	if waitDeclared {
		return VerdictNotStuck
	}
	return VerdictStuck
}

// pendingCall is one tool call still running.
type pendingCall struct {
	id   string
	name string
}

// pendingCalls returns the calls still running, in call order.
func pendingCalls(path string) []pendingCall {
	var pending []pendingCall
	for _, rec := range records(path) {
		message, ok := rec["message"].(map[string]any)
		if !ok {
			continue
		}
		content, ok := message["content"].([]any)
		if !ok {
			continue
		}
		for _, raw := range content {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch block["type"] {
			case "tool_use":
				pending = append(pending, pendingCall{
					id:   stringOf(block["id"]),
					name: nameOrTool(block["name"]),
				})
			case "tool_result":
				pending = applyResult(pending, block)
			}
		}
	}
	return pending
}

// applyResult clears the call a result answers.
//
// A SET keyed by id, never "the next result clears the last call": two calls in
// flight answer out of order, so clearing on arrival reports the survivor finished
// while it is still running.
//
// A record with no `tool_use_id` predates the field, and there the repo's own rule
// applies — the conversation moved past every earlier call, so an unmatched one
// before this result is ABANDONED, not running.
func applyResult(pending []pendingCall, block map[string]any) []pendingCall {
	resultID := stringOf(block["tool_use_id"])
	if resultID == "" {
		return nil
	}
	kept := pending[:0]
	for _, call := range pending {
		if call.id != resultID {
			kept = append(kept, call)
		}
	}
	return kept
}

// records parses the transcript's tail, skipping lines that do not parse.
//
// A JSONL file can end mid-write, and a half-written last line is a normal read
// rather than a corrupt file — dropping it is the honest handling.
func records(path string) []map[string]any {
	body, err := readTail(path, TailBytes)
	if err != nil {
		return nil
	}
	out := make([]map[string]any, 0, 64)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec != nil {
			out = append(out, rec)
		}
	}
	return out
}

// readTail returns the last maxBytes of a file.
//
// A SectionReader rather than one `Read`: a single Read may return fewer bytes
// than the buffer holds, and the transcript is being written while it is read —
// a short tail could drop the `tool_result` that proves a call finished, and the
// call would then read as in flight.
func readTail(path string, maxBytes int64) ([]byte, error) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()
	info, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	offset := int64(0)
	if info.Size() > maxBytes {
		offset = info.Size() - maxBytes
	}
	return io.ReadAll(io.NewSectionReader(handle, offset, info.Size()-offset))
}

// splitLines splits text the way Python's `str.splitlines` does for the three
// terminators a file actually carries.
//
// The trailing empty element a final newline leaves is DROPPED: keeping it would
// make the 40-line wait window 39 real lines plus one empty string, and a wait
// marker exactly 40 lines from the end would be missed — turning a legitimately
// parked worker into `stuck`.
func splitLines(text string) []string {
	normalised := strings.ReplaceAll(text, "\r\n", "\n")
	normalised = strings.ReplaceAll(normalised, "\r", "\n")
	lines := strings.Split(normalised, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}

// stringOf returns a JSON string value, or "" for anything else.
func stringOf(value any) string {
	s, _ := value.(string)
	return s
}

// nameOrTool returns the call's name, or "tool" when the record carries none.
func nameOrTool(value any) string {
	if s, ok := value.(string); ok && s != "" {
		return s
	}
	return "tool"
}

// modTimeNano returns a file's mtime in nanoseconds, or 0 when it cannot be read.
func modTimeNano(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixNano()
}

// expandUser resolves a leading `~` the way `os.path.expanduser` does.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
