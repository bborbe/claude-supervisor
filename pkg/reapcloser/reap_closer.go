// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package reapcloser is the in-process port of scripts/reap-closer.py: it
// answers "has this session already run its close?" from the session's
// transcript, without spawning an interpreter.
//
// It is a leaf package on purpose. Both `pkg` (the daemon) and
// `pkg/sweepgate` need the verdict, and `pkg` already imports `sweepgate`, so
// the classifier cannot live in `pkg` — that would close an import cycle. One
// reader and one classifier live here; nothing re-derives either.
package reapcloser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The four verdicts, in the reference script's own vocabulary. Only Closed and
// Parked may withhold a reap; Open and Unreadable both mean "reap as before".
const (
	Closed     = "closed"
	Open       = "open"
	Unreadable = "unreadable"
	Parked     = "parked"
)

// WindowBytes is one backward read chunk. It is the tail the legacy closer read
// uses; ScanBytes bounds a whole scan.
const WindowBytes int64 = 256 * 1024

// ScanBytes bounds a whole backward scan of a transcript.
//
// It is deliberately larger than WindowBytes: the harness writes large
// `api-request-blob` records AFTER the assistant message, so a closer can sit
// hundreds of KB from EOF — measured 2026-10-19 at ~758 KB on a 15 MB
// transcript, where a 256 KB read never reached it. The scan stays bounded so a
// pathological file cannot turn a hook into a full-file read.
const ScanBytes int64 = 4 * 1024 * 1024

var (
	// idPattern is the reference script's own guard: a path separator or a glob
	// metacharacter must never reach the transcript lookup.
	idPattern = regexp.MustCompile(`^[0-9A-Za-z-]+$`)
	// closedPattern matches the close dialect. It is tested before the parked
	// pattern, so a `nothing — session closed` line can never be read as a
	// standing gate.
	closedPattern = regexp.MustCompile("👤 You:\\s*`?nothing — session closed")
	// parkedPattern matches a standing operator gate: a `pick` or `approve`
	// closer the operator has not answered yet.
	parkedPattern = regexp.MustCompile("👤 You:\\s*`?(pick|approve)\\b")
	// assistantPattern accepts `message.role` as well as the top-level `type`,
	// because a record cut inside `message.content` carries only the former.
	assistantPattern = regexp.MustCompile(`"(?:role|type)"\s*:\s*"assistant"`)
	typeTextPattern  = regexp.MustCompile(`\{\s*"type"\s*:\s*"text"`)
	textKeyPattern   = regexp.MustCompile(`"text"\s*:\s*"`)
	timestampPattern = regexp.MustCompile(`"timestamp":\s*"([^"]+)"`)
)

// transcriptRecord is the two fields this package reads from one JSONL line.
type transcriptRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

// messageBody is an assistant record's content list.
type messageBody struct {
	Content []contentBlock `json:"content"`
}

// contentBlock is one block of an assistant message.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Tail is one backward scan: the file's non-blank lines newest-first, plus
// whether the newest non-blank line was a complete record.
//
// A partial newest line is a write in flight. The legacy closer reader drops it;
// the verdict path salvages it, because falling back to an older message there
// would decide on a closer the operator never saw.
type Tail struct {
	Lines          []string
	NewestComplete bool
}

