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

// The transcript is read from its tail, bounded by these sizes.
var (
	// tabPromptWindow is how far around a prompt-time close its prompt entry may
	// lie. The hook writes the close line before the harness writes the user
	// entry, so the entry can be slightly after the close (measured: 21 % of
	// closes had their entry only within 2 s AFTER the close).
	tabPromptWindow = 3 * time.Second
	// tabTranscriptMaxBytes bounds how much of the transcript tail is loaded.
	// A close whose prompt entry lies beyond it is undecidable.
	tabTranscriptMaxBytes = 8 * 1024 * 1024
)

// tabPromptKindCacheMax bounds the per-close classification cache on the writer.
const tabPromptKindCacheMax = 1024

// tabUndecidableCacheAge is how old a close must be before an undecidable
// classification is cached. A late-written prompt entry arrives within seconds
// of the close; an old close with no entry in reach stays undecidable, and
// caching it keeps a cold start from re-reading the transcript per close.
var tabUndecidableCacheAge = 60 * time.Second

// tabLoadTranscriptTail reads the last `tabTranscriptMaxBytes` of a transcript,
// dropping a leading partial line when it truncated. It is a package var so a
// test can count the reads.
var tabLoadTranscriptTail = func(transcriptPath string) []byte {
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
	start := info.Size() - int64(tabTranscriptMaxBytes)
	if start < 0 {
		start = 0
	}
	buf := make([]byte, info.Size()-start)
	if _, err := file.ReadAt(buf, start); err != nil && err != io.EOF {
		return nil
	}
	if start > 0 {
		index := bytes.IndexByte(buf, '\n')
		if index < 0 {
			return nil
		}
		buf = buf[index+1:]
	}
	return buf
}

// TabPromptKind is what the transcript says about the prompt at a close.
type TabPromptKind string

const (
	// TabPromptMachine is a prompt the harness or another program injected.
	TabPromptMachine TabPromptKind = "machine"
	// TabPromptOperator is a prompt the operator typed.
	TabPromptOperator TabPromptKind = "operator"
	// TabPromptUndecidable is a close whose prompt entry is not in reach:
	// neither a machine message nor an operator prompt is proven, so the close
	// must not end the question.
	TabPromptUndecidable TabPromptKind = "undecidable"
)

// TabPromptShape tells the classifier which close shape it is classifying.
//
// A `UserPromptSubmit` close is written at the prompt time, so its prompt entry
// lies within `tabPromptWindow` of the close (before or after). A
// `SupersededByNewItem` close is written at the Stop, at the end of the turn,
// so its turn-starting prompt lies at or before the close — a window around
// the close would miss it.
type TabPromptShape string

