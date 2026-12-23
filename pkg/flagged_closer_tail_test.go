// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// appendCloserLines appends the given lines to path and backdates the mtime so
// the closer cache serves the next read as fresh.
func appendCloserLines(path string, lines ...string) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	_, err = file.WriteString(strings.Join(lines, ""))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(file.Close()).To(gomega.Succeed())
	old := time.Now().Add(-10 * time.Second)
	gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
}

// expectCloserMatchesFullRead asserts the incremental cache answers exactly what
// the full-window read (lastCloserText) answers for the file on disk.
func expectCloserMatchesFullRead(tick *FlaggedTick, path string) string {
	want, ok := lastCloserText(path)
	got := tick.cachedLastCloser(path)
	if ok {
		gomega.Expect(got).To(gomega.Equal(want))
	} else {
		gomega.Expect(got).To(gomega.BeEmpty())
	}
	return got
}

var _ = ginkgo.Describe("the incremental closer tail cache", func() {
	ginkgo.It("matches the full-window read across appends", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())

		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"closer-1"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-1"))

		// A trailing result is the fallback when the turn carries no assistant text.
		appendCloserLines(path, `{"type":"result","result":"result-1"}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("result-1"))

		// A record after the result makes the result belong to a finished turn.
		appendCloserLines(path, `{"type":"stream_event","event":{"type":"message_stop"}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())

		// An assistant text after the result wins over the result.
		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"closer-2"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-2"))

		// Tool-only and empty-text assistant records do not displace the closer.
		appendCloserLines(
			path,
			`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}`+"\n",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"   "}]}}`+"\n",
		)
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-2"))

		// An empty result moves the boundary and clears the fallback.
		appendCloserLines(path, `{"type":"result","result":""}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())

		// Blank lines after a result do not clear its fallback.
		appendCloserLines(path, `{"type":"result","result":"result-2"}`+"\n", "\n", "   \n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("result-2"))
	})

	ginkgo.It("leaves a partial trailing line unread until it completes", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"closer-1"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-1"))

		// A write in flight (no newline yet) is ignored.
		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"partial`)
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-1"))

		// Completed, it becomes the new closer.
		appendCloserLines(path, `"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("partial"))
	})

	ginkgo.It("treats an undecodable line in the window as unreadable until it slides out", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"closer-1"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-1"))

		appendCloserLines(path, "not json\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())

		// A full window of new records pushes the bad line out of the tail.
		line := strings.Repeat("x", 4000)
		lines := make([]string, 0, 70)
		for range 70 {
			lines = append(lines, `{"type":"stream_event","event":{"text":"`+line+`"}}`+"\n")
		}
		appendCloserLines(path, lines...)
		expectCloserMatchesFullRead(tick, path)
	})

	ginkgo.It("matches the full-window read across a sliding window", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(
			path,
			`{"type":"result","result":"old-result"}`+"\n",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"old-closer"}]}}`+"\n",
		)
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("old-closer"))

		// Grow the file in chunks that keep the offset inside the window, then
		// push the old records out of it.
		line := strings.Repeat("y", 20000)
		for range 16 {
			appendCloserLines(path, `{"type":"stream_event","event":{"text":"`+line+`"}}`+"\n")
			expectCloserMatchesFullRead(tick, path)
		}
		// The old records are outside the 256 KB window now; nothing in the
		// window carries a closer.
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())

		// An assistant text inside the window is the closer.
		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"new-closer"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("new-closer"))
	})

	ginkgo.It("rebuilds after the file is replaced or shrinks", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"closer-1"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("closer-1"))

		// Replaced inode with longer content.
		replacement := filepath.Join(dir, "replacement.jsonl")
		appendCloserLines(
			replacement,
			`{"type":"result","result":"replacement-result"}`+"\n",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"replacement-closer"}]}}`+"\n",
		)
		gomega.Expect(os.Rename(replacement, path)).To(gomega.Succeed())
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("replacement-closer"))

		// Truncated in place.
		gomega.Expect(os.WriteFile(path, []byte(`{"type":"result","result":"tiny"}`+"\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("tiny"))
	})

	ginkgo.It("re-reads a same-size rewrite whose mtime moved", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		old := time.Now().Add(-10 * time.Second)
		gomega.Expect(os.WriteFile(path, []byte(`{"type":"result","result":"aaaa"}`+"\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		tick := &FlaggedTick{}
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("aaaa"))

		gomega.Expect(os.WriteFile(path, []byte(`{"type":"result","result":"bbbb"}`+"\n"), 0o644)).To(gomega.Succeed())
		later := time.Now().Add(-5 * time.Second)
		gomega.Expect(os.Chtimes(path, later, later)).To(gomega.Succeed())
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("bbbb"))
	})

	ginkgo.It("rebuilds when a larger in-place rewrite changes the bytes before the offset", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"result","result":"aaaa"}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("aaaa"))

		// Same inode, larger than before, different content before the old offset.
		old := time.Now().Add(-10 * time.Second)
		rewritten := `{"type":"result","result":"bbbb"}` + "\n" +
			`{"type":"assistant","message":{"content":[{"type":"text","text":"newer"}]}}` + "\n"
		gomega.Expect(os.WriteFile(path, []byte(rewritten), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("newer"))
	})

	ginkgo.It("reads a large file whose result sits inside the window", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		filler := `{"type":"stream_event","event":{"text":"` + strings.Repeat("z", 20000) + `"}}` + "\n"
		lines := make([]string, 0, 20)
		for range 20 {
			lines = append(lines, filler)
		}
		lines = append(lines, `{"type":"result","result":"end-result"}`+"\n")
		appendCloserLines(path, lines...)
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("end-result"))

		// A record after the result moves the result out of the fallback.
		appendCloserLines(path, `{"type":"system","subtype":"status"}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.BeEmpty())
	})

	// ⚠️ The closer line decode reads a head-only record (type, timestamp,
	// result) so a line's `message` value is not copied. These lines pin that the
	// head decode rejects exactly the lines the full record decode rejected:
	// a non-string type, timestamp or result, and unparseable JSON.
	ginkgo.It("matches the full-window read on malformed and wrong-typed lines", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"first"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("first"))

		// Each bad line is tried in its own file, so the empty answer is
		// attributable to that line rather than to an earlier one still in the
		// window.
		closerLine := `{"type":"assistant","message":{"content":[{"type":"text","text":"first"}]}}` + "\n"
		badLines := []string{
			`{"type":123}` + "\n",
			`{"type":"assistant","timestamp":42,"message":{"content":[{"type":"text","text":"x"}]}}` + "\n",
			`{"type":"system","result":false}` + "\n",
			`{"TYPE":123}` + "\n",
			`{"\u0074ype":123}` + "\n",
			`{"type":"assistant","message":` + "\n",
			`not json` + "\n",
		}
		for _, bad := range badLines {
			fresh := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
			gomega.Expect(os.WriteFile(fresh, nil, 0o644)).To(gomega.Succeed())
			freshTick := &FlaggedTick{}
			appendCloserLines(fresh, closerLine, bad)
			// Both reads treat an undecodable line in the window as unreadable.
			gomega.Expect(expectCloserMatchesFullRead(freshTick, fresh)).To(gomega.BeEmpty())
		}

		// A valid line with a differently cased field name is accepted by both.
		goodPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(goodPath, nil, 0o644)).To(gomega.Succeed())
		goodTick := &FlaggedTick{}
		appendCloserLines(goodPath, closerLine, `{"Type":"system","Timestamp":"x"}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(goodTick, goodPath)).To(gomega.Equal("first"))

		// A wrong-typed `message` is accepted by both reads (transcriptRecord
		// carries it as a json.RawMessage) and carries no text, so the earlier
		// closer stays the answer.
		for _, oddMessage := range []string{
			`{"type":"assistant","message":"oops"}`,
			`{"type":"assistant","message":123}`,
			`{"type":"assistant","message":[1,2]}`,
			`{"type":"assistant","message":null}`,
		} {
			oddPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
			gomega.Expect(os.WriteFile(oddPath, nil, 0o644)).To(gomega.Succeed())
			oddTick := &FlaggedTick{}
			appendCloserLines(oddPath, closerLine, oddMessage+"\n")
			gomega.Expect(expectCloserMatchesFullRead(oddTick, oddPath)).To(gomega.Equal("first"))
		}

		// Push the bad lines out of the 256 KB window; a closer inside the
		// window is read again and matches the full-window read.
		appendCloserLines(path, badLines...)
		filler := `{"type":"stream_event","event":{"text":"` + strings.Repeat("q", 20000) + `"}}` + "\n"
		for range 16 {
			appendCloserLines(path, filler)
		}
		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"after"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("after"))
	})

	// ⚠️ The window starts mid-record here: the partial first line is dropped by
	// the full-window read and by the reset, and the advance must agree.
	ginkgo.It("matches the full-window read when the window edge cuts a record", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		// ~200 KB of filler, then one ~100 KB record that the 256 KB window
		// start lands inside, then the closer records.
		filler := `{"type":"stream_event","event":{"text":"` + strings.Repeat("w", 20000) + `"}}` + "\n"
		lines := make([]string, 0, 12)
		for range 10 {
			lines = append(lines, filler)
		}
		lines = append(
			lines,
			`{"type":"stream_event","event":{"text":"`+strings.Repeat("v", 100000)+`"}}`+"\n",
			`{"type":"result","result":"edge-result"}`+"\n",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"edge-closer"}]}}`+"\n",
		)
		appendCloserLines(path, lines...)
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("edge-closer"))

		// Append across the window edge again and confirm both reads agree.
		for range 8 {
			appendCloserLines(path, filler)
			expectCloserMatchesFullRead(tick, path)
		}
		appendCloserLines(path, `{"type":"assistant","message":{"content":[{"type":"text","text":"later"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("later"))
	})

	// A closer's `type` value can be spelled with JSON `\u` escapes, so a raw
	// byte search for the marker word misses it: the line must still take the
	// decode path and produce the same closer as the full-window read.
	ginkgo.It("matches the full-window read when a closer's type is unicode-escaped", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "events.jsonl")
		gomega.Expect(os.WriteFile(path, nil, 0o644)).To(gomega.Succeed())
		tick := &FlaggedTick{}

		appendCloserLines(path, `{"type":"\u0072esult","result":"escaped-result"}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("escaped-result"))

		appendCloserLines(path,
			`{"type":"assi\u0073tant","message":{"content":[{"type":"text","text":"escaped-assistant"}]}}`+"\n")
		gomega.Expect(expectCloserMatchesFullRead(tick, path)).To(gomega.Equal("escaped-assistant"))
	})
})

