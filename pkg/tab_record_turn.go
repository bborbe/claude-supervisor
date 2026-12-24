// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The transcript is read from its tail in windows, bounded by these sizes.
//
// A turn's first user entry can sit well before the end of the transcript
// (tool results and assistant output follow it), so the read walks backwards
// over windows until the turn's prompt is resolved or the cap is reached — the
// same shape `pkg/menuguard`'s TurnPrompt uses.
const (
	tabTranscriptWindowBytes = 256 * 1024
	tabTranscriptMaxBytes    = 8 * 1024 * 1024
)

// machineMessagePrefixes are the prefixes of a prompt the harness or another
// program injected into a session rather than the operator typing it.
//
// They mirror `pkg/menuguard`'s transparent and round prefix lists (that package
// imports the root package through fleetboard, so the root package cannot import
// it) and add the hook-text and board-answer forms the record writer sees in a
// turn-starting prompt.
var machineMessagePrefixes = []string{
	"<task-notification>",
	"<system-reminder>",
	"<command-name>",
	"<command-message>",
	"<local-command-",
	"<user-prompt-submit-hook>",
	"<cross-session-message",
	"Another Claude session sent a message",
	"Fleet wake:",
	"attention gate:",
	"Parked gate wake:",
	"Stop hook feedback:",
	"(Reload of ",
	"Operator answer, via attention board",
	"This session is being continued",
	"[Request interrupted",
}

// IsMachineMessagePrompt reports whether a turn-starting prompt was injected by
// the harness or another program rather than typed by the operator.
func IsMachineMessagePrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range machineMessagePrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// transcriptUserEntry is one user-role prompt of a transcript: a typed message,
// an injected message, or a queued command the harness delivered.
type transcriptUserEntry struct {
	ts       time.Time
	promptID string
	text     string
}

// TabTurnIsMachineMessage reports whether the turn that ended at closeTS was
// started by a machine message.
//
// The transcript groups one turn's user entries under a `promptId`: the FIRST
// user entry carrying the turn's `promptId` is the prompt that started it (the
// operator's message, or the machine message the harness injected). A turn that
// carries no `promptId` falls back to the newest prompt at or before closeTS.
//
// An unreadable or missing transcript answers false, which keeps the pre-fix
// behaviour: the close stands.
func TabTurnIsMachineMessage(transcriptPath string, closeTS time.Time) bool {
	entries := readTranscriptUserEntries(transcriptPath, closeTS)
	if len(entries) == 0 {
		return false
	}
	// entries is newest-first. The first entry carrying a promptId anchors the
	// turn; the earliest entry of that same promptId is the turn-starting prompt.
	// A queued_command attachment carries no promptId and can arrive mid-turn
	// (newer than the anchor), so empty-promptId entries are skipped rather than
	// read as the turn's first prompt.
	anchor := ""
	for _, entry := range entries {
		if entry.promptID != "" {
			anchor = entry.promptID
			break
		}
	}
	if anchor == "" {
		return IsMachineMessagePrompt(entries[0].text)
	}
	start := ""
	found := false
	for _, entry := range entries {
		if entry.promptID == "" {
			continue
		}
		if entry.promptID != anchor {
			break
		}
		start = entry.text
		found = true
	}
	if !found {
		return IsMachineMessagePrompt(entries[0].text)
	}
	return IsMachineMessagePrompt(start)
}

// turnIsMachineMessage reports whether the turn that produced the close was
// started by a machine message.
//
// It reads the transcript only for a supersede-by-idle close: an envelope close
// carries its own `forward: false` marker and every other close is a legitimate
// ending. The transcript path comes from the open line; when it carried none it
// is derived from the session's registered cwd.
func (w *TabRecordWriter) turnIsMachineMessage(
	ctx context.Context,
	sessionID string,
	close *TabCloseLine,
) bool {
	if close == nil || close.TS == 0 {
		return false
	}
	if close.ClosedBy != "SupersededByNewItem" || close.SupersededKind != "idle" {
		return false
	}
	path := close.Transcript
	if path == "" && w.registry != nil {
		cwd, err := w.registry.Cwd(ctx, sessionID)
		if err == nil && cwd != nil && *cwd != "" {
			path = tabTranscriptPathForCwd(*cwd, sessionID)
		}
	}
	if path == "" {
		return false
	}
	closeTS := time.Unix(0, int64(close.TS*float64(time.Second))).UTC()
	return TabTurnIsMachineMessage(path, closeTS)
}