const (
	// TabPromptAtClose classifies a prompt-time close (a window around the close).
	TabPromptAtClose TabPromptShape = "at-close"
	// TabPromptBeforeClose classifies a turn-end close (the last prompt at or
	// before the close).
	TabPromptBeforeClose TabPromptShape = "before-close"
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

// transcriptTailData is the parsed user entries of a transcript's tail, newest
// first, loaded once per refresh and shared by every close classified in it.
type transcriptTailData struct {
	path    string
	entries []transcriptUserEntry
	ok      bool
}

// loadTranscriptTail reads and parses the transcript tail once.
func loadTranscriptTail(transcriptPath string) *transcriptTailData {
	tail := &transcriptTailData{path: transcriptPath}
	if transcriptPath == "" {
		return tail
	}
	data := tabLoadTranscriptTail(transcriptPath)
	if len(data) == 0 {
		return tail
	}
	// Walk the tail backwards without splitting it into a slice of every line:
	// an 8 MiB transcript is mostly assistant and tool lines that are not user
	// prompts, and the old split allocated a slice entry per line before the
	// decoder could reject them.
	for end := len(data); end > 0; {
		newline := bytes.LastIndexByte(data[:end], '\n')
		start := 0
		if newline >= 0 {
			start = newline + 1
		}
		entry, ok := transcriptUserEntryFromLine(data[start:end])
		if ok {
			tail.entries = append(tail.entries, entry)
		}
		if newline < 0 {
			break
		}
		end = newline
	}
	tail.ok = true
	return tail
}

// TabPromptKindAt classifies the prompt of a prompt-time close (a
// `UserPromptSubmit` close): the prompt entry lies within `tabPromptWindow` of
// the close. The entry nearest the close anchors the turn; the earliest entry
// of its `promptId` group is the turn-starting prompt.
func TabPromptKindAt(transcriptPath string, closeTS time.Time) TabPromptKind {
	return classifyPromptAtClose(loadTranscriptTail(transcriptPath), closeTS)
}

// TabPromptKindBeforeClose classifies the prompt of a turn-end close (a
// `SupersededByNewItem` close): the turn-starting prompt is the newest prompt
// at or before the close.
func TabPromptKindBeforeClose(transcriptPath string, closeTS time.Time) TabPromptKind {
	return classifyPromptBeforeClose(loadTranscriptTail(transcriptPath), closeTS)
}

// classifyPromptAtClose classifies a prompt-time close from the parsed tail.
func classifyPromptAtClose(tail *transcriptTailData, closeTS time.Time) TabPromptKind {
	if tail == nil || !tail.ok || len(tail.entries) == 0 {
		return TabPromptUndecidable
	}
	from := closeTS.Add(-tabPromptWindow)
	to := closeTS.Add(tabPromptWindow)
	// The entry nearest the close anchors the turn; an entry carrying a
	// promptId is preferred over a promptId-less queued_command attachment that
	// arrived mid-turn.
	best := -1
	var bestDist time.Duration
	bestAny := -1
	var bestAnyDist time.Duration
	for i, entry := range tail.entries {
		if entry.ts.Before(from) || entry.ts.After(to) {
			continue
		}
		dist := entry.ts.Sub(closeTS)
		if dist < 0 {
			dist = -dist
		}
		if bestAny < 0 || dist < bestAnyDist {
			bestAny, bestAnyDist = i, dist
		}
		if entry.promptID != "" && (best < 0 || dist < bestDist) {
			best, bestDist = i, dist
		}
	}
	if best < 0 {
		best = bestAny
	}
	if best < 0 {
		return TabPromptUndecidable
	}
	anchor := tail.entries[best].promptID
	if anchor == "" {
		return promptKindOf(tail.entries[best].text)
	}
	return promptKindOf(tailGroupFirstText(tail.entries, best, anchor))
}

// classifyPromptBeforeClose classifies a turn-end close from the parsed tail.
func classifyPromptBeforeClose(tail *transcriptTailData, closeTS time.Time) TabPromptKind {
	if tail == nil || !tail.ok || len(tail.entries) == 0 {
		return TabPromptUndecidable
	}
	anchor := ""
	anchorIndex := -1
	for i, entry := range tail.entries {
		if entry.ts.After(closeTS) {
			continue
		}
		if entry.promptID != "" {
			anchor, anchorIndex = entry.promptID, i
			break
		}
	}
	if anchorIndex < 0 {
		// No entry carries a promptId: the newest entry at or before the close.
		for _, entry := range tail.entries {
			if entry.ts.After(closeTS) {
				continue
			}
			return promptKindOf(entry.text)
		}
		return TabPromptUndecidable
	}
	return promptKindOf(tailGroupFirstText(tail.entries, anchorIndex, anchor))
}

// tailGroupFirstText returns the text of the earliest entry of the anchor's
// promptId group (entries is newest-first, the anchor at anchorIndex). Entries
// with no promptId (a mid-turn queued_command attachment) are skipped.
func tailGroupFirstText(entries []transcriptUserEntry, anchorIndex int, anchor string) string {
	start := entries[anchorIndex].text
	for i := anchorIndex; i < len(entries); i++ {
		entry := entries[i]
		if entry.promptID == "" {
			continue
		}
		if entry.promptID != anchor {
			break
		}
		start = entry.text
	}
	return start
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
// not re-read the transcript for the same close. One refresh loads the
// transcript tail at most once and answers every close of that refresh from it.
// The transcript path comes from the question's open line; when it carried none
// it is derived from the session's registered cwd. A missing transcript answers
// TabPromptOperator, which keeps the pre-fix behaviour: the close stands.
func (w *TabRecordWriter) promptKindFunc(ctx context.Context, sessionID string) PromptKindFunc {
	var tail *transcriptTailData
	return func(transcript string, closeTS time.Time, shape TabPromptShape) TabPromptKind {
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
		key := path + "|" + strconv.FormatInt(closeTS.UnixNano(), 10) + "|" + string(shape)
		w.mutex.Lock()
		if kind, ok := w.promptKinds[key]; ok {
			w.mutex.Unlock()
			return kind
		}
		w.mutex.Unlock()
		if tail == nil || tail.path != path {
			tail = loadTranscriptTail(path)
		}
		var kind TabPromptKind
		if shape == TabPromptBeforeClose {
			kind = classifyPromptBeforeClose(tail, closeTS)
		} else {
			kind = classifyPromptAtClose(tail, closeTS)
		}
		if kind == TabPromptUndecidable && time.Since(closeTS) < tabUndecidableCacheAge {
			// A late-written prompt entry may still arrive; do not cache this.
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

// transcriptUserEntryFromLine decodes one transcript line into a user-role
// prompt, or reports false when the line is not one.
func transcriptUserEntryFromLine(line []byte) (transcriptUserEntry, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return transcriptUserEntry{}, false
	}
	// Only `user` and `attachment` lines can carry a prompt. Checking the raw
	// bytes first skips the JSON decode for the assistant, progress and system
	// lines that make up most of an 8 MiB transcript tail.
	if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"attachment"`)) {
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
