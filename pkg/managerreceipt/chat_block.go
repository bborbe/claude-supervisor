// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// chatBlockDebtName is the name the chat-block report carries in its `debt: ` line.
const chatBlockDebtName = "chat-block"

// chatBlockDebt reports whether the manager's printed chat block for the PREVIOUS round
// differs from that round's `<round>.screen`, returning the `debt: ` line to print, or ""
// when the block matches or there is nothing to judge.
//
// The check is one round late by construction: the chat block is printed after the round's
// tail, so only the next round can see it. It is a REPORT, never a gate — the line is
// printed on exit 0 too and never changes an exit code, so a round that already did its
// work is not refused and the fleet keeps running. It names the file to print and the first
// remedy: re-read the step file after a compaction or a changed plugin version.
func (r *Runner) chatBlockDebt(session string, d map[string]any) string {
	previous, ok := asFloat(d["previous_round_started_at"])
	if !ok || !truthy(d["previous_round_started_at"]) {
		return ""
	}
	round := handbackStem(&previous)
	if round == "" {
		return ""
	}
	screenPath := firstExisting(
		filepath.Join(r.cfg.HandbackDir, round+".screen"),
		legacyFile(r.cfg.LegacyHandbackDir, round+".screen"),
	)
	screenBody, err := os.ReadFile(screenPath)
	if err != nil {
		return ""
	}
	screen := string(screenBody)
	firstLine, _, _ := strings.Cut(screen, "\n")
	if strings.TrimSpace(firstLine) == "" {
		return ""
	}
	if session == "" {
		session = r.env("CLAUDE_CODE_SESSION_ID")
	}
	if session == "" {
		return ""
	}
	transcript := r.parentTranscript(session)
	if transcript == "" {
		return ""
	}
	block, found, err := r.lastChatBlock(transcript, firstLine)
	if err != nil {
		return ""
	}
	if found && strings.TrimSpace(block) == strings.TrimSpace(screen) {
		return ""
	}
	reason := "no assistant text block starts with the screen's first line"
	if found {
		reason = "the printed block differs from the screen"
	}
	return fmt.Sprintf(
		"debt: %s — round %s: %s — print %s verbatim; "+
			"re-read the step file after a compaction or a changed plugin version",
		chatBlockDebtName, round, reason, screenPath)
}

// parentTranscript returns the manager session's parent transcript under the projects root,
// or "" when none exists.
func (r *Runner) parentTranscript(session string) string {
	entries, err := os.ReadDir(r.cfg.ProjectsRoot)
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(r.cfg.ProjectsRoot, name, session+".jsonl")
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// lastChatBlock returns the last assistant text block in transcript starting with prefix —
// the same selection the SC1 probe makes (`tail -1`).
func (r *Runner) lastChatBlock(path, prefix string) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), transcriptLineMax)
	scanner.Split(splitTranscriptLines)
	needle := []byte(prefix)
	found := ""
	have := false
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, needle) {
			continue
		}
		decoded, decodeErr := decodeJSON(string(bytes.TrimSpace(line)))
		if decodeErr != nil {
			continue
		}
		record := asMap(decoded)
		if record == nil || asString(record["type"]) != "assistant" {
			continue
		}
		message := asMap(record["message"])
		if message == nil {
			continue
		}
		for _, raw := range asSlice(message["content"]) {
			block := asMap(raw)
			if block == nil || asString(block["type"]) != "text" {
				continue
			}
			text := asString(block["text"])
			if strings.HasPrefix(text, prefix) {
				found = text
				have = true
			}
		}
	}
	return found, have, scanner.Err()
}
