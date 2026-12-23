// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

// closerTailState is the incremental parse of one session event file's closer
// tail. It answers the same question as lastCloserText — the last assistant
// text after the last `result` event in the last reapcloser.WindowBytes, else a
// trailing result — from the lines appended since the last read instead of
// re-reading the whole window on every tick.
//
// Offsets are file positions; -1 means "none in the window". A line is in the
// window when its start offset is at or after size-WindowBytes, exactly as
// TailLines drops a line that starts before the window.
type closerTailState struct {
	// offset is the file position where the next unread line begins. Bytes after
	// the last newline are a partial write and stay unread until completed.
	offset int64
	// atLineStart is false when offset sits mid-line (the window cut the file
	// inside a line that has not ended yet); such a state cannot be advanced and
	// is rebuilt from the window.
	atLineStart bool
	// lastResultOffset and resultText describe the newest `result` line in the
	// window; resultNewest is true while no non-blank line follows it.
	lastResultOffset int64
	resultText       string
	resultNewest     bool
	// lastAssistantOffset and assistantText describe the newest assistant line
	// carrying text in the window.
	lastAssistantOffset int64
	assistantText       string
	// badOffsets are lines in the window that failed to decode. Any one of them
	// makes the tail unreadable, exactly as lastCloserText's parse failure did.
	badOffsets []int64
	// fingerprint is the up-to-64 bytes ending at offset when the state was last
	// updated. An advance compares it against the file: a file that was truncated
	// and rewritten in place changes those bytes and forces a rebuild, where size
	// and offset alone could not tell a rewrite from an append.
	fingerprint []byte
}

// closerTailFingerprint is how many bytes before the cached offset the advance
// check compares.
const closerTailFingerprint = 64

// readCloserFingerprint returns the bytes ending at offset, at most
// closerTailFingerprint of them.
func readCloserFingerprint(file *os.File, offset int64) ([]byte, bool) {
	n := int64(closerTailFingerprint)
	if offset < n {
		n = offset
	}
	if n <= 0 {
		return nil, true
	}
	buf := make([]byte, n)
	read, err := file.ReadAt(buf, offset-n)
	if err != nil && err != io.EOF {
		return nil, false
	}
	if int64(read) != n {
		return nil, false
	}
	return buf, true
}

// newCloserTailState returns an empty state.
func newCloserTailState() *closerTailState {
	return &closerTailState{
		lastResultOffset:    -1,
		lastAssistantOffset: -1,
	}
}

// clone copies the state so a failed update cannot corrupt the cached entry.
func (s *closerTailState) clone() *closerTailState {
	copied := *s
	copied.badOffsets = append([]int64(nil), s.badOffsets...)
	return &copied
}

// closerTailWindowStart is the first byte of the window for a file of size.
func closerTailWindowStart(size int64) int64 {
	if size <= reapcloser.WindowBytes {
		return 0
	}
	return size - reapcloser.WindowBytes
}

// closerResetBufPool holds the window buffer closerTailReset reads into. The
// pooled slice is kept at reapcloser.WindowBytes capacity: every reset's window
// is at most that size, so no reset needs to grow it.
var closerResetBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, reapcloser.WindowBytes)
		return &buf
	},
}

// closerTailReset rebuilds the state from the file's last window.
//
// It mirrors reapcloser.TailLines(path, WindowBytes): a fragment starting before
// the window is dropped (the window cut a line in half), and a trailing line
// without a newline is left unread.
func closerTailReset(path string, size int64, state *closerTailState) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	windowStart := closerTailWindowStart(size)
	// The window never exceeds reapcloser.WindowBytes, so one pooled buffer of
	// that size serves every reset: a fresh 256 KB allocation per reset showed
	// as GC assist in the reset's CPU time.
	pooled := closerResetBufPool.Get().(*[]byte)
	buf := (*pooled)[:size-windowStart]
	defer func() {
		*pooled = buf[:0]
		closerResetBufPool.Put(pooled)
	}()
	if len(buf) > 0 {
		n, readErr := file.ReadAt(buf, windowStart)
		if readErr != nil && readErr != io.EOF {
			return "", false
		}
		buf = buf[:n]
	}
	resetCloserTailState(state)
	pos := 0
	if windowStart > 0 {
		idx := bytes.IndexByte(buf, '\n')
		if idx < 0 {
			state.offset = windowStart
			state.atLineStart = false
			return closerTailText(state, size)
		}
		pos = idx + 1
	}
	for {
		idx := bytes.IndexByte(buf[pos:], '\n')
		if idx < 0 {
			break
		}
		consumeCloserLine(state, buf[pos:pos+idx], windowStart+int64(pos))
		pos += idx + 1
	}
	state.offset = windowStart + int64(pos)
	state.atLineStart = true
	fingerprint, ok := readCloserFingerprint(file, state.offset)
	if !ok {
		return "", false
	}
	state.fingerprint = fingerprint
	return closerTailText(state, size)
}

// resetCloserTailState empties state in place.
func resetCloserTailState(state *closerTailState) {
	*state = *newCloserTailState()
}