// TailLines scans the file backwards in WindowBytes chunks and returns its
// non-blank lines newest-first, bounded by maxBytes.
//
// ⚠️ The FIRST chunk is clamped to the remaining budget: reading a full window
// regardless would make maxBytes a no-op on the first iteration.
//
//nolint:gocognit // mirrors reap-closer.py's backward scan loop.
func TailLines(path string, maxBytes int64) (Tail, error) {
	file, err := os.Open(path)
	if err != nil {
		return Tail{}, err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return Tail{}, err
	}
	size := info.Size()

	endsWithNewline := true
	if size > 0 {
		last := make([]byte, 1)
		if _, readErr := file.ReadAt(last, size-1); readErr != nil {
			return Tail{}, readErr
		}
		endsWithNewline = last[0] == '\n'
	}

	tail := Tail{NewestComplete: endsWithNewline}
	end := size
	var carry []byte
	for end > 0 && size-end < maxBytes {
		chunk := WindowBytes
		if remaining := maxBytes - (size - end); remaining < chunk {
			chunk = remaining
		}
		start := end - chunk
		if start < 0 {
			start = 0
		}
		buf := make([]byte, end-start)
		if _, readErr := file.ReadAt(buf, start); readErr != nil && readErr != io.EOF {
			return Tail{}, readErr
		}
		data := make([]byte, 0, len(buf)+len(carry))
		data = append(data, buf...)
		data = append(data, carry...)
		parts := bytes.Split(data, []byte("\n"))
		if start > 0 {
			// The first fragment starts mid-record; its head is in the next chunk.
			carry = parts[0]
			parts = parts[1:]
		} else {
			carry = nil
		}
		for i := len(parts) - 1; i >= 0; i-- {
			if s := strings.TrimSpace(string(parts[i])); s != "" {
				tail.Lines = append(tail.Lines, s)
			}
		}
		end = start
	}
	return tail, nil
}

// FindTranscripts returns the transcript paths for one session id.
//
// Paths are deduped by realpath: a symlinked project dir (a renamed vault) lists
// the same transcript twice, and without the dedupe every lookup is ambiguous,
// reads as unreadable, and the verdict never fires.
func FindTranscripts(sessionID, projectsDir string) []string {
	matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		real := match
		if resolved, evalErr := filepath.EvalSymlinks(match); evalErr == nil {
			real = resolved
		}
		if _, ok := seen[real]; ok {
			continue
		}
		seen[real] = struct{}{}
		out = append(out, real)
	}
	sort.Strings(out)
	return out
}

// Classify is the reference script's `classify()`: the verdict plus the one
// output line it prints.
func Classify(sessionID, projectsDir string) (string, string) {
	if !idPattern.MatchString(sessionID) {
		return Unreadable, "closer: UNREADABLE (bad session id)"
	}
	paths := FindTranscripts(sessionID, projectsDir)
	if len(paths) != 1 {
		return Unreadable, "closer: UNREADABLE (transcripts found: " +
			strconv.Itoa(len(paths)) + ")"
	}
	return ClassifyTranscript(paths[0])
}

// ClassifyTranscript is Classify for a transcript the caller already resolved, for
// callers that must judge a resumed session, whose id names more than one.
func ClassifyTranscript(path string) (string, string) {
	timestamp, line, err, found := last(path, ScanBytes)
	if err != nil {
		return Unreadable, "closer: UNREADABLE (" + errorKind(err) + ")"
	}
	if !found {
		return Unreadable, "closer: UNREADABLE (no closer in window)"
	}
	switch {
	case closedPattern.MatchString(line):
		return Closed, "closer: CLOSED " + timestamp + " " + line
	case parkedPattern.MatchString(line):
		return Parked, "closer: PARKED " + timestamp + " " + line
	default:
		return Open, "closer: OPEN " + timestamp + " " + line
	}
}

// last returns the newest assistant message carrying a `👤 You:` line.
//
// ⚠️ A partial final line is the turn's OWN message, not a line to skip past.
// Falling back to an older message here is the stale-closer defect: the caller
// then decides on a closer the operator never saw.
//
//nolint:gocognit // mirrors reap-closer.py's last-closer scan.
func last(path string, maxBytes int64) (string, string, error, bool) {
	tail, err := TailLines(path, maxBytes)
	if err != nil {
		return "", "", err, false
	}
	for _, raw := range tail.Lines {
		var record transcriptRecord
		if unmarshalErr := json.Unmarshal([]byte(raw), &record); unmarshalErr != nil {
			if timestamp, line, ok := partialCloser(raw); ok {
				return timestamp, line, nil, true
			}
			if assistantPattern.MatchString(raw) {
				// An assistant message we cannot read is not a licence to use an older one.
				return "", "", nil, false
			}
			continue
		}
		if record.Type != "assistant" {
			continue
		}
		lines := make([]string, 0, 4)
		for _, line := range strings.Split(messageText(raw), "\n") {
			if strings.Contains(line, "👤 You:") {
				lines = append(lines, strings.TrimSpace(line))
			}
		}
		if len(lines) > 0 {
			timestamp := record.Timestamp
			if timestamp == "" {
				timestamp = "?"
			}
			return timestamp, lines[len(lines)-1], nil, true
		}
	}
	return "", "", nil, false
}

