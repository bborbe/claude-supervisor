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
	"strconv"
	"strings"
	"time"
)

// The transcript is read from its tail in windows, bounded by these sizes.
var (
	// tabPromptWindow is how far around a close's timestamp its prompt entry may
	// lie. The hook writes the close line before the harness writes the user
	// entry, so the entry can be slightly after the close (measured: 21 % of
	// closes had their entry only within 2 s AFTER the close).
	tabPromptWindow = 3 * time.Second
	// tabTranscriptWindowBytes is one read chunk of the transcript tail.
	tabTranscriptWindowBytes = 256 * 1024
	// tabTranscriptMaxBytes bounds how far back the read walks looking for the
	// window. A close whose prompt entry lies beyond it is undecidable.
	tabTranscriptMaxBytes = 8 * 1024 * 1024
)

// tabPromptKindCacheMax bounds the per-close classification cache on the writer.
const tabPromptKindCacheMax = 1024

// TabPromptKind is what the transcript says about the prompt at a close.
type TabPromptKind string

const (
	// TabPromptMachine is a prompt the harness or another program injected.
	TabPromptMachine TabPromptKind = "machine"
	// TabPromptOperator is a prompt the operator typed.
	TabPromptOperator TabPromptKind = "operator"
	// TabPromptUndecidable is a close whose prompt entry lies outside the
	// transcript reach: neither a machine message nor an operator prompt is
	// proven, so the close must not end the question.
	TabPromptUndecidable TabPromptKind = "undecidable"
)

// machineMessagePrefixes are the prefixes of a prompt the harness or another
// program injected into a session rather than the operator typing it.
//
// They mirror `pkg/menuguard`'s transparent and round prefix lists (that package
// imports the root package through fleetboard, so the root package cannot import
// it) and add the hook-text forms the record writer sees in a turn-starting
// prompt. A board-delivered operator answer ("Operator answer, via attention
// board: …") is NOT listed: that prompt IS the operator's answer and must end
// its question.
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
	"This session is being continued",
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

// TabPromptKindAt classifies the prompt at closeTS from the transcript entries
// within `tabPromptWindow` on either side of it.
//
// The transcript groups one turn's user entries under a `promptId`: the FIRST
// user entry carrying the turn's `promptId` is the prompt that started it (the
// operator's message, or the machine message the harness injected). A turn that
// carries no `promptId` falls back to the newest entry in the window.
//
// A missing or unreadable transcript, or a close whose prompt entry lies beyond
// the transcript reach, is TabPromptUndecidable — the close must not end the
// question on a guess.
func TabPromptKindAt(transcriptPath string, closeTS time.Time) TabPromptKind {
	entries := readTranscriptEntriesAround(transcriptPath, closeTS)
	if len(entries) == 0 {
		return TabPromptUndecidable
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
		return promptKindOf(entries[0].text)
	}
	start := entries[0].text
	for _, entry := range entries {
		if entry.promptID == "" {
			continue
		}
		if entry.promptID != anchor {
			break
		}
		start = entry.text
	}
	return promptKindOf(start)
}

// promptKindOf maps a prompt's text onto its kind.
func promptKindOf(text string) TabPromptKind {
	if IsMachineMessagePrompt(text) {
		return TabPromptMachine
	}
	return TabPromptOperator
}

// promptKindFunc returns the classifier ReadTabQuestionState calls at each
// close's timestamp, with its result cached per close line so a refresh does
// not re-read the transcript for the same close. The transcript path comes from
// the question's open line; when it carried none it is derived from the
// session's registered cwd. A missing transcript answers TabPromptOperator,
// which keeps the pre-fix behaviour: the close stands.
func (w *TabRecordWriter) promptKindFunc(ctx context.Context, sessionID string) PromptKindFunc {
	return func(transcript string, closeTS time.Time) TabPromptKind {
		path := transcript
		if path == "" && w.registry != nil {
			cwd, err := w.registry.Cwd(ctx, sessionID)
			if err == nil && cwd != nil && *cwd != "" {
				path = tabTranscriptPathForCwd(*cwd, sessionID)
			}
		}
		if path == "" {
			return TabPromptOperator
		}
		key := path + "|" + strconv.FormatInt(closeTS.UnixNano(), 10)
		w.mutex.Lock()
		if kind, ok := w.promptKinds[key]; ok {
			w.mutex.Unlock()
			return kind
		}
		w.mutex.Unlock()
		kind := TabPromptKindAt(path, closeTS)
		if kind == TabPromptUndecidable {
			// Not cached: the harness may write the prompt entry moments after
			// the close, and the next refresh must see it.
			return kind
		}
		w.mutex.Lock()
		if w.promptKinds == nil {
			w.promptKinds = map[string]TabPromptKind{}
		}
		if len(w.promptKinds) >= tabPromptKindCacheMax {
			w.promptKinds = map[string]TabPromptKind{}
		}
		w.promptKinds[key] = kind
		w.mutex.Unlock()
		return kind
	}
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

// tabSafeSessionID reports whether a session id can be used as a filename
// component and a glob literal.
func tabSafeSessionID(sessionID string) bool {
	if sessionID == "" || sessionID == "." || sessionID == ".." {
		return false
	}
	return !strings.ContainsAny(sessionID, `/\*?[]`)
}

// tabTranscriptPathForCwd derives the transcript path from a session's cwd:
// `~/.claude/projects/<escaped-cwd>/<sid>.jsonl` (both `/` and `.` munge to `-`),
// with a `*/<sid>.jsonl` glob fallback.
func tabTranscriptPathForCwd(cwd, sessionID string) string {
	if !tabSafeSessionID(sessionID) {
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

// readTranscriptEntriesAround returns the user-role prompts whose timestamp
// lies within `tabPromptWindow` of closeTS, newest first, read from the
// transcript tail. It walks backwards in chunks and stops once it has passed
// the window or reached the cap.
func readTranscriptEntriesAround(
	transcriptPath string,
	closeTS time.Time,
) []transcriptUserEntry {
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

	from := closeTS.Add(-tabPromptWindow)
	to := closeTS.Add(tabPromptWindow)
	end := info.Size()
	var carry []byte
	var read int64
	var entries []transcriptUserEntry
	for end > 0 && read < int64(tabTranscriptMaxBytes) {
		start := end - int64(tabTranscriptWindowBytes)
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
		passed := false
		for i := len(lines) - 1; i >= 0; i-- {
			entry, ok := transcriptUserEntryFromLine(lines[i])
			if !ok {
				continue
			}
			if entry.ts.After(to) {
				continue
			}
			if entry.ts.Before(from) {
				passed = true
				continue
			}
			entries = append(entries, entry)
		}
		if passed || len(entries) > 0 {
			break
		}
		end = start
	}
	return entries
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