// oldConsumeCloserLine is the previous full-record decode, kept as the
// benchmark baseline for the head-only decode.
func oldConsumeCloserLine(state *closerTailState, line []byte, lineStart int64) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	var record transcriptRecord
	if json.Unmarshal(trimmed, &record) != nil {
		state.badOffsets = append(state.badOffsets, lineStart)
		state.resultNewest = false
		return
	}
	if record.Type == "result" {
		state.lastResultOffset = lineStart
		state.resultNewest = true
		state.resultText = ""
		if strings.TrimSpace(record.Result) != "" {
			state.resultText = record.Result
		}
		return
	}
	state.resultNewest = false
	if record.Type != "assistant" {
		return
	}
	if text := assistantTextBytes(trimmed); strings.TrimSpace(text) != "" {
		state.lastAssistantOffset = lineStart
		state.assistantText = text
	}
}

// BenchmarkConsumeCloserWindow measures one 256 KB window parse against the
// previous full-record decode on a real events file (CLOSER_BENCH_EVENTS).
func BenchmarkConsumeCloserWindow(b *testing.B) {
	path := os.Getenv("CLOSER_BENCH_EVENTS")
	if path == "" {
		b.Skip("set CLOSER_BENCH_EVENTS to an events.jsonl path")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	if len(body) > int(reapcloser.WindowBytes) {
		body = body[len(body)-int(reapcloser.WindowBytes):]
	}
	if i := bytes.IndexByte(body, '\n'); i >= 0 {
		body = body[i+1:]
	}
	lines := bytes.Split(body, []byte("\n"))
	b.Run("head", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			state := newCloserTailState()
			var off int64
			for _, line := range lines {
				consumeCloserLine(state, line, off)
				off += int64(len(line)) + 1
			}
		}
	})
	b.Run("old", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			state := newCloserTailState()
			var off int64
			for _, line := range lines {
				oldConsumeCloserLine(state, line, off)
				off += int64(len(line)) + 1
			}
		}
	})
}

