// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/bborbe/errors"
)

// closerBlockScan is how many trailing assistant blocks the reader considers.
//
// A closer is the newest block carrying a closer line; a block appended AFTER the
// turn ended — an idle compaction notice, a `recap:` block — must not hide it.
// Bounded so a long transcript never becomes a whole-file scan.
const closerBlockScan = 8

// stateTokens are the panel state glyphs a condensed `📌` closer carries inline.
var stateTokens = []string{"🟢", "🟡", "🔴", "🔵", "⚪"}

// noDecision is what a resume block's `Open decision:` reads when the block carries
// no decision — the block's way of saying the session needs nothing.
var noDecision = []string{"", "none", "nothing", "n/a", "-"}

var entity = regexp.MustCompile(`(?i)&(?:nbsp|#160|#xa0);`)

// CloserFromTranscript returns the closer line a session's transcript renders, or
// "" when it renders none.
//
// This is a sibling of `pkg.CloserFromTranscript`, not a replacement: that symbol
// returns the `⏰ Next:` line when a block carries no `👤 You:` line, and
// `pkg/managerfleet` depends on that. The Python reference returns "" in that case,
// and the golden at `closer_from_transcript/closer-next-only` pins it. Two callers
// wanting two answers is why both symbols exist.
//
// It resolves the transcript by session id through PROJECTS_DIR, matching the
// Python's own resolver, so a caller holding a record rather than a path does not
// have to guess the layout.
func CloserFromTranscript(ctx context.Context, cfg Config, sessionID string) (string, error) {
	if cfg.CloserCache != nil {
		if line, ok := cfg.CloserCache[sessionID]; ok {
			return line, nil
		}
	}
	path, err := TranscriptPath(ctx, cfg, sessionID)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	line, err := CloserFromTranscriptFile(ctx, path)
	if err == nil && cfg.CloserCache != nil {
		cfg.CloserCache[sessionID] = line
	}
	return line, err
}

// CloserFromTranscriptFile is CloserFromTranscript for a known transcript path.
func CloserFromTranscriptFile(ctx context.Context, path string) (string, error) {
	blocks, err := assistantBlocks(ctx, path)
	if err != nil {
		return "", err
	}
	start := len(blocks) - closerBlockScan
	if start < 0 {
		start = 0
	}
	for i := len(blocks) - 1; i >= start; i-- {
		if line := CloserLine(blocks[i]); line != "" {
			return line, nil
		}
	}
	return "", nil
}

// CloserLine returns the closer a single assistant block renders, in whichever
// dialect, or "" when it renders none.
//
// The order is the rule: a `👤 You:` line always wins; a resume block is read only
// when no `👤 You:` line exists; a standalone `⏰ Ends:` line or a condensed `📌`
// line carrying a state token is returned whole.
func CloserLine(block string) string {
	lines := nonEmptyLines(block)
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "👤 You:") {
			return NormalizeCloser(strings.SplitN(lines[i], ":", 2)[1])
		}
	}
	if resume := resumeCloser(block); resume != "" {
		return resume
	}
	return panelCloser(block)
}

func resumeCloser(block string) string {
	decision := ""
	found := false
	for _, line := range nonEmptyLines(block) {
		if strings.HasPrefix(line, "Open decision:") {
			decision = NormalizeCloser(strings.SplitN(line, ":", 2)[1])
			found = true
		}
	}
	if !found {
		// No `Open decision:` label -> not a resume block at all. Returning the
		// "nothing" form here would class every ordinary block as a routine turn end.
		return ""
	}
	if containsString(noDecision, strings.ToLower(decision)) {
		return "nothing — post-compact resume block"
	}
	return decision
}

func panelCloser(block string) string {
	found := ""
	for _, line := range nonEmptyLines(block) {
		if strings.HasPrefix(line, "⏰ Ends:") {
			found = line
			continue
		}
		if strings.HasPrefix(line, "📌") && (strings.Contains(line, "⏰ Ends:") || containsAny(line, stateTokens)) {
			found = line
		}
	}
	return found
}

// NormalizeCloser reduces a closer verb to a comparable form: entities stripped,
// whitespace collapsed. Panes have emitted `👤 You: &nbsp;&nbsp;nothing`, and the
// entity is text, so a bare prefix test missed it.
func NormalizeCloser(text string) string {
	// Every feed record's detail passes through here on every sweepgate pass.
	// Most carry no entity, so skip the regex; and collapse whitespace with one
	// builder instead of strings.Fields' []string allocation plus Join.
	if strings.IndexByte(text, '&') >= 0 {
		text = entity.ReplaceAllString(text, " ")
	}
	var builder strings.Builder
	builder.Grow(len(text))
	wrote := false
	pendingSpace := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			pendingSpace = wrote
			continue
		}
		if pendingSpace {
			builder.WriteByte(' ')
			pendingSpace = false
		}
		builder.WriteRune(r)
		wrote = true
	}
	return builder.String()
}

// TranscriptPath resolves a session's transcript file, or "" when it is absent.
func TranscriptPath(ctx context.Context, cfg Config, sessionID string) (string, error) {
	if sessionID == "" {
		return "", nil
	}
	if cfg.ProjectsDir == "" {
		return "", errors.New(ctx, "config.ProjectsDir is empty")
	}
	matches, err := filepath.Glob(filepath.Join(cfg.ProjectsDir, "*", sessionID+".jsonl"))
	if err != nil {
		return "", errors.Wrapf(ctx, err, "glob transcripts")
	}
	for _, match := range matches {
		if _, err := os.Stat(match); err == nil {
			return match, nil
		}
	}
	return "", nil
}

// tailWindows are the widening tail windows the reference reads: most transcripts
// end their last assistant text inside the first 200 KB, and the window is widened
// only when it held no assistant text at all (capped so a multi-GB transcript is
// never read whole).
var tailWindows = []int64{200_000, 2_000_000, 20_000_000}

// assistantBlocks returns the assistant text blocks in the transcript's tail
// window, oldest first. A malformed line (including a partial first line after the
// seek) is skipped, not fatal: the hook appends while this reads.
func assistantBlocks(ctx context.Context, path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "open transcript %s", path)
	}
	size := info.Size()
	for _, window := range tailWindows {
		offset := size - window
		if offset < 0 {
			offset = 0
		}
		raw, err := readTail(path, offset)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read transcript %s", path)
		}
		blocks := parseAssistantBlocks(raw)
		if len(blocks) > 0 || window >= size {
			return blocks, nil
		}
	}
	return nil, nil
}

// readTail reads path from offset to EOF.
func readTail(path string, offset int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(file)
}

// parseAssistantBlocks decodes the assistant text blocks from JSONL lines.
func parseAssistantBlocks(raw []byte) []string {
	var blocks []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, `"type":"assistant"`) &&
			!strings.Contains(line, `"type": "assistant"`) {
			continue
		}
		var record struct {
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		for _, part := range record.Message.Content {
			if part.Type == "text" {
				blocks = append(blocks, part.Text)
			}
		}
	}
	return blocks
}

func nonEmptyLines(block string) []string {
	lines := make([]string, 0)
	for _, line := range strings.Split(block, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func containsString(haystack []string, needle string) bool {
	for _, item := range haystack {
		if item == needle {
			return true
		}
	}
	return false
}

func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