// tabProjectsDir is the Claude projects root the transcripts live under.
func tabProjectsDir() string {
	if value := os.Getenv("CLAUDE_PROJECTS_DIR"); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// tabTranscriptPathForCwd derives the transcript path from a session's cwd:
// `~/.claude/projects/<escaped-cwd>/<sid>.jsonl` (both `/` and `.` munge to `-`),
// with a `*/<sid>.jsonl` glob fallback.
func tabTranscriptPathForCwd(cwd, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	dir := tabProjectsDir()
	if dir == "" {
		return ""
	}
	if cwd != "" {
		slug := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
		path := filepath.Join(dir, slug, sessionID+".jsonl")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*", sessionID+".jsonl"))
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

// readTranscriptUserEntries returns the user-role prompts at or before closeTS,
// newest first, read from the transcript tail.
func readTranscriptUserEntries(transcriptPath string, closeTS time.Time) []transcriptUserEntry {
	if transcriptPath == "" {
		return nil
	}
	info, err := os.Stat(transcriptPath)
	if err != nil || info.IsDir() {
		return nil
	}
	file, err := os.Open(transcriptPath)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()

	end := info.Size()
	var carry []byte
	var read int64
	var entries []transcriptUserEntry
	for end > 0 && read < tabTranscriptMaxBytes {
		start := end - tabTranscriptWindowBytes
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := file.ReadAt(chunk, start); err != nil && err != io.EOF {
			return entries
		}
		read += int64(len(chunk))
		if len(carry) > 0 {
			chunk = append(chunk, carry...)
		}
		lines := bytes.Split(chunk, []byte("\n"))
		if start > 0 && len(lines) > 0 {
			carry = append([]byte(nil), lines[0]...)
			lines = lines[1:]
		} else {
			carry = nil
		}
		for i := len(lines) - 1; i >= 0; i-- {
			entry, ok := transcriptUserEntryFromLine(lines[i])
			if !ok || entry.ts.After(closeTS) {
				continue
			}
			entries = append(entries, entry)
		}
		end = start
		if turnPromptResolved(entries) {
			break
		}
	}
	return entries
}

// turnPromptResolved reports whether the backwards scan has seen the turn's
// prompt group end: an anchor promptId and an earlier entry with a different
// promptId.
func turnPromptResolved(entries []transcriptUserEntry) bool {
	anchor := ""
	for _, entry := range entries {
		if entry.promptID == "" {
			continue
		}
		if anchor == "" {
			anchor = entry.promptID
			continue
		}
		if entry.promptID != anchor {
			return true
		}
	}
	return false
}

// transcriptUserEntryFromLine decodes one transcript line into a user-role
// prompt, or reports false when the line is not one.
func transcriptUserEntryFromLine(line []byte) (transcriptUserEntry, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return transcriptUserEntry{}, false
	}
	var record struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		PromptID  string `json:"promptId"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Attachment struct {
			Type   string          `json:"type"`
			Prompt json.RawMessage `json:"prompt"`
		} `json:"attachment"`
	}
	if err := json.Unmarshal(line, &record); err != nil {
		return transcriptUserEntry{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, record.Timestamp)
	if err != nil {
		return transcriptUserEntry{}, false
	}
	switch record.Type {
	case "user":
		text, ok := transcriptUserText(record.Message.Content)
		if !ok || strings.TrimSpace(text) == "" {
			return transcriptUserEntry{}, false
		}
		return transcriptUserEntry{ts: ts, promptID: record.PromptID, text: text}, true
	case "attachment":
		if record.Attachment.Type != "queued_command" {
			return transcriptUserEntry{}, false
		}
		text, ok := transcriptUserText(record.Attachment.Prompt)
		if !ok || strings.TrimSpace(text) == "" {
			return transcriptUserEntry{}, false
		}
		return transcriptUserEntry{ts: ts, text: text}, true
	default:
		return transcriptUserEntry{}, false
	}
}

// transcriptUserText extracts the text of a message content: a plain string, or
// a block list with no tool_result block (a tool result is not a prompt).
func transcriptUserText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, true
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", false
	}
	for _, block := range blocks {
		if block.Type == "tool_result" {
			return "", false
		}
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "\n"), true
}
