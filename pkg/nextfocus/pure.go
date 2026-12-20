// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package nextfocus is the Go port of the deleted next-focus-answer consumer.
package nextfocus

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// blockPattern is the plan note's block heading: `### 1. Name`.
//
// ⚠️ **The `###` prefix is load-bearing.** A pattern written as `^(\d+)\.` matches nothing in a
// real note, so every call returns the `1` default — a fixture captured against such lines reads
// green and proves nothing.
var blockPattern = regexp.MustCompile(`^###\s+(\d+)\.\s`)

// pickedHeadingPattern is the `## ✅ Picked (N)` table heading.
var pickedHeadingPattern = regexp.MustCompile(`^##\s+✅\s+Picked\s+\((\d+)\)`)

// pickedRowPattern is a numbered table row: its first cell is a digit run.
//
// ⚠️ **This is what excludes the header and the separator.** `| # | Item | Why |` and
// `|---|---|---|` both carry a third cell, so a reader that only checks `len(cells) >= 3` returns
// `Item` and `---` as if they were picked tasks.
var pickedRowPattern = regexp.MustCompile(`^\|\s*(\d+)\s*\|`)

// tableEndPattern is any h1/h2 heading, which closes the table.
var tableEndPattern = regexp.MustCompile(`^#{1,2}\s`)

// BlockNumber is the next free block number: the highest existing one plus one, or 1 when the
// note carries none.
func BlockNumber(lines []string) int {
	highest := 0
	for _, line := range lines {
		match := blockPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if n, err := strconv.Atoi(match[1]); err == nil && n > highest {
			highest = n
		}
	}
	return highest + 1
}

// KindOfKey is the third `:`-separated segment of a card key, or "" when there is none.
//
// ⚠️ **`parts[2]`, not the last part.** A four-segment key `a:b:c:d` yields `c`; taking the tail
// would silently return `d` for every such key.
func KindOfKey(cardKey string) string {
	parts := strings.Split(cardKey, ":")
	if len(parts) > 2 {
		return parts[2]
	}
	return ""
}

// UnquotePayload is the raw payload text, un-shell-quoted when the store kept the quoted form.
//
// `claude-wrapper next-focus` shell-quotes the payload so a round can paste it bare into a command line, so
// two shapes reach the store and they need different handling: the whole payload still quoted
// (one token — strip the quotes), and the outer quoting stripped by the shell while
// `shlex.quote`'s own apostrophe escape survives literally (unwrap `'"'"'`).
//
// ⚠️ **This implements those two shapes, not a general `shlex` parser.** A payload that is a
// single quoted token has its quotes removed; anything else has the escape unwrapped and is
// otherwise returned byte-for-byte. Full `shlex` would split `A Worker's Gate` into three tokens
// and then put it back together unchanged, so the simpler rule agrees on every shape the store
// actually writes.
func UnquotePayload(payload string) string {
	if payload == "" {
		return ""
	}
	if tokens, ok := shlexSplit(payload); ok && len(tokens) == 1 {
		return tokens[0]
	}
	return strings.ReplaceAll(payload, `'"'"'`, "'")
}

// shlexSplit is the POSIX shell word split the Python shlex.split performs for the shapes
// payloads carry: whitespace separates words, single and double quotes group, and adjacent
// quoted/unquoted segments concatenate into one word. ok is false on an unclosed quote, which
// Python raises ValueError for and the caller handles by the literal escape replacement.
func shlexSplit(text string) ([]string, bool) {
	var tokens []string
	var current strings.Builder
	inToken := false
	i := 0
	for i < len(text) {
		ch := text[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n':
			if inToken {
				tokens = append(tokens, current.String())
				current.Reset()
				inToken = false
			}
			i++
		case ch == '\'':
			inToken = true
			end := strings.IndexByte(text[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			current.WriteString(text[i+1 : i+1+end])
			i = i + 1 + end + 1
		case ch == '"':
			inToken = true
			i++
			for i < len(text) && text[i] != '"' {
				if text[i] == '\\' && i+1 < len(text) && strings.ContainsRune(`"\\$`+"`", rune(text[i+1])) {
					i++
				}
				current.WriteByte(text[i])
				i++
			}
			if i >= len(text) {
				return nil, false
			}
			i++
		case ch == '\\' && i+1 < len(text):
			inToken = true
			current.WriteByte(text[i+1])
			i += 2
		default:
			inToken = true
			current.WriteByte(ch)
			i++
		}
	}
	if inToken {
		tokens = append(tokens, current.String())
	}
	return tokens, true
}

// ConsumedPath is the consumed log for one vault: a slug of the vault's own name.
func ConsumedPath(consumedDir, vault string) string {
	name := filepath.Base(strings.TrimRight(vault, "/"))
	slug := strings.Trim(slugify(strings.ToLower(name)), "-")
	return filepath.Join(consumedDir, slug+".jsonl")
}

// slugify collapses every run of non-alphanumerics into a single hyphen.
func slugify(text string) string {
	var b strings.Builder
	lastHyphen := false
	for _, r := range text {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastHyphen = false
			continue
		}
		if !lastHyphen {
			b.WriteRune('-')
			lastHyphen = true
		}
	}
	return b.String()
}

// ConsumedEntry is one already-consumed card, as the log records it.
type ConsumedEntry struct {
	CardKey string `json:"card_key"`
	ItemID  string `json:"item_id"`
}

// LoadConsumed reads the consumed log: the entries already consumed, and a note per unreadable
// line.
//
// ⚠️ **An unreadable line is a note, not a stop.** One malformed line must not discard the
// entries around it, or a single bad append silently re-offers every card before it.
func LoadConsumed(path string) ([]ConsumedEntry, []string, error) {
	fh, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	defer func() { _ = fh.Close() }()

	var entries []ConsumedEntry
	var notes []string
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	number := 0
	for scanner.Scan() {
		number++
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry ConsumedEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			notes = append(notes, "consumed log line "+strconv.Itoa(number)+": unreadable")
			continue
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	return entries, notes, nil
}

// PickedItemNames is the item cell of every `## ✅ Picked` row, leading emoji stripped.
//
// ⚠️ **Scoped to the table and compared whole.** A substring scan over every numbered row in the
// note reports "already present" when one task's name is a prefix of another's.
func PickedItemNames(lines []string) []string {
	heading := -1
	for i, line := range lines {
		if pickedHeadingPattern.MatchString(line) {
			heading = i
			break
		}
	}
	if heading < 0 {
		return nil
	}
	names := make([]string, 0, 8)
	for i := heading + 1; i < len(lines); i++ {
		if tableEndPattern.MatchString(lines[i]) {
			break
		}
		if !pickedRowPattern.MatchString(lines[i]) {
			continue
		}
		cells := strings.Split(lines[i], "|")
		if len(cells) < 3 {
			continue
		}
		names = append(names, stripLeadingToken(strings.TrimSpace(cells[2])))
	}
	return names
}

// leadingTokenPattern is `^\S+\s+`: the row's emoji or marker plus its trailing space.
var leadingTokenPattern = regexp.MustCompile(`^\S+\s+`)

// stripLeadingToken removes a leading non-space token and the whitespace after it.
func stripLeadingToken(text string) string {
	return strings.TrimSpace(leadingTokenPattern.ReplaceAllString(text, ""))
}
