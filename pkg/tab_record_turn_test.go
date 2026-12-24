// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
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
	)
})

var _ = ginkgo.Describe("TabTurnIsMachineMessage", func() {
	ginkgo.It("reads the first prompt of the turn's promptId group as operator", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		// The later isMeta entry is machine-shaped, so only the first-of-group
		// selection answers operator — a newest-entry implementation would say true.
		writeTabFile(dir, "sid-1.jsonl", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-24T09:18:36.131Z","promptId":"turn-op","message":{"content":"approve: create vault task"}}`,
			`{"type":"user","timestamp":"2026-12-24T09:18:44.303Z","promptId":"turn-op","isMeta":true,"message":{"content":"<system-reminder>\n<tools-used-before-summary>Write</tools-used-before-summary>\n</system-reminder>"}}`,
		}, "\n")+"\n")
		closeTS := time.Date(2026, 12, 24, 9, 19, 8, 0, time.UTC)
		gomega.Expect(TabTurnIsMachineMessage(path, closeTS)).To(gomega.BeFalse())
	})

	ginkgo.It("classifies a turn a machine message started as machine", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		writeTabFile(dir, "sid-1.jsonl", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-23T17:39:28.110Z","promptId":"turn-machine","isMeta":true,"message":{"content":"<system-reminder>\n<tools-used-before-summary>Write</tools-used-before-summary>\n</system-reminder>"}}`,
			`{"type":"attachment","timestamp":"2026-12-23T17:39:28.151Z","attachment":{"type":"queued_command","prompt":"<task-notification>\n<task-id>a</task-id>"}}`,
		}, "\n")+"\n")
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		gomega.Expect(TabTurnIsMachineMessage(path, closeTS)).To(gomega.BeTrue())
	})

	ginkgo.It("keeps an operator turn operator when a queued command arrives mid-turn", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		// The queued_command attachment (no promptId) is newer than the operator's
		// prompt: it must not be read as the turn-starting prompt.
		writeTabFile(dir, "sid-1.jsonl", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-23T17:39:28.110Z","promptId":"turn-op","message":{"content":"approve: create vault task"}}`,
			`{"type":"attachment","timestamp":"2026-12-23T17:39:29.151Z","attachment":{"type":"queued_command","prompt":"<task-notification>\n<task-id>a</task-id>"}}`,
		}, "\n")+"\n")
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		gomega.Expect(TabTurnIsMachineMessage(path, closeTS)).To(gomega.BeFalse())
	})

	ginkgo.It("falls back to the newest prompt when no entry carries a promptId", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		writeTabFile(dir, "sid-1.jsonl", strings.Join([]string{
			`{"type":"attachment","timestamp":"2026-12-23T17:39:29.151Z","attachment":{"type":"queued_command","prompt":"<task-notification>\n<task-id>a</task-id>"}}`,
		}, "\n")+"\n")
		closeTS := time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)
		gomega.Expect(TabTurnIsMachineMessage(path, closeTS)).To(gomega.BeTrue())
	})

	ginkgo.It("ignores a turn that started after the close timestamp", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		writeTabFile(dir, "sid-1.jsonl", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-24T09:18:36.131Z","promptId":"turn-op","message":{"content":"approve"}}`,
			`{"type":"user","timestamp":"2026-12-24T10:00:00.000Z","promptId":"turn-later","message":{"content":"<task-notification>x</task-notification>"}}`,
		}, "\n")+"\n")
		closeTS := time.Date(2026, 12, 24, 9, 19, 8, 0, time.UTC)
		gomega.Expect(TabTurnIsMachineMessage(path, closeTS)).To(gomega.BeFalse())
	})

	ginkgo.It("answers false for a missing transcript", func() {
		gomega.Expect(TabTurnIsMachineMessage("", time.Now())).To(gomega.BeFalse())
		gomega.Expect(TabTurnIsMachineMessage(
			filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.jsonl"), time.Now(),
		)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("TabRecordWriter.turnIsMachineMessage", func() {
	newWriter := func() *TabRecordWriter {
		return NewTabRecordWriter(nil, nil, nil, nil, "", "")
	}

	ginkgo.It("reads the transcript the open line recorded", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		writeTabFile(dir, "sid-1.jsonl",
			`{"type":"user","timestamp":"2026-12-23T17:39:28.110Z","promptId":"turn-machine","isMeta":true,"message":{"content":"<system-reminder>x</system-reminder>"}}`+"\n")
		closeLine := &TabCloseLine{
			ClosedBy:       "SupersededByNewItem",
			SupersededKind: "idle",
			TS:             float64(time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC).UnixNano()) / float64(time.Second),
			Transcript:     path,
		}
		gomega.Expect(newWriter().turnIsMachineMessage(context.Background(), "sid-1", closeLine)).
			To(gomega.BeTrue())
	})

	ginkgo.It("reads no transcript for an envelope close", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "sid-1.jsonl")
		writeTabFile(dir, "sid-1.jsonl",
			`{"type":"user","timestamp":"2026-12-23T17:39:28.110Z","promptId":"turn-machine","message":{"content":"<task-notification>x</task-notification>"}}`+"\n")
		forward := false
		closeLine := &TabCloseLine{
			ClosedBy:   "UserPromptSubmit",
			Forward:    &forward,
			TS:         float64(time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC).UnixNano()) / float64(time.Second),
			Transcript: path,
		}
		gomega.Expect(newWriter().turnIsMachineMessage(context.Background(), "sid-1", closeLine)).
			To(gomega.BeFalse())
	})
})
