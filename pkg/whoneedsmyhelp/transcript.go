// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// tailWindows are the widening transcript tail windows, largest last.
var tailWindows = []int64{200000, 2000000, 20000000}

// compactionMarkers mark a trailing compaction/recap notice.
var compactionMarkers = []string{"⮾ Compacted", "Compacted while idle"}

// stateTokens are the panel state glyphs a condensed closer carries inline.
var stateTokens = []string{"🟢", "🟡", "🔴", "🔵", "⚪"}

// noDecision is what a resume block's `Open decision:` reads when empty.
var noDecision = []string{"", "none", "nothing", "n/a", "-"}

// recentAssistantTexts returns the last 8 assistant text blocks, oldest first.
func (e *engine) recentAssistantTexts(rec Record) []string {
	if cached, ok := e.blocksCache[rec.SessionID]; ok {
		return cached
	}
	blocks := e.readRecentAssistantTexts(rec, 8)
	e.blocksCache[rec.SessionID] = blocks
	return blocks
}

// lastAssistantText returns the transcript's last assistant text block, or "".
func (e *engine) lastAssistantText(rec Record) string {
	blocks := e.recentAssistantTexts(rec)
	if len(blocks) == 0 {
		return ""
	}
	return blocks[len(blocks)-1]
}

// readRecentAssistantTexts reads the tail window that first holds assistant text.
func (e *engine) readRecentAssistantTexts(rec Record, limit int) []string {
	path := rec.Transcript
	if path == "" {
		path = e.transcriptPath(rec.SessionID)
	}
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	for _, window := range tailWindows {
		offset := size - window
		if offset < 0 {
			offset = 0
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
		data, err := io.ReadAll(file)
		if err != nil {
			return nil
		}
		blocks := assistantTextBlocks(strings.ToValidUTF8(string(data), "�"))
		if len(blocks) > 0 || window >= size {
			if limit > 0 && len(blocks) > limit {
				blocks = blocks[len(blocks)-limit:]
			}
			return blocks
		}
	}
	return nil
}

// assistantTextBlocks extracts every assistant text block from JSONL lines.
func assistantTextBlocks(text string) []string {
	blocks := make([]string, 0)
	for _, line := range pySplitLines(text) {
		if !strings.Contains(line, `"type":"assistant"`) &&
			!strings.Contains(line, `"type": "assistant"`) {
			continue
		}
		var parsed struct {
			Message struct {
				Content []json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			continue
		}
		for _, raw := range parsed.Message.Content {
			var block map[string]any
			if err := json.Unmarshal(raw, &block); err != nil || block == nil {
				continue
			}
			if kind, _ := block["type"].(string); kind != "text" {
				continue
			}
			if body, ok := block["text"].(string); ok {
				blocks = append(blocks, body)
			}
		}
	}
	return blocks
}

// transcriptPath resolves the session's transcript file, or "".
func (e *engine) transcriptPath(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if e.pathSeen[sessionID] {
		return e.pathCache[sessionID]
	}
	path := ""
	for _, project := range globEntries(e.cfg.ProjectsDir) {
		info, err := os.Stat(project)
		if err != nil || !info.IsDir() {
			continue
		}
		candidate := filepath.Join(project, sessionID+".jsonl")
		if _, err := os.Stat(candidate); err == nil {
			path = candidate
			break
		}
	}
	e.pathSeen[sessionID] = true
	e.pathCache[sessionID] = path
	return path
}

// isNonAnswer reports a trailing compaction/recap notice rather than an answer.
func isNonAnswer(block string) bool {
	body := strings.TrimSpace(block)
	if body == "" {
		return true
	}
	for _, line := range pySplitLines(body) {
		stripped := strings.TrimSpace(line)
		if stripped == "" {
			continue
		}
		if strings.HasPrefix(stripped, "recap:") {
			continue
		}
		matched := false
		for _, marker := range compactionMarkers {
			if strings.Contains(stripped, marker) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// closerFromTranscript returns the newest closer line in the last blocks.
func (e *engine) closerFromTranscript(rec Record) string {
	final := e.lastAssistantText(rec)
	if !isNonAnswer(final) {
		if got := closerLine(final); got != "" {
			return got
		}
	}
	blocks := e.recentAssistantTexts(rec)
	for i := len(blocks) - 1; i >= 0; i-- {
		if isNonAnswer(blocks[i]) {
			continue
		}
		if got := closerLine(blocks[i]); got != "" {
			return got
		}
	}
	return ""
}

// closerLine returns the closer a single assistant block renders, or "".
func closerLine(block string) string {
	lines := make([]string, 0)
	for _, line := range pySplitLines(block) {
		if stripped := strings.TrimSpace(line); stripped != "" {
			lines = append(lines, stripped)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "👤 You:") {
			parts := strings.SplitN(lines[i], ":", 2)
			return NormalizeCloser(parts[1])
		}
	}
	if resume := resumeCloser(block); resume != "" {
		return resume
	}
	return panelCloser(block)
}

// resumeCloser reads a post-compact resume block's Open decision.
func resumeCloser(block string) string {
	decision := ""
	found := false
	for _, line := range pySplitLines(block) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "Open decision:") {
			parts := strings.SplitN(stripped, ":", 2)
			decision = NormalizeCloser(parts[1])
			found = true
		}
	}
	if !found {
		return ""
	}
	lower := strings.ToLower(decision)
	for _, allowed := range noDecision {
		if lower == allowed {
			return "nothing — post-compact resume block"
		}
	}
	return decision
}

// panelCloser returns the newest panel-shaped closer a block renders, or "".
func panelCloser(block string) string {
	found := ""
	for _, line := range pySplitLines(block) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "⏰ Ends:") {
			found = stripped
			continue
		}
		if strings.HasPrefix(stripped, "📌") &&
			(strings.Contains(stripped, "⏰ Ends:") || containsAny(stripped, stateTokens)) {
			found = stripped
		}
	}
	return found
}

// containsAny reports whether text contains any needle.
func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// closerTurnState returns nil when cannot tell, else whether superseded.
func (e *engine) closerTurnState(rec Record) *bool {
	path := rec.Transcript
	if path == "" && rec.SessionID != "" {
		pattern := filepath.Join(e.cfg.Home, ".claude", "projects", "*", rec.SessionID+".jsonl")
		matches, _ := filepath.Glob(pattern)
		if len(matches) > 0 {
			path = matches[0]
		}
	}
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	data, ok := readTail(path, 200000)
	if !ok {
		return nil
	}
	closerAt := -1
	superseded := false
	for index, line := range pySplitLines(data) {
		var parsed struct {
			Type    string `json:"type"`
			Message struct {
				Content []json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			continue
		}
		switch parsed.Type {
		case "assistant":
			hasCloser, hasTool := inspectBlocks(parsed.Message.Content)
			if hasCloser {
				closerAt = index
				superseded = false
			} else if closerAt >= 0 && hasTool {
				superseded = true
			}
		case "user":
			if closerAt >= 0 {
				superseded = true
			}
		}
	}
	if closerAt < 0 {
		return nil
	}
	return &superseded
}

// inspectBlocks reports whether content holds a closer text or a tool_use.
func inspectBlocks(content []json.RawMessage) (bool, bool) {
	hasCloser := false
	hasTool := false
	for _, raw := range content {
		var block map[string]any
		if err := json.Unmarshal(raw, &block); err != nil || block == nil {
			continue
		}
		kind, _ := block["type"].(string)
		if kind == "text" {
			if text, ok := block["text"].(string); ok && strings.Contains(text, "👤 You:") {
				hasCloser = true
			}
		}
		if kind == "tool_use" {
			hasTool = true
		}
	}
	return hasCloser, hasTool
}

// readTail reads the last window bytes of a file, decoded with replacement.
func readTail(path string, window int64) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", false
	}
	offset := info.Size() - window
	if offset < 0 {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return "", false
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(data), "�"), true
}

// resumedSessionIDs returns sessions whose transcript shows a turn after closer.
func (e *engine) resumedSessionIDs(records []Record) map[string]struct{} {
	seen := make(map[string]bool)
	out := make(map[string]struct{})
	for _, rec := range records {
		sid := rec.SessionID
		if sid == "" {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = true
		if state := e.closerTurnState(rec); state != nil && *state {
			out[sid] = struct{}{}
		}
	}
	return out
}

// pySplitLines mirrors Python's str.splitlines on the common separators.
func pySplitLines(text string) []string {
	out := make([]string, 0)
	start := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '\r' {
			out = append(out, text[start:i])
			i += size
			if i < len(text) && text[i] == '\n' {
				i++
			}
			start = i
			continue
		}
		if isLineBreak(r) {
			out = append(out, text[start:i])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// isLineBreak reports whether r ends a line in Python's splitlines.
func isLineBreak(r rune) bool {
	switch r {
	case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}
