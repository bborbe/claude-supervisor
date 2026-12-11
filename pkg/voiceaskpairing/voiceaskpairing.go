// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package voiceaskpairing flags voiced questions that never reached the attention
// board.
//
// Every question spoken to the operator through `mcp__tts__say` must also be an
// attention-board card (`attention-ask.py post`). A voice-only ask is lost the
// moment the operator is away from audio; the board is the durable inbox.
//
// The rule, in one place:
//
//   - **A question** is a `mcp__tts__say` whose text contains `?` anywhere. Not
//     "ends with `?`" — spoken asks put the question mid-text and keep talking
//     ("Want a worker on it? It's been idle since noon."). Measured 2026-10-02 over
//     228 sampled says: an ends-with rule caught 3, contains-`?` caught every ask.
//     No verb list: verbs ("approve", "pick") appear in statements as often as in
//     questions, so they add false positives without catching anything `?` misses.
//   - **Paired** means the same transcript holds a Bash `tool_use` running
//     `attention-ask.py post` (or `post-batch`) within PairWindow seconds of the
//     say, before or after — posting first and voicing second is just as good.
//
// It reports, it never enforces: nothing here blocks a `say`.
//
// ⚠️ Ported from the Python reader this command replaces; `docs/voice-asks.md` names this
// command as the rule's live detector. The Python's stdout is reproduced
// byte-for-byte, including its `--json` shape (Python's `json.dump(indent=2)` with
// `ensure_ascii=True` and its own float repr), because the port replaced a reader
// callers already parse.
package voiceaskpairing

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PairWindow is how far apart, in seconds, a say and its posting may sit.
const PairWindow = 60

// truncateAt is the number of characters of a say's text the report keeps.
const truncateAt = 120

// Say is one `mcp__tts__say` occurrence in a transcript. A nil TS is a record whose
// timestamp was absent or unparsable; such a say can never be paired.
type Say struct {
	TS   *float64
	Text string
}

// Flag is one unpaired question, as the report renders it.
type Flag struct {
	Transcript string
	TS         *float64
	Text       string
}

