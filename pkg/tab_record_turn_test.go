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

// assistantPaddingLine builds a non-user transcript line with `chars` of
// content, used to push two user entries into different 256 KB regions.
func assistantPaddingLine(ts time.Time, chars int) string {
	return `{"type":"assistant","timestamp":"` + ts.UTC().Format(time.RFC3339Nano) +
		`","message":{"content":` + jsonString(strings.Repeat("x", chars)) + `}}`
}

func writeTranscriptFile(lines ...string) string {
	dir := ginkgo.GinkgoT().TempDir()
	writeTabFile(dir, "sid-1.jsonl", strings.Join(lines, "\n")+"\n")
	return filepath.Join(dir, "sid-1.jsonl")
}

var _ = ginkgo.Describe("TabPromptKindAt (prompt-time close)", func() {
	closeTS := time.Date(2026, 12, 24, 9, 18, 40, 0, time.UTC)

	ginkgo.It("reads the first prompt of the turn's promptId group as operator", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-500*time.Millisecond), "turn-op", "approve: create vault task"),
			promptLine(closeTS.Add(-100*time.Millisecond), "turn-op", "<system-reminder>x</system-reminder>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("classifies a turn a machine message started as machine", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-500*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"),
			queuedLine(closeTS.Add(-400*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("finds a prompt entry written 200 ms after the close as machine", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-time.Second), "turn-prev", "previous operator prompt"),
			promptLine(closeTS.Add(200*time.Millisecond), "turn-now", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("finds a prompt entry written 200 ms after the close as operator", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-time.Second), "turn-prev", "<system-reminder>x</system-reminder>"),
			promptLine(closeTS.Add(200*time.Millisecond), "turn-now", "approve: create vault task"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("takes the entry nearest the close: operator at the close, machine 2 s later", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(100*time.Millisecond), "turn-op", "approve: create vault task"),
			promptLine(closeTS.Add(2*time.Second), "turn-next", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("takes the entry nearest the close: machine at the close, operator 2 s later", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(100*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"),
			promptLine(closeTS.Add(2*time.Second), "turn-next", "approve: create vault task"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("keeps the window across a 256 KB region boundary: nearer entry first", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-time.Second), "turn-a", "approve: create vault task"),
			assistantPaddingLine(closeTS.Add(500*time.Millisecond), 300000),
			promptLine(closeTS.Add(2*time.Second), "turn-b", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("keeps the window across a 256 KB region boundary: nearer entry second", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-time.Second), "turn-a", "<task-notification>x</task-notification>"),
			assistantPaddingLine(closeTS.Add(500*time.Millisecond), 300000),
			promptLine(closeTS.Add(2*time.Second), "turn-b", "approve: create vault task"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("keeps an operator turn operator when a queued command arrives mid-turn", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-300*time.Millisecond), "turn-op", "approve: create vault task"),
			queuedLine(closeTS.Add(100*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("falls back to the newest prompt when no entry carries a promptId", func() {
		path := writeTranscriptFile(
			queuedLine(closeTS.Add(-100*time.Millisecond), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("ignores a prompt outside the window", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-op", "approve"),
			promptLine(closeTS.Add(time.Hour), "turn-later", "<task-notification>x</task-notification>"),
		)
		gomega.Expect(TabPromptKindAt(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("answers undecidable for a close whose prompt lies beyond the transcript reach", func() {
		saved := tabTranscriptMaxBytes
		tabTranscriptMaxBytes = 512
		ginkgo.DeferCleanup(func() { tabTranscriptMaxBytes = saved })
		path := writeTranscriptFile(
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

var _ = ginkgo.Describe("TabPromptKindBeforeClose (turn-end close)", func() {
	closeTS := time.Date(2026, 12, 24, 9, 20, 0, 0, time.UTC)

	ginkgo.It("classifies an operator prompt that started the turn as operator", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-2*time.Minute), "turn-op", "approve: create vault task"),
			promptLine(closeTS.Add(-time.Minute), "turn-op", "Create one task file in the vault"),
		)
		gomega.Expect(TabPromptKindBeforeClose(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("classifies a machine message that started the turn as machine", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-2*time.Minute), "turn-machine", "<system-reminder>x</system-reminder>"),
			queuedLine(closeTS.Add(-time.Minute), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindBeforeClose(path, closeTS)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("keeps an operator turn operator when a queued command arrives mid-turn", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-2*time.Minute), "turn-op", "approve: create vault task"),
			queuedLine(closeTS.Add(-time.Minute), "<task-notification>\n<task-id>a</task-id>"),
		)
		gomega.Expect(TabPromptKindBeforeClose(path, closeTS)).To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("answers undecidable when no prompt lies at or before the close", func() {
		path := writeTranscriptFile(
			promptLine(closeTS.Add(time.Minute), "turn-later", "approve"),
		)
		gomega.Expect(TabPromptKindBeforeClose(path, closeTS)).To(gomega.Equal(TabPromptUndecidable))
	})
})

var _ = ginkgo.Describe("TabRecordWriter.promptKindFunc", func() {
	newWriter := func() *TabRecordWriter {
		return NewTabRecordWriter(nil, nil, nil, nil, "", "")
	}

	ginkgo.It("reads the transcript the open line recorded", func() {
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"))
		classify := newWriter().promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("answers operator for a missing transcript", func() {
		classify := newWriter().promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify("", time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC), TabPromptAtClose)).
			To(gomega.Equal(TabPromptOperator))
	})

	ginkgo.It("caches a decided classification per close line", func() {
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"))
		w := newWriter()
		classify := w.promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptMachine))
		// Rewrite the transcript with an operator prompt: the cached answer stands.
		writeTabFile(filepath.Dir(path), "sid-1.jsonl",
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-op", "operator prompt")+"\n")
		gomega.Expect(classify(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptMachine))
	})

	ginkgo.It("reads an old undecidable close once across two refreshes", func() {
		savedLoader := tabLoadTranscriptTail
		reads := 0
		tabLoadTranscriptTail = func(p string) []byte {
			reads++
			return savedLoader(p)
		}
		ginkgo.DeferCleanup(func() { tabLoadTranscriptTail = savedLoader })

		closeTS := time.Now().Add(-10 * time.Minute)
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-2*time.Minute), "turn-machine", "<system-reminder>x</system-reminder>"))
		w := newWriter()
		first := w.promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(first(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptUndecidable))
		second := w.promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(second(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptUndecidable))
		gomega.Expect(reads).To(gomega.Equal(1))
	})

	ginkgo.It("decides several closes of one refresh from one transcript read", func() {
		savedLoader := tabLoadTranscriptTail
		reads := 0
		tabLoadTranscriptTail = func(p string) []byte {
			reads++
			return savedLoader(p)
		}
		ginkgo.DeferCleanup(func() { tabLoadTranscriptTail = savedLoader })

		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		path := writeTranscriptFile(
			promptLine(closeTS.Add(-200*time.Millisecond), "turn-machine", "<system-reminder>x</system-reminder>"))
		classify := newWriter().promptKindFunc(context.Background(), "sid-1")
		gomega.Expect(classify(path, closeTS, TabPromptAtClose)).To(gomega.Equal(TabPromptMachine))
		gomega.Expect(classify(path, closeTS.Add(5*time.Second), TabPromptBeforeClose)).
			To(gomega.Equal(TabPromptMachine))
		gomega.Expect(reads).To(gomega.Equal(1))
	})
})
