// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("IsMachineMessagePrompt", func() {
	ginkgo.DescribeTable("classifies a turn-starting prompt",
		func(text string, want bool) {
			gomega.Expect(IsMachineMessagePrompt(text)).To(gomega.Equal(want))
		},
		// the six machine-message kinds
		ginkgo.Entry("task notification",
			"<task-notification>\n<task-id>a</task-id>\n<status>completed</status>", true),
		ginkgo.Entry("system reminder",
			"<system-reminder>\nAbout the update above only: other background work is still running", true),
		ginkgo.Entry("slash-command envelope",
			"<command-name>/effort</command-name>\n<command-message>effort</command-message>", true),
		ginkgo.Entry("hook text",
			"Stop hook feedback:\n[claude-wrapper closer-gate-lint]: closer-gate-lint: ...", true),
		ginkgo.Entry("reload text",
			"(Reload of /vault-cli:sync-progress: nothing was run. Below is the text loaded earlier", true),
		ginkgo.Entry("local-command text",
			"<local-command-stdout>Compacted (ctrl+o to see full summary)</local-command-stdout>", true),
		ginkgo.Entry("peer-session message",
			"Another Claude session sent a message:\n<cross-session-message from=\"uds:/tmp/cc-socks/1.sock\" from-mode=\"prompting\">", true),
		ginkgo.Entry("cross-session envelope",
			"<cross-session-message from=\"uds:/tmp/cc-socks/1.sock\">", true),
		ginkgo.Entry("wake text",
			"Fleet wake: you are idle at the prompt with open work.", true),
		ginkgo.Entry("attention gate text",
			"attention gate: abc — approve: card `0123456789abcdef`", true),
		ginkgo.Entry("parked gate wake text",
			"Parked gate wake: a permission gate is parked for a worker you spawned", true),
		ginkgo.Entry("operator prompt", "y", false),
		ginkgo.Entry("operator prompt with leading space", "  maybe take a 10sec sample", false),
		ginkgo.Entry("slash-command body",
			"The **hard gate** between planning and execution. Refuses to flip", false),
		ginkgo.Entry("board-delivered operator answer",
			"Operator answer, via attention board: yes", false),
		ginkgo.Entry("operator interrupt", "[Request interrupted by user]", false),
	)
})

// promptLine builds a transcript user entry line at ts with a promptId.
func promptLine(ts time.Time, promptID, text string) string {
	return `{"type":"user","timestamp":"` + ts.UTC().Format(time.RFC3339Nano) +
		`","promptId":"` + promptID + `","message":{"content":` + jsonString(text) + `}}`
}

// queuedLine builds a queued_command attachment line at ts (no promptId).
func queuedLine(ts time.Time, prompt string) string {
	return `{"type":"attachment","timestamp":"` + ts.UTC().Format(time.RFC3339Nano) +
		`","attachment":{"type":"queued_command","prompt":` + jsonString(prompt) + `}}`
}

func jsonString(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

var _ = ginkgo.Describe("TabPromptKindAt", func() {
	closeTS := time.Date(2026, 12, 24, 9, 18, 40, 0, time.UTC)

	writeTranscript := func(lines ...string) string {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.jsonl", strings.Join(lines, "\n")+"\n")
		return filepath.Join(dir, "sid-1.jsonl")
	}

	ginkgo.It("reads the first prompt of the turn's promptId group as operator", func() {
		path := writeTranscript(
			promptLine(closeTS.Add(-500*time.Millisecond), "turn-op", "approve: create vault task"),
			promptLine(closeTS.Add(-100*time.Millisecond), "turn-op", "<system-reminder>x</system-reminder>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("classifies a turn a machine message started as machine", func() {
		path := writeTranscript(
			promptLine(closeTS.Add(-500*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"),
			queuedLine(closeTS.Add(-400*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("finds a prompt entry written 200 ms after the close as machine", func() {
		// The previous turn's prompt is operator; the close's own prompt is the
		// machine entry the harness writes just after the close line.
		path := writeTranscript(
			promptLine(closeTS.Add(-time.Second), "turn-prev", "previous operator prompt"),
			promptLine(closeTS.Add(200*time.Millisecond), "turn-now", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("finds a prompt entry written 200 ms after the close as operator", func() {
		// The previous turn's prompt is machine; the close's own prompt is the
		// operator entry the harness writes just after the close line.
		path := writeTranscript(
			promptLine(closeTS.Add(-time.Second), "turn-prev", "<system-reminder>x</system-reminder>"),
			promptLine(closeTS.Add(200*time.Millisecond), "turn-now", "approve: create vault task"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("keeps an operator turn operator when a queued command arrives mid-turn", func() {
		path := writeTranscript(
			promptLine(closeTS.Add(-300*time.Millisecond), "turn-op", "approve: create vault task"),
			queuedLine(closeTS.Add(100*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("falls back to the newest prompt when no entry carries a promptId", func() {
		path := writeTranscript(
			queuedLine(closeTS.Add(-100*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("ignores a prompt outside the window", func() {
		path := writeTranscript(
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-op", "approve"),
			promptLine(closeTS.Add(time.Hour), "turn-later", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("answers undecidable for a close whose prompt lies beyond the transcript reach", func() {
		saved := tabTranscriptMaxBytes
		tabTranscriptMaxBytes = 512
		ginkgo.DeferCleanup(func() { tabTranscriptMaxBytes = saved })
		// The prompt entry is older than the last read chunk (256 KB), so the
		// backwards walk never reaches it within the cap.
		path := writeTranscript(
			promptLine(closeTS.Add(-100*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"),
			`{"type":"assistant","timestamp":"`+closeTS.Add(-50*time.Millisecond).UTC().Format(time.RFC3339Nano)+`","message":{"content":`+jsonString(strings.Repeat("padding ", 40000))+`}}`,
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptUndecidable))
	})

	ginkgo.It("answers undecidable for a missing transcript", func() {
		gomega.Expect(TabPromptKindAt("", closeTS)).To(gomega.Equal(TabPromptUndecidable))
		gomega.Expect(TabPromptKindAt(
			filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.jsonl"), closeTS,
		)).To(gomega.Equal(TabPromptUndecidable))
	})
})

var _ = ginkgo.Describe("TabRecordWriter.promptKindFunc", func() {
	newWriter := func() *TabRecordWriter {
		return NewTabRecordWriter(nil, nil, nil, nil, "", "")
	}

	ginkgo.It("reads the transcript the open line recorded", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		writeTabFile(dir, "sid-1.jsonl",
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>")+"\n")
		classify := newWriter().promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("answers operator for a missing transcript", func() {
		classify := newWriter().promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify("", time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC))).
			To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("caches a decided classification per close line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		writeTabFile(dir, "sid-1.jsonl",
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>")+"\n")
		w := newWriter()
		classify := w.promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify(path, closeTS)).To(gomega.Equal(TabPromptMachine))
		// Rewrite the transcript with an operator prompt: the cached answer stands.
		writeTabFile(dir, "sid-1.jsonl",
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-op", "operator prompt")+"\n")
		gomega.Expect(classify(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})
})
