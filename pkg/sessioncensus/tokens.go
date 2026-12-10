// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

const (
	// TokenWindowMin is the gauge's fixed span: two reads of it must be
	// comparable and the dashboard query needs no matching parameter.
	TokenWindowMin = 15
	// tokenTailBytes bounds one transcript read. A window is minutes long and a
	// transcript is append-only, so the newest tail always covers it.
	tokenTailBytes = 4_000_000
)

// tokenStampLayout is the 19-character UTC prefix of a transcript timestamp.
const tokenStampLayout = "2006-01-02T15:04:05"

// tokenRecord is the slice of one transcript record the token count reads.
type tokenRecord struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Usage struct {
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// TokenCounter sums per-session output tokens over the window.
type TokenCounter struct {
	ProjectsDir string
	Now         libtime.CurrentDateTimeGetter
	Window      time.Duration // defaults to TokenWindowMin minutes
}

// Counts returns one entry per session id that has a readable transcript.
// A session with no transcript, or with one untouched since the window
// opened, is simply absent from the map.
//
// A cancelled read is a partial count, not a failure: the map built so far is
// returned, so a bound on the token phase costs freshness rather than the whole
// push.
func (t TokenCounter) Counts(ctx context.Context, sessionIDs []string) map[string]int {
	counts := make(map[string]int, len(sessionIDs))
	now := t.now()
	cutoff := now.Add(-t.window())
	cutoffISO := cutoff.UTC().Format(tokenStampLayout)
	projectsDir := t.projectsDir()
	for _, sessionID := range sessionIDs {
		if ctx.Err() != nil {
			return counts
		}
		if sessionID == "" {
			continue
		}
		path, mtime, ok := newestTranscriptPath(projectsDir, sessionID)
		if !ok {
			continue
		}
		// A transcript untouched since the window opened cannot hold a message
		// inside it, so skip the parse.
		if mtime.Before(cutoff) {
			continue
		}
		if value, read := countTokensInFile(path, cutoffISO); read {
			counts[sessionID] = value
		}
	}
	return counts
}

// now reads the injected clock, defaulting to the real one.
func (t TokenCounter) now() time.Time {
	getter := t.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}

// window is the counting span, defaulting to TokenWindowMin minutes.
func (t TokenCounter) window() time.Duration {
	if t.Window <= 0 {
		return time.Duration(TokenWindowMin) * time.Minute
	}
	return t.Window
}

// projectsDir is the transcript root, defaulting to ~/.claude/projects.
func (t TokenCounter) projectsDir() string {
	if t.ProjectsDir != "" {
		return t.ProjectsDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// newestTranscriptPath returns the newest <projectsDir>/*/<id>.jsonl path and
// its mtime.
func newestTranscriptPath(projectsDir, sessionID string) (string, time.Time, bool) {
	if projectsDir == "" {
		return "", time.Time{}, false
	}
	matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
	if err != nil {
		return "", time.Time{}, false
	}
	var newestPath string
	var newestTime time.Time
	for _, path := range matches {
		info, statErr := os.Stat(path)
		if statErr != nil {
			continue
		}
		if newestPath == "" || info.ModTime().After(newestTime) {
			newestPath = path
			newestTime = info.ModTime()
		}
	}
	return newestPath, newestTime, newestPath != ""
}

// countTokensInFile sums output tokens of the assistant records whose
// timestamp is at or after cutoffISO. read is false when the file cannot be
// opened: an unreadable transcript contributes nothing and no error.
func countTokensInFile(path, cutoffISO string) (int, bool) {
	file, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return 0, false
	}
	offset := info.Size() - tokenTailBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := file.Seek(offset, 0); err != nil {
		return 0, false
	}
	tail := make([]byte, info.Size()-offset)
	if _, err := io.ReadFull(file, tail); err != nil {
		return 0, false
	}
	return sumAssistantTokens(tail, offset > 0, cutoffISO), true
}

// sumAssistantTokens sums the in-window assistant records of a transcript tail.
// When the tail started mid-file its first line is partial and dropped.
func sumAssistantTokens(tail []byte, partialFirst bool, cutoffISO string) int {
	lines := strings.Split(string(tail), "\n")
	if partialFirst && len(lines) > 0 {
		lines = lines[1:]
	}
	total := 0
	for _, line := range lines {
		if !strings.Contains(line, `"assistant"`) {
			continue
		}
		var record tokenRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record.Type != "assistant" {
			continue
		}
		if len(record.Timestamp) < len(tokenStampLayout) {
			continue
		}
		if record.Timestamp[:len(tokenStampLayout)] < cutoffISO {
			continue
		}
		total += record.Message.Usage.OutputTokens
	}
	return total
}