// closerTailAdvance updates state with the bytes appended since the last read.
//
// needReset is true when the cached state cannot be extended: the file shrank,
// the window moved past the cached offset, or the offset sits mid-line. A false
// ok means the file could not be read; the caller must not cache that.
func closerTailAdvance(
	path string,
	size int64,
	state *closerTailState,
) (text string, ok bool, needReset bool) {
	windowStart := closerTailWindowStart(size)
	if !state.atLineStart || state.offset < windowStart || size < state.offset {
		return "", false, true
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false, false
	}
	defer func() { _ = file.Close() }()
	current, fpOK := readCloserFingerprint(file, state.offset)
	if !fpOK || !bytes.Equal(current, state.fingerprint) {
		// The bytes before the cached offset changed: the file was rewritten, not
		// appended to. Rebuild from the window.
		return "", false, true
	}
	if size == state.offset {
		text, ok = closerTailText(state, size)
		return text, ok, false
	}
	buf := make([]byte, size-state.offset)
	n, readErr := file.ReadAt(buf, state.offset)
	if readErr != nil && readErr != io.EOF {
		return "", false, false
	}
	if int64(n) != size-state.offset {
		// The file shrank or changed under the stat: rebuild from the window.
		return "", false, true
	}
	start := 0
	for {
		idx := bytes.IndexByte(buf[start:], '\n')
		if idx < 0 {
			break
		}
		consumeCloserLine(state, buf[start:start+idx], state.offset+int64(start))
		start += idx + 1
	}
	state.offset += int64(start)
	fingerprint, fingerprintOK := readCloserFingerprint(file, state.offset)
	if !fingerprintOK {
		return "", false, false
	}
	state.fingerprint = fingerprint
	text, ok = closerTailText(state, size)
	return text, ok, false
}

// consumeCloserLine folds one complete line into the state. It applies the same
// rules as lastCloserText: blank lines are dropped, an undecodable line makes
// the tail unreadable, a `result` line moves the boundary, and an assistant
// line carrying text becomes the newest closer candidate.
// transcriptHead is the part of a transcript record consumeCloserLine reads
// before deciding whether a line can hold a closer.
//
// ⚠️ **It omits `message` on purpose.** transcriptRecord carries `message` as a
// json.RawMessage, so decoding a line into it copies the whole message value —
// and in a 256 KB events window only 29 of 642 lines were `assistant` and none
// `result`: the bytes were in `user` and `stream_event` lines the closer never
// reads. A struct without the field skips the value without copying it.
//
// It fails on exactly the lines transcriptRecord failed on: `message` is a
// json.RawMessage there, which accepts any valid JSON value, so the only fields
// whose types can reject a line are the three string fields this struct carries.
type transcriptHead struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Result    string `json:"result"`
}

// closerLineMarkers are the words a line must contain to possibly be an
// assistant or result record. A line with neither cannot carry a closer: the
// record's own `type` value would have to be one of the two words.
var closerLineMarkers = [][]byte{[]byte("assistant"), []byte("result")}

// closerLineEscapes is the only way a marker word can hide from a raw byte
// search: a JSON `\uXXXX` escape inside the `type` value.
var closerLineEscapes = []byte(`\u`)

// closerLineDecodable reports whether json.Unmarshal into transcriptRecord would
// succeed. It runs on the fast path for lines that cannot be a closer record:
// those still have to be rejected when malformed or wrongly typed, exactly as
// the full decode rejected them.
//
// transcriptRecord's fields are Type, Timestamp and Result (strings) and Message
// (a json.RawMessage, which accepts any valid JSON value), so a line is rejected
// iff it is not well-formed JSON, is not an object (null is a no-op for a
// struct), or one of the three string fields holds a non-string, non-null value.
// The syntax check is json.Valid rather than a hand-rolled scanner: a hand
// scanner accepted invalid escapes, raw control characters and malformed
// numbers that json.Unmarshal rejects, which broke parity on malformed lines.
// Only the field-type check below is hand-written, over a body json.Valid has
// already proved well-formed.
func closerLineDecodable(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false
	}
	if !json.Valid(trimmed) {
		return false
	}
	if trimmed[0] == 'n' {
		return true
	}
	if trimmed[0] != '{' {
		return false
	}
	i := skipJSONSpace(trimmed, 1)
	if i < len(trimmed) && trimmed[i] == '}' {
		return true
	}
	for i < len(trimmed) {
		key, next, ok := scanJSONStringRaw(trimmed, i)
		if !ok {
			return false
		}
		i = skipJSONSpace(trimmed, next)
		if i >= len(trimmed) || trimmed[i] != ':' {
			return false
		}
		i = skipJSONSpace(trimmed, i+1)
		if i >= len(trimmed) {
			return false
		}
		if closerKnownField(key) && trimmed[i] != '"' && trimmed[i] != 'n' {
			return false
		}
		next, ok = skipCloserValue(trimmed, i)
		if !ok {
			return false
		}
		i = skipJSONSpace(trimmed, next)
		if i >= len(trimmed) {
			return false
		}
		if trimmed[i] == '}' {
			return skipJSONSpace(trimmed, i+1) == len(trimmed)
		}
		if trimmed[i] != ',' {
			return false
		}
		i = skipJSONSpace(trimmed, i+1)
	}
	return false
}

