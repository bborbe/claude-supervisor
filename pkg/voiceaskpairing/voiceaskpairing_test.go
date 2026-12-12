// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package voiceaskpairing_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/voiceaskpairing"
)

func TestVoiceAskPairing(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Voice Ask Pairing Suite")
}

// writeTranscript renders `records` as a transcript file and returns its path.
func writeTranscript(dir string, records []map[string]any) string {
	path := filepath.Join(dir, "transcript.jsonl")
	var buffer strings.Builder
	for _, record := range records {
		encoded, err := json.Marshal(record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		buffer.Write(encoded)
		buffer.WriteString("\n")
	}
	gomega.Expect(os.WriteFile(path, []byte(buffer.String()), 0o600)).To(gomega.Succeed())
	return path
}

func say(stamp string, text string) map[string]any {
	return map[string]any{
		"timestamp": stamp,
		"message": map[string]any{"content": []map[string]any{{
			"type": "tool_use", "name": "mcp__tts__say", "input": map[string]any{"text": text},
		}}},
	}
}

func post(stamp string) map[string]any {
	return map[string]any{
		"timestamp": stamp,
		"message": map[string]any{"content": []map[string]any{{
			"type": "tool_use", "name": "Bash",
			"input": map[string]any{"command": "python3 scripts/attention-ask.py post --dedup-key k"},
		}}},
	}
}

// run invokes the command and returns its streams and exit code.
func run(argv ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := voiceaskpairing.Run(argv, &out, &errOut)
	return code, out.String(), errOut.String()
}

var _ = ginkgo.Describe("the question rule", func() {
	ginkgo.It("flags a question wherever the `?` sits", func() {
		for _, text := range []string{
			"The worker finished its audit. Want me to open the PR? It is ready on the branch.",
			"Two tasks share one session id. Should I split them, or leave both on it?",
			"The deploy is staged on dev. Can I promote it to prod now?",
		} {
			gomega.Expect(voiceaskpairing.IsQuestion(text)).To(gomega.BeTrue(), text)
		}
	})

	ginkgo.It("flags no statement, including one naming a verb", func() {
		for _, text := range []string{
			"The worker finished its audit and opened the PR.",
			"Recommended: approve the first option, the branch is green.",
			"Pick one when you are back; nothing is blocked meanwhile.",
		} {
			gomega.Expect(voiceaskpairing.IsQuestion(text)).To(gomega.BeFalse(), text)
		}
	})

	ginkgo.DescribeTable("a Bash command pairs only when it posts",
		func(command string, expected bool) {
			gomega.Expect(voiceaskpairing.IsPost(command)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("post", "python3 scripts/attention-ask.py post --dedup-key k", true),
		ginkgo.Entry("post-batch", "python3 scripts/attention-ask.py post-batch --dedup-key k", true),
		ginkgo.Entry("poll", "python3 scripts/attention-ask.py poll --dedup-key k", false),
		ginkgo.Entry("another script", "python3 scripts/closer-verdict.py post", false),
	)
})

var _ = ginkgo.Describe("pairing", func() {
	ginkgo.DescribeTable("a say is unpaired exactly when no post sits within the window",
		func(sayStamp, postStamp string, expected int) {
			dir := ginkgo.GinkgoT().TempDir()
			records := []map[string]any{say(sayStamp, "Want a worker on it?")}
			if postStamp != "" {
				records = append(records, post(postStamp))
			}
			_, unpaired := voiceaskpairing.Scan(writeTranscript(dir, records))
			gomega.Expect(unpaired).To(gomega.HaveLen(expected))
		},
		ginkgo.Entry("no post at all", "2026-10-02T10:00:00Z", "", 1),
		ginkgo.Entry("a post 40 s later", "2026-10-02T10:00:00Z", "2026-10-02T10:00:40Z", 0),
		ginkgo.Entry("a post 30 s earlier", "2026-10-02T10:00:00Z", "2026-10-02T09:59:30Z", 0),
		ginkgo.Entry("a post exactly on the window", "2026-10-02T10:00:00Z", "2026-10-02T10:01:00Z", 0),
		ginkgo.Entry("a post one second past it", "2026-10-02T10:00:00Z", "2026-10-02T10:01:01Z", 1),
	)

	ginkgo.It("counts an unparsable timestamp as unpaired, never as paired", func() {
		dir := ginkgo.GinkgoT().TempDir()
		records := []map[string]any{
			say("not-a-date", "Want a worker on it?"),
			post("2026-10-02T10:00:00Z"),
		}
		questions, unpaired := voiceaskpairing.Scan(writeTranscript(dir, records))
		gomega.Expect(questions).To(gomega.HaveLen(1))
		gomega.Expect(unpaired).To(gomega.HaveLen(1))
	})

	ginkgo.It("reads a line larger than a scanner's buffer", func() {
		// A `bufio.Scanner` stops silently at its cap, so a transcript holding one
		// oversized line would lose every say after it and the report would read clean.
		dir := ginkgo.GinkgoT().TempDir()
		big := strings.Repeat("x", 17*1024*1024)
		records := []map[string]any{
			say("2026-10-02T10:00:00Z", big+" continue?"),
			say("2026-10-02T11:00:00Z", "second question?"),
		}
		questions, _ := voiceaskpairing.Scan(writeTranscript(dir, records))
		gomega.Expect(questions).To(gomega.HaveLen(2))
	})

	ginkgo.It("treats a zone-less stamp as local time, as fromisoformat does", func() {
		// `datetime.fromisoformat` builds a NAIVE datetime for a zone-less stamp and
		// `.timestamp()` reads it in local time; parsing it as UTC would shift it.
		dir := ginkgo.GinkgoT().TempDir()
		local := time.Date(2026, 10, 2, 10, 0, 0, 0, time.Local)
		records := []map[string]any{
			say("2026-10-02T10:00:00", "Want a worker on it?"),
			post(local.Add(30 * time.Second).Format(time.RFC3339)),
		}
		_, unpaired := voiceaskpairing.Scan(writeTranscript(dir, records))
		gomega.Expect(unpaired).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("a stamp shape fromisoformat accepts is not read as unpaired",
		func(stamp string) {
			dir := ginkgo.GinkgoT().TempDir()
			records := []map[string]any{
				say(stamp, "Want a worker on it?"),
				post("2026-10-02T10:00:30Z"),
			}
			_, unpaired := voiceaskpairing.Scan(writeTranscript(dir, records))
			gomega.Expect(unpaired).To(gomega.BeEmpty())
		},
		ginkgo.Entry("an offset with no colon", "2026-10-02T10:00:00+0000"),
		ginkgo.Entry("a space separator", "2026-10-02 10:00:00+00:00"),
		ginkgo.Entry("no seconds", "2026-10-02T10:00Z"),
	)

	ginkgo.It("treats an unreadable transcript as empty rather than failing", func() {
		questions, unpaired := voiceaskpairing.Scan(filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.jsonl"))
		gomega.Expect(questions).To(gomega.BeEmpty())
		gomega.Expect(unpaired).To(gomega.BeEmpty())
	})

	ginkgo.It("truncates a flagged say to 120 characters, by rune and not by byte", func() {
		// The Python slices a str, so a multi-byte glyph counts once. A byte slice
		// would cut mid-rune and emit a different report for the same input.
		text := strings.Repeat("é", 100) + strings.Repeat("x", 40) + "?"
		dir := ginkgo.GinkgoT().TempDir()
		path := writeTranscript(dir, []map[string]any{say("2026-10-02T10:00:00Z", text)})

		code, stdout, _ := run(path)
		gomega.Expect(code).To(gomega.Equal(0))
		prefix := "UNPAIRED transcript.jsonl: "
		gomega.Expect(stdout).To(gomega.HavePrefix(prefix))
		reported := strings.SplitN(strings.TrimPrefix(stdout, prefix), "\n", 2)[0]
		gomega.Expect([]rune(reported)).To(gomega.HaveLen(120))
		gomega.Expect(reported).To(gomega.Equal(string([]rune(text)[:120])))
	})
})

// TestUnpairedCountIsDerivedFromTheConstructedTranscript is SC1's held-out case:
// the expected numbers are computed from the input this test builds at run time, so
// a lookup table keyed to the committed fixtures cannot satisfy it.
func TestUnpairedCountIsDerivedFromTheConstructedTranscript(t *testing.T) {
	for _, total := range []int{0, 1, 3, 8, 13} {
		total := total
		t.Run(fmt.Sprintf("says=%d", total), func(t *testing.T) {
			gomega.RegisterTestingT(t)
			dir := t.TempDir()
			base := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
			// Every say is two minutes after the last, so no two says can share a post
			// and the only pairing is the one this test plants.
			records := make([]map[string]any, 0, total*2)
			pairedCount := 0
			for index := 0; index < total; index++ {
				at := base.Add(time.Duration(index) * 2 * time.Minute)
				records = append(records, say(at.Format(time.RFC3339), fmt.Sprintf("Item %d done. Continue?", index)))
				// Every third say gets a post ten seconds after it.
				if index%3 == 0 {
					records = append(records, post(at.Add(10*time.Second).Format(time.RFC3339)))
					pairedCount++
				}
			}

			path := writeTranscript(dir, records)
			code, stdout, _ := run(path)
			gomega.Expect(code).To(gomega.Equal(0))

			unpairedCount := total - pairedCount
			want := fmt.Sprintf("questions=%d paired=%d unpaired=%d\n", total, pairedCount, unpairedCount)
			gomega.Expect(stdout).To(gomega.HaveSuffix(want))
			lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
			gomega.Expect(lines).To(gomega.HaveLen(unpairedCount + 1))
			for _, line := range lines[:unpairedCount] {
				gomega.Expect(line).To(gomega.HavePrefix("UNPAIRED transcript.jsonl: Item "))
			}
		})
	}
}