// messageText joins only the `text` blocks of one assistant record, exactly as
// the reference's parsed path does — a closer quoted in a `tool_use` input or a
// `thinking` block is not the operator's gate.
func messageText(line string) string {
	var record transcriptRecord
	if json.Unmarshal([]byte(line), &record) != nil {
		return ""
	}
	var body messageBody
	if json.Unmarshal(record.Message, &body) != nil {
		return ""
	}
	var builder strings.Builder
	for _, block := range body.Content {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// partialCloser salvages the closer from a partially-written assistant line.
//
// The harness streams a message to disk, so a Stop-time read can see a line whose
// JSON is not closed yet. Measured 2026-10-31, session `95e9b174`: a real
// `gh pr merge` gate was recorded as `not-a-gate` 266 ms after the message was
// written, because the scan skipped the unparseable line and returned an EARLIER
// message's closer.
func partialCloser(text string) (string, string, bool) {
	if !assistantPattern.MatchString(text) {
		return "", "", false
	}
	values := textValues(text)
	for i := len(values) - 1; i >= 0; i-- {
		body, terminated := values[i].body, values[i].terminated
		index := strings.LastIndex(body, "👤 You:")
		if index < 0 {
			continue
		}
		line, ended := firstLine(body[index:])
		if !ended && !terminated {
			// The closer runs into an unterminated tail, so the harness may have
			// cut it mid-command: `--admi` must never be read as a whole closer.
			return "", "", false
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return "", "", false
		}
		timestamp := "?"
		if match := timestampPattern.FindStringSubmatch(text); match != nil {
			timestamp = match[1]
		}
		return timestamp, line, true
	}
	return "", "", false
}

// textValue is one recovered `text` block of a partial line.
type textValue struct {
	body       string
	terminated bool
}

// textValues returns every `text` block of a partial assistant line.
//
// The search for a block's text key is bounded to 200 bytes past its marker: an
// unbounded search could pair a truncated block's marker with the NEXT block's
// text key and salvage the wrong string.
func textValues(text string) []textValue {
	values := make([]textValue, 0, 2)
	position := 0
	for {
		kind := typeTextPattern.FindStringIndex(text[position:])
		if kind == nil {
			return values
		}
		markerEnd := position + kind[1]
		limit := markerEnd + 200
		if limit > len(text) {
			limit = len(text)
		}
		key := textKeyPattern.FindStringIndex(text[markerEnd:limit])
		if key == nil {
			return values
		}
		keyEnd := markerEnd + key[1]
		body, terminated := jsonStringAt(text, keyEnd)
		values = append(values, textValue{body: body, terminated: terminated})
		position = keyEnd
	}
}

// jsonStringAt returns a JSON string body and whether its closing quote was
// found.
//
// It never mistakes an escaped `\"` for the terminator. Cutting at the first `"`
// instead dropped everything after a quoted `--subject`, including a trailing
// `--admin`, so the admin-merge deny check never fired.
func jsonStringAt(text string, start int) (string, bool) {
	for i := start; i < len(text); i++ {
		if text[i] == '\\' {
			i++
			continue
		}
		if text[i] == '"' {
			return text[start:i], true
		}
	}
	return text[start:], false
}

// firstLine returns the first line of a raw JSON string body and whether a real
// newline ended it.
//
// The walk is backslash-aware: a real newline is the two characters `\n`, but a
// literal backslash in the text is `\\`, so `--subject C:\new` contains the same
// pair. A plain split there dropped a trailing `--admin` and the deny never fired.
func firstLine(body string) (string, bool) {
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' {
			if i+1 < len(body) && body[i+1] == 'n' {
				return body[:i], true
			}
			i++
			continue
		}
	}
	return body, false
}

// errorKind names the error's concrete type without its package, which is what
// the reference prints in `closer: UNREADABLE (<kind>)`.
func errorKind(err error) string {
	name := fmt.Sprintf("%T", err)
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return name
}