// closerKnownField reports whether a top-level key names one of transcriptRecord's
// string fields, matched the way encoding/json matches a struct field: Unicode
// case folding after JSON escapes are decoded. A raw byte compare would miss
// `{"Type":123}` or `{"\u0074ype":123}`, which the full decode rejects but the
// fast path must reject too.
func closerKnownField(raw []byte) bool {
	if bytes.IndexByte(raw, '\\') < 0 {
		return bytes.EqualFold(raw, []byte("type")) ||
			bytes.EqualFold(raw, []byte("timestamp")) ||
			bytes.EqualFold(raw, []byte("result"))
	}
	var name string
	if json.Unmarshal(append(append([]byte{'"'}, raw...), '"'), &name) != nil {
		return false
	}
	return strings.EqualFold(name, "type") ||
		strings.EqualFold(name, "timestamp") ||
		strings.EqualFold(name, "result")
}

// skipCloserValue skips one JSON value without allocating: the context-free
// sibling of skipJSONValue for the closer line check.
func skipCloserValue(body []byte, i int) (int, bool) {
	if i >= len(body) {
		return i, false
	}
	switch body[i] {
	case '"':
		_, next, ok := scanJSONStringRaw(body, i)
		return next, ok
	case '{', '[':
		var backing [32]byte
		closers := backing[:0]
		for i < len(body) {
			switch body[i] {
			case '"':
				_, next, ok := scanJSONStringRaw(body, i)
				if !ok {
					return i, false
				}
				i = next
			case '{':
				closers = append(closers, '}')
				i++
			case '[':
				closers = append(closers, ']')
				i++
			case '}', ']':
				if len(closers) == 0 || body[i] != closers[len(closers)-1] {
					return i, false
				}
				closers = closers[:len(closers)-1]
				i++
				if len(closers) == 0 {
					return i, true
				}
			default:
				i++
			}
		}
		return i, false
	default:
		start := i
		for i < len(body) && !isJSONDelimiter(body[i]) {
			i++
		}
		return i, i > start
	}
}

func consumeCloserLine(state *closerTailState, line []byte, lineStart int64) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	// A marker word can be spelled with a `\u` escape (`"\u0072esult"` decodes
	// to `result`), which no raw byte search sees; such a line takes the decode
	// path so its decoded `type` decides. `\u` is rare, so the fast path still
	// covers the ordinary lines.
	if !bytes.Contains(trimmed, closerLineMarkers[0]) &&
		!bytes.Contains(trimmed, closerLineMarkers[1]) &&
		!bytes.Contains(trimmed, closerLineEscapes) {
		// Not a closer record — but an undecodable or wrongly typed line still
		// makes the tail unreadable, so the line is validated without
		// allocating a record.
		if !closerLineDecodable(trimmed) {
			state.badOffsets = append(state.badOffsets, lineStart)
		}
		state.resultNewest = false
		return
	}
	var head transcriptHead
	if json.Unmarshal(trimmed, &head) != nil {
		state.badOffsets = append(state.badOffsets, lineStart)
		state.resultNewest = false
		return
	}
	if head.Type == "result" {
		state.lastResultOffset = lineStart
		state.resultNewest = true
		state.resultText = ""
		if strings.TrimSpace(head.Result) != "" {
			state.resultText = head.Result
		}
		return
	}
	state.resultNewest = false
	if head.Type != "assistant" {
		return
	}
	if text := assistantMessageText(trimmed); strings.TrimSpace(text) != "" {
		state.lastAssistantOffset = lineStart
		state.assistantText = text
	}
}

// assistantMessageText returns the joined text blocks of an assistant line whose
// type/timestamp/result fields the head decode has already validated. It decodes
// only the message object, so it never copies the whole message into a
// json.RawMessage the way assistantTextBytes does.
func assistantMessageText(line []byte) string {
	var record struct {
		Message messageBody `json:"message"`
	}
	if json.Unmarshal(line, &record) != nil {
		return ""
	}
	return messageBodyText(record.Message)
}

// closerTailText resolves the state to the closer text for a file of size.
//
// The precedence is lastCloserText's: the newest assistant text after the last
// result wins; a result that is the newest non-blank line is the fallback when
// the current turn carries no assistant text; anything else is "".
func closerTailText(state *closerTailState, size int64) (string, bool) {
	windowStart := closerTailWindowStart(size)
	kept := state.badOffsets[:0]
	for _, offset := range state.badOffsets {
		if offset >= windowStart {
			kept = append(kept, offset)
		}
	}
	state.badOffsets = kept
	if len(state.badOffsets) > 0 {
		return "", false
	}
	resultInWindow := state.lastResultOffset >= windowStart
	assistantInWindow := state.lastAssistantOffset >= windowStart
	if resultInWindow {
		if assistantInWindow && state.lastAssistantOffset > state.lastResultOffset {
			return state.assistantText, true
		}
		if state.resultNewest && state.resultText != "" {
			return state.resultText, true
		}
		return "", true
	}
	if assistantInWindow {
		return state.assistantText, true
	}
	return "", true
}