// record is the slice of a transcript line this scan reads.
type record struct {
	Timestamp json.RawMessage `json:"timestamp"`
	Message   *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// block is one content block of a transcript record.
type block struct {
	Type  string          `json:"type"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// IsQuestion reports whether a say's text asks something. Any `?` counts.
func IsQuestion(text string) bool {
	return strings.Contains(text, "?")
}

// IsPost reports whether a Bash command is an attention-card posting. `post-batch`
// counts; `poll` does not.
func IsPost(command string) bool {
	return strings.Contains(command, "attention-ask.py") && strings.Contains(command, " post")
}

// Scan returns the questions and the unpaired questions of one transcript.
//
// An unreadable transcript is an empty result, never an error: the reader's job is
// to report, and a file that vanished between the glob and the read says nothing
// about the asks inside it.
func Scan(path string) (questions, unpaired []Say) {
	says, posts := scanRecords(path)
	for _, say := range says {
		if !IsQuestion(say.Text) {
			continue
		}
		questions = append(questions, say)
		if say.TS == nil || !paired(say.TS, posts) {
			unpaired = append(unpaired, say)
		}
	}
	return questions, unpaired
}

// scanRecords collects every say and every posting time in one transcript.
//
// ⚠️ Lines are read with a `bufio.Reader`, never a `bufio.Scanner`: a Scanner
// silently stops at its buffer cap (16 MB by default here) and reports the truncation
// only through `Err()`, which this reader never surfaced — so a transcript holding one
// oversized line would lose every say after it, and the report would read clean. The
// Python iterates the file object and has no cap at all, so the port must not have one.
func scanRecords(path string) (says []Say, posts []*float64) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer handle.Close()

	reader := bufio.NewReader(handle)
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		// The Python prefilters on the substring, so a line carrying neither marker is
		// never parsed. Keeping the filter keeps the port's cost identical.
		if strings.Contains(line, "mcp__tts__say") || strings.Contains(line, "attention-ask.py") {
			rowSays, rowPosts := parseRecord(line)
			says = append(says, rowSays...)
			posts = append(posts, rowPosts...)
		}
		if readErr != nil {
			// A read error ends the scan with what was read, as a truncated file would.
			break
		}
	}
	return says, posts
}

// parseRecord reads one transcript line's says and postings.
func parseRecord(line string) (says []Say, posts []*float64) {
	var row record
	if json.Unmarshal([]byte(line), &row) != nil {
		return nil, nil
	}
	if row.Message == nil || len(row.Message.Content) == 0 {
		return nil, nil
	}
	var blocks []json.RawMessage
	if json.Unmarshal(row.Message.Content, &blocks) != nil {
		return nil, nil
	}
	stamp := timestampOf(row.Timestamp)
	for _, raw := range blocks {
		var one block
		if json.Unmarshal(raw, &one) != nil || one.Type != "tool_use" {
			continue
		}
		switch one.Name {
		case "mcp__tts__say":
			says = append(says, Say{TS: stamp, Text: inputString(one.Input, "text")})
		case "Bash":
			if IsPost(inputString(one.Input, "command")) {
				posts = append(posts, stamp)
			}
		}
	}
	return says, posts
}

// paired reports whether any posting sits within PairWindow of the say.
func paired(at *float64, posts []*float64) bool {
	for _, post := range posts {
		if post == nil {
			continue
		}
		delta := *post - *at
		if delta < 0 {
			delta = -delta
		}
		if delta <= PairWindow {
			return true
		}
	}
	return false
}

// DefaultTranscripts lists the transcripts modified in the last `days`, sorted.
func DefaultTranscripts(days float64) []string {
	cutoff := float64(time.Now().UnixNano())/1e9 - days*86400
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", "*.jsonl"))
	if err != nil {
		return nil
	}
	kept := make([]string, 0, len(matches))
	for _, path := range matches {
		info, statErr := os.Stat(path)
		if statErr != nil {
			continue
		}
		if float64(info.ModTime().UnixNano())/1e9 >= cutoff {
			kept = append(kept, path)
		}
	}
	sort.Strings(kept)
	return kept
}

// Run is `voice-ask-pairing [--days N] [--json] [TRANSCRIPT ...]`. It always exits 0
// once the arguments parse: the count is the result, and a report that failed would
// read as a clean week.
func Run(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("voice-ask-pairing", flag.ContinueOnError)
	flags.SetOutput(errOut)
	days := flags.Float64("days", 7, "scan transcripts modified in the last N days")
	asJSON := flags.Bool("json", false, "emit the report as JSON")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	files := flags.Args()
	if len(files) == 0 {
		files = DefaultTranscripts(*days)
	}

	totalQuestions := 0
	var flagged []Flag
	for _, path := range files {
		questions, unpaired := Scan(path)
		totalQuestions += len(questions)
		for _, say := range unpaired {
			flagged = append(flagged, Flag{
				Transcript: path,
				TS:         say.TS,
				Text:       truncate(say.Text, truncateAt),
			})
		}
	}

	if *asJSON {
		writeJSONReport(out, totalQuestions, flagged)
		return 0
	}
	for _, entry := range flagged {
		fmt.Fprintf(out, "UNPAIRED %s: %s\n", filepath.Base(entry.Transcript), entry.Text)
	}
	fmt.Fprintf(out, "questions=%d paired=%d unpaired=%d\n",
		totalQuestions, totalQuestions-len(flagged), len(flagged))
	return 0
}

// inputString reads one string field out of a tool_use input object.
func inputString(input json.RawMessage, key string) string {
	if len(input) == 0 {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return ""
	}
	raw, ok := fields[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

// timestampOf converts a record's `timestamp` to epoch seconds, or nil.
//
// Python's `datetime.fromisoformat` accepts a `Z` suffix, an offset, and a naive
// stamp (read as local time). The two fallbacks below cover the same ground.
func timestampOf(raw json.RawMessage) *float64 {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "Z", "+00:00")
	// ⚠️ `datetime.fromisoformat` also accepts a naive stamp (read as local time), an
	// offset with no colon, an hour-only clock and a date alone. Each layout below is a
	// shape it accepts; a stamp this misses would make a question unpaired that the
	// Python pairs, which is the direction that reports a phantom finding.
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02 15:04:05.999999999-0700",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05-0700",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04-0700",
		"2006-01-02 15:04-0700",
		"2006-01-02T15:04-07:00",
		"2006-01-02 15:04-07:00",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02T15",
		"2006-01-02 15",
		"2006-01-02",
	} {
		if stamp, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			value := float64(stamp.UnixNano()) / 1e9
			return &value
		}
	}
	return nil
}

// truncate keeps the first `limit` characters — characters, not bytes, because the
// Python slices a str and a multi-byte glyph must not change the report's length.
func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// writeJSONReport renders the `--json` shape. It is hand-built rather than
// `json.Marshal`ed because Python's `json.dump(indent=2)` differs from Go's encoder
// in three observable ways: it escapes non-ASCII, it does not escape `<`, `>`, `&`,
// and it prints a float with Python's own repr.
func writeJSONReport(out io.Writer, questions int, flags []Flag) {
	var buffer strings.Builder
	buffer.WriteString("{\n")
	fmt.Fprintf(&buffer, "  \"questions\": %d,\n", questions)
	fmt.Fprintf(&buffer, "  \"unpaired\": %d,\n", len(flags))
	if len(flags) == 0 {
		buffer.WriteString("  \"flags\": []\n")
	} else {
		buffer.WriteString("  \"flags\": [\n")
		for index, flag := range flags {
			buffer.WriteString("    {\n")
			fmt.Fprintf(&buffer, "      \"transcript\": %s,\n", pyJSONString(flag.Transcript))
			fmt.Fprintf(&buffer, "      \"ts\": %s,\n", pyJSONFloat(flag.TS))
			fmt.Fprintf(&buffer, "      \"text\": %s\n", pyJSONString(flag.Text))
			buffer.WriteString("    }")
			if index < len(flags)-1 {
				buffer.WriteString(",")
			}
			buffer.WriteString("\n")
		}
		buffer.WriteString("  ]\n")
	}
	buffer.WriteString("}\n")
	_, _ = io.WriteString(out, buffer.String())
}

// pyJSONString quotes a string the way Python's `json.dump(ensure_ascii=True)` does.
func pyJSONString(text string) string {
	var buffer strings.Builder
	buffer.WriteByte('"')
	for _, char := range text {
		switch char {
		case '"':
			buffer.WriteString(`\"`)
		case '\\':
			buffer.WriteString(`\\`)
		case '\b':
			buffer.WriteString(`\b`)
		case '\f':
			buffer.WriteString(`\f`)
		case '\n':
			buffer.WriteString(`\n`)
		case '\r':
			buffer.WriteString(`\r`)
		case '\t':
			buffer.WriteString(`\t`)
		default:
			if char < 0x20 || char > 0x7e {
				if char > 0xffff {
					high, low := utf16Surrogates(char)
					fmt.Fprintf(&buffer, `\u%04x\u%04x`, high, low)
					continue
				}
				fmt.Fprintf(&buffer, `\u%04x`, char)
				continue
			}
			buffer.WriteRune(char)
		}
	}
	buffer.WriteByte('"')
	return buffer.String()
}

