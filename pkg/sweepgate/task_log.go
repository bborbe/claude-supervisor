// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// TaskLogPath returns the vault-relative path of a task's log file:
// logs/tasks/<page name> Log.md — the location decided for every page's log.
func TaskLogPath(pageName string) string {
	return "logs/tasks/" + pageName + " Log.md"
}

// logEntryLine matches the first line of a dated log entry — a top-level bullet
// or level-2 heading whose text starts with an ISO date.
var logEntryLine = regexp.MustCompile(`^(?:- |## )\d{4}-\d{2}-\d{2}`)

// LogEntryBody returns a task log file's dated entries: from the first entry line
// to the end of the content.
//
// A content with no dated entry is empty, which is how a log file holding only
// its frontmatter reads as "no log entries yet" rather than as an empty progress
// signal that could never move.
func LogEntryBody(content string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if logEntryLine.MatchString(line) {
			return strings.Join(lines[i:], "\n")
		}
	}
	return ""
}

// LogProgressHash is sha256 of the log file's dated entry body, hex, first 16
// chars — the change signal a log-backed task is judged by.
//
// ⚠️ The entry body is deliberately the same text the page's `# Progress`
// section held before a move: `vault-cli log move` appends the entries verbatim
// to the log file and removes them from the page, so the hash is UNCHANGED
// across a bulk move. That is what makes the migration count as neither progress
// nor a stuck verdict.
func LogProgressHash(content string) string {
	sum := sha256.Sum256([]byte(LogEntryBody(content)))
	return hex.EncodeToString(sum[:])[:16]
}

// LogProgressTail returns the last non-empty line of the log's dated entry body,
// or "" when the log holds no dated entry.
//
// It is the human-readable half of the stall signal, mirroring ProgressTail:
// LogProgressHash says the entries have not moved, and this says what the log
// last said.
func LogProgressTail(content string) string {
	lines := strings.Split(LogEntryBody(content), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return strings.Clone(trimmed)
		}
	}
	return ""
}
