// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// taskLinkRe matches the anchored-task line a closer renders.
var taskLinkRe = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=[^&]+&file=([^)]+)\)`)

// statusLineRe matches a vault task's frontmatter `status:` value.
var statusLineRe = regexp.MustCompile(`(?m)^status:\s*(\S+)`)

// prodMarkerRe matches the vault's production-touching marker.
var prodMarkerRe = regexp.MustCompile(`(?i)production-touching`)

// openBoxRe matches an unchecked or in-progress task box.
var openBoxRe = regexp.MustCompile(`(?m)^\s*-\s*\[( |/)\]`)

// uncheckedRe matches the first unchecked item and captures its text.
var uncheckedRe = regexp.MustCompile(`(?m)^\s*-\s*\[\s\]\s*(.+)$`)

// readTask returns the task file's text, or "" when unreadable.
func readTask(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if !utf8.Valid(data) {
		return ""
	}
	return string(data)
}

// taskPathOf returns the vault task file this session anchored, or "".
func (e *engine) taskPathOf(rec Record) string {
	match := taskLinkRe.FindStringSubmatch(e.lastAssistantText(rec))
	if match == nil {
		return ""
	}
	rel := percentDecode(match[1])
	for _, vault := range globEntries(e.cfg.ObsidianRoot) {
		path := joinVaultPath(vault, rel+".md")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// taskStatusFromCloser returns the status of the anchored task, or nil.
func (e *engine) taskStatusFromCloser(rec Record) *string {
	match := taskLinkRe.FindStringSubmatch(e.lastAssistantText(rec))
	if match == nil {
		return nil
	}
	rel := percentDecode(match[1])
	for _, vault := range globEntries(e.cfg.ObsidianRoot) {
		path := joinVaultPath(vault, rel+".md")
		if _, err := os.Stat(path); err == nil {
			return readStatus(path)
		}
	}
	return nil
}

// joinVaultPath mirrors os.path.join for a vault root and relative path.
func joinVaultPath(vault, rel string) string {
	if strings.HasPrefix(rel, "/") {
		return rel
	}
	return filepath.Join(vault, rel)
}

// percentDecode mirrors urllib.parse.unquote: decode %XX, leave + alone.
func percentDecode(text string) string {
	decoded, err := url.PathUnescape(text)
	if err != nil {
		return text
	}
	return decoded
}

// readStatus returns the frontmatter status value, or nil.
func readStatus(path string) *string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	head := string(data)
	runes := []rune(head)
	if len(runes) > 4000 {
		head = string(runes[:4000])
	}
	if !strings.HasPrefix(head, "---") {
		return nil
	}
	parts := strings.SplitN(head, "---", 3)
	if len(parts) < 3 {
		return nil
	}
	match := statusLineRe.FindStringSubmatch(parts[1])
	if match == nil {
		return nil
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, "\"'")
	return &value
}

// isProd reports whether the item's own task file carries the prod marker.
func (e *engine) isProd(taskPath, taskText string) bool {
	if taskPath == "" || taskText == "" {
		return false
	}
	abs, err := filepath.Abs(taskPath)
	if err != nil {
		abs = taskPath
	}
	if !strings.HasPrefix(abs, e.cfg.PersonalVault+string(os.PathSeparator)) {
		return false
	}
	return prodMarkerRe.MatchString(taskText)
}

// openBoxes counts the unchecked or in-progress boxes left in the task file.
func openBoxes(taskText string) int {
	return len(openBoxRe.FindAllString(taskText, -1))
}

// nextItem returns the first unchecked item in the task file, or "".
func nextItem(taskText string) string {
	match := uncheckedRe.FindStringSubmatch(taskText)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// managerSubjectPage returns the goal/topic page a manager's subject names.
func (e *engine) managerSubjectPage(sessionID string) string {
	path := filepath.Join(e.cfg.WorkerManagerDir, sessionID+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var state map[string]any
	if err := unmarshalMap(raw, &state); err != nil {
		return ""
	}
	subject := strings.TrimSpace(asString(state["subject"]))
	if subject == "" {
		return ""
	}
	wantVault := stringsTrimLower(asString(state["vault"]))
	branch := stringsTrimLower(asString(state["branch"]))
	folders := []string{goalDir, topicDir}
	if branch == "goal" {
		folders = []string{goalDir}
	} else if branch == "topic" {
		folders = []string{topicDir}
	}
	wantFile := strings.ToLower(subject) + ".md"
	for _, vault := range globEntries(e.cfg.ObsidianRoot) {
		if wantVault != "" && strings.ToLower(filepath.Base(vault)) != wantVault {
			continue
		}
		for _, folder := range folders {
			dir := filepath.Join(vault, folder)
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if strings.ToLower(entry.Name()) == wantFile {
					return filepath.Join(dir, entry.Name())
				}
			}
		}
	}
	return ""
}

// anchorPage returns the page a session's next item is read off.
func (e *engine) anchorPage(rec Record, manager bool) string {
	if manager {
		if page := e.managerSubjectPage(rec.SessionID); page != "" {
			return page
		}
	}
	return e.taskPathOf(rec)
}

// pyBasename mirrors posixpath.basename (Go's filepath.Base maps "" to ".").
func pyBasename(path string) string {
	index := strings.LastIndexByte(path, '/')
	if index < 0 {
		return path
	}
	return path[index+1:]
}

// stripStatusGlyph removes a leading status glyph from a name.
func stripStatusGlyph(text string) string {
	runes := []rune(strings.TrimSpace(text))
	for len(runes) > 0 && !isNameStart(runes[0]) {
		rest := string(runes[1:])
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		runes = []rune(rest)
	}
	return string(runes)
}

// isNameStart mirrors the Python's isalnum() or one of "/~._-".
func isNameStart(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsNumber(r) {
		return true
	}
	return strings.ContainsRune("/~._-", r)
}

// shortID renders a session id as a row identity for a nameless session.
func shortID(sid string) string {
	if sid == "" {
		sid = "?"
	}
	runes := []rune(sid)
	if len(runes) > 8 {
		runes = runes[:8]
	}
	return "session " + string(runes)
}