// pyJSONFloat renders a float the way Python's `json.dump` does — `null` for nil,
// and otherwise `repr()`, which keeps a trailing `.0` on an integral value.
func pyJSONFloat(value *float64) string {
	if value == nil {
		return "null"
	}
	return pyFloatRepr(*value)
}

// pyFloatRepr is CPython's `repr(float)`: the shortest round-tripping decimal, fixed
// notation while the decimal point sits within (-4, 16], exponent notation outside
// that, and a trailing `.0` on an integral value.
func pyFloatRepr(value float64) string {
	switch {
	case value != value:
		return "NaN"
	case value > math.MaxFloat64:
		return "Infinity"
	case value < -math.MaxFloat64:
		return "-Infinity"
	case value == 0:
		if strconv.FormatFloat(value, 'f', -1, 64) == "-0" {
			return "-0.0"
		}
		return "0.0"
	}

	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	mantissa, exponentText, found := strings.Cut(scientific, "e")
	if !found {
		return scientific
	}
	exponent, err := strconv.Atoi(exponentText)
	if err != nil {
		return scientific
	}
	negative := strings.HasPrefix(mantissa, "-")
	mantissa = strings.TrimPrefix(mantissa, "-")
	digits := strings.Replace(mantissa, ".", "", 1)
	point := exponent + 1

	var rendered string
	if point <= -4 || point > 16 {
		rendered = digits[:1]
		if len(digits) > 1 {
			rendered += "." + digits[1:]
		}
		sign := "+"
		if exponent < 0 {
			sign = "-"
			exponent = -exponent
		}
		rendered += fmt.Sprintf("e%s%02d", sign, exponent)
	} else {
		switch {
		case point <= 0:
			rendered = "0." + strings.Repeat("0", -point) + digits
		case point >= len(digits):
			rendered = digits + strings.Repeat("0", point-len(digits)) + ".0"
		default:
			rendered = digits[:point] + "." + digits[point:]
		}
	}
	if negative {
		return "-" + rendered
	}
	return rendered
}

// utf16Surrogates splits an astral code point the way Python's `\uXXXX\uXXXX`
// escaping does.
func utf16Surrogates(char rune) (rune, rune) {
	value := char - 0x10000
	return 0xd800 + (value >> 10), 0xdc00 + (value & 0x3ff)
}