// closerLineDecodable stands in for json.Unmarshal into transcriptRecord on the
// fast path, so it must accept and reject exactly the lines the full decode
// does. The malformed-JSON entries are the ones a hand-rolled scanner accepted
// while json.Unmarshal rejected them.
var _ = ginkgo.DescribeTable("closerLineDecodable matches json.Unmarshal into transcriptRecord",
	func(line string) {
		var record transcriptRecord
		want := json.Unmarshal([]byte(line), &record) == nil
		gomega.Expect(closerLineDecodable([]byte(line))).To(gomega.Equal(want))
	},
	ginkgo.Entry("valid object", `{"type":"user","timestamp":"x","message":{"content":[]}}`),
	ginkgo.Entry("valid with unknown field", `{"a":"ok","b":2}`),
	ginkgo.Entry("empty object", `{}`),
	ginkgo.Entry("null", `null`),
	ginkgo.Entry("null with whitespace", "  null  "),
	ginkgo.Entry("string field null", `{"type":null}`),
	ginkgo.Entry("escaped valid surrogate", `{"a":"\ud800"}`),
	ginkgo.Entry("invalid utf8 in string", "{\"a\":\"\xff\"}"),
	ginkgo.Entry("case-insensitive wrong type", `{"TYPE":123}`),
	ginkgo.Entry("escaped key wrong type", `{"\u0074ype":123}`),
	ginkgo.Entry("unicode fold key wrong type", `{"Tİmeſtamp":123}`),
	ginkgo.Entry("wrong type number", `{"type":123}`),
	ginkgo.Entry("wrong type bool", `{"type":true}`),
	ginkgo.Entry("wrong type array", `{"result":[1]}`),
	ginkgo.Entry("message accepts any value", `{"message":123}`),
	ginkgo.Entry("message array", `{"message":[1,{"a":2}]}`),
	ginkgo.Entry("invalid escape", `{"a":"\q"}`),
	ginkgo.Entry("raw tab in string", "{\"a\":\"\t\"}"),
	ginkgo.Entry("leading zero number", `{"a":01}`),
	ginkgo.Entry("trailing comma", `{"a":1,}`),
	ginkgo.Entry("dangling minus", `{"a":-}`),
	ginkgo.Entry("dangling exponent", `{"a":1e}`),
	ginkgo.Entry("short unicode escape", `{"a":"\u12"}`),
	ginkgo.Entry("nested malformed number", `{"a":{"b":01}}`),
	ginkgo.Entry("nested trailing comma", `{"a":[1,2,]}`),
	ginkgo.Entry("bad literal", `{"a":tru}`),
	ginkgo.Entry("truncated literal", `{"a":nul}`),
	ginkgo.Entry("top-level number", `123`),
	ginkgo.Entry("top-level array", `[]`),
	ginkgo.Entry("top-level string", `"x"`),
	ginkgo.Entry("top-level true", `true`),
	ginkgo.Entry("trailing garbage", `{"a":1} x`),
	ginkgo.Entry("truncated object", `{"a":1`),
	ginkgo.Entry("empty", ``),
	ginkgo.Entry("not json", `not json`),
)

