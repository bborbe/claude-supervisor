// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strings"
	"time"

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
})
