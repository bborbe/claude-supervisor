// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stuckidle

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const testSession = "12345678-1234-1234-1234-123456789abc"

// fixturePath returns the absolute path of a testdata file.
func fixturePath(name string) string {
	path, err := filepath.Abs(filepath.Join("testdata", name))
	gomega.Expect(err).To(gomega.BeNil())
	return path
}

// expected reads a captured Python render and resolves its two dynamic slots.
//
// The transcript path and the mtime are the only values a checkout can move, so
// they are placeholders rather than literals — everything else is byte-for-byte
// the Python's own output.
func expected(name, transcript string, mtime int64, haveMTime bool) string {
	body, err := os.ReadFile(filepath.Join("testdata", name+".out"))
	gomega.Expect(err).To(gomega.BeNil())
	text := strings.ReplaceAll(string(body), "<TRANSCRIPT>", transcript)
	mtimeText := "none"
	if haveMTime {
		mtimeText = strconv.FormatInt(mtime, 10)
	}
	return strings.ReplaceAll(text, "<MTIME>", mtimeText)
}

var _ = ginkgo.Describe("stuck idle", func() {
	ginkgo.DescribeTable("matches the Python on a captured fixture",
		func(fixture, transcriptName, taskName string, previousDelta int64, previousIsNone bool) {
			transcript := fixturePath(transcriptName)
			// No assertion on haveMTime: a fixture whose transcript went missing
			// renders `mtime=none` and fails the byte comparison below, which is a
			// louder signal than a precondition that the missing-transcript case
			// cannot satisfy.
			mtime, haveMTime := TranscriptMTime(transcript)

			previous := strconv.FormatInt(mtime+previousDelta, 10)
			if previousIsNone {
				previous = "none"
			}

			var stdout, stderr bytes.Buffer
			code := RunCLI(&stdout, &stderr, []string{
				"--session", testSession,
				"--task", fixturePath(taskName),
				"--transcript", transcript,
				"--previous-mtime", previous,
			})

			gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
			gomega.Expect(stdout.String()).To(gomega.Equal(expected(fixture, transcript, mtime, haveMTime)))
		},
		ginkgo.Entry("two unchanged rounds with no tool and no wait is stuck",
			"stuck", "transcript_idle.jsonl", "task_open.md", int64(0), false),
		ginkgo.Entry("a moved transcript is not stuck",
			"changed", "transcript_idle.jsonl", "task_open.md", int64(-100), false),
		ginkgo.Entry("a tool in flight is not stuck",
			"inflight", "transcript_inflight.jsonl", "task_open.md", int64(0), false),
		ginkgo.Entry("a declared wait is not stuck",
			"waiting", "transcript_idle.jsonl", "task_waiting.md", int64(0), false),
		ginkgo.Entry("a missing transcript is unverifiable",
			"unverifiable_missing", "no_such_transcript.jsonl", "task_open.md", int64(0), true),
		ginkgo.Entry("an unreadable task file is unverifiable",
			"unverifiable_task", "transcript_idle.jsonl", "no_such_task.md", int64(0), false),
	)

	ginkgo.DescribeTable("refuses a bad invocation with exit 2",
		func(args []string) {
			var stdout, stderr bytes.Buffer
			gomega.Expect(RunCLI(&stdout, &stderr, args)).To(gomega.Equal(ExitUsage))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("a session id shorter than 8 characters", []string{
			"--session", "abc", "--task", "x",
		}),
		ginkgo.Entry("no task", []string{"--session", testSession}),
		ginkgo.Entry("a previous-mtime that is not an integer", []string{
			"--session", testSession, "--task", "x", "--previous-mtime", "soon",
		}),
		ginkgo.Entry("a stray positional argument", []string{
			"--session", testSession, "--task", "x", "extra",
		}),
	)

	ginkgo.DescribeTable("renders a task name the way Python's repr does",
		func(path, want string) {
			gomega.Expect(pyRepr(pyBasename(path))).To(gomega.Equal(want))
		},
		ginkgo.Entry("a plain name", "task_open.md", `'task_open.md'`),
		// An apostrophe and no double quote: Python chooses double quotes.
		ginkgo.Entry("an apostrophe name",
			"/vault/Cut the attention-controller's GC-Bound CPU.md",
			`"Cut the attention-controller's GC-Bound CPU.md"`),
		ginkgo.Entry("a trailing separator", "/vault/tasks/", `''`),
	)

	ginkgo.It("clears only the call a result names", func() {
		// Two calls in flight, answered out of order: the survivor is the one with
		// no matching result, not simply the last one seen.
		pending := []pendingCall{{id: "a", name: "Bash"}, {id: "b", name: "Read"}}
		pending = applyResult(pending, map[string]any{"tool_use_id": "a"})
		gomega.Expect(pending).To(gomega.HaveLen(1))
		gomega.Expect(pending[0].name).To(gomega.Equal("Read"))
	})

	ginkgo.It("treats a legacy result with no id as abandoning every earlier call", func() {
		pending := []pendingCall{{id: "a", name: "Bash"}}
		gomega.Expect(applyResult(pending, map[string]any{})).To(gomega.BeEmpty())
	})

	ginkgo.It("counts an unchanged reading as two rounds", func() {
		previous := int64(100)
		gomega.Expect(UnchangedRounds(100, true, &previous)).To(gomega.Equal(UnchangedRoundsRequired))
		gomega.Expect(UnchangedRounds(101, true, &previous)).To(gomega.Equal(1))
		gomega.Expect(UnchangedRounds(0, false, &previous)).To(gomega.Equal(1))
	})
})