// assistantMessageText runs only on lines whose head decode already passed, so
// for every such line it must produce the same text as assistantTextBytes.
var _ = ginkgo.DescribeTable("assistantMessageText matches assistantTextBytes on decodable lines",
	func(line string) {
		var head transcriptHead
		gomega.Expect(json.Unmarshal([]byte(line), &head)).To(gomega.Succeed())
		gomega.Expect(assistantMessageText([]byte(line))).To(gomega.Equal(assistantTextBytes([]byte(line))))
	},
	ginkgo.Entry("one text block", `{"type":"assistant","message":{"content":[{"type":"text","text":"hello"}]}}`),
	ginkgo.Entry("two text blocks joined", `{"type":"assistant","message":{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}}`),
	ginkgo.Entry("mixed blocks ignore non-text", `{"type":"assistant","message":{"content":[{"type":"tool_use","text":"x"},{"type":"text","text":"y"}]}}`),
	ginkgo.Entry("tool_use only", `{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`),
	ginkgo.Entry("empty content", `{"type":"assistant","message":{"content":[]}}`),
	ginkgo.Entry("missing message", `{"type":"assistant"}`),
	ginkgo.Entry("null message", `{"type":"assistant","message":null}`),
	ginkgo.Entry("message is a string", `{"type":"assistant","message":"oops"}`),
	ginkgo.Entry("message is a number", `{"type":"assistant","message":123}`),
	ginkgo.Entry("message is an array", `{"type":"assistant","message":[1,2]}`),
	ginkgo.Entry("result line with message", `{"type":"result","result":"r","message":{"content":[{"type":"text","text":"m"}]}}`),
	ginkgo.Entry("uppercase key", `{"TYPE":"assistant","MESSAGE":{"content":[{"type":"text","text":"u"}]}}`),
)
