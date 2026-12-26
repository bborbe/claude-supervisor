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

// writeTabFile writes one hook-state file into dir.
func writeTabFile(dir, name, body string) {
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("BuildTabObservedRecord", func() {
	ginkgo.It("carries busy and no question for a busy activity file", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "busy"},
		})
		gomega.Expect(record.SessionID).To(gomega.Equal("sid-1"))
		gomega.Expect(record.SessionType).To(gomega.Equal("tab"))
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
		gomega.Expect(record.Question).To(gomega.BeNil())
	})

	ginkgo.It("carries idle when the turn ended and nothing is open", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "idle"},
		})
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityIdle))
	})

	ginkgo.DescribeTable("translates the ledger role onto the record role",
		func(ledgerRole, recordRole string) {
			record := BuildTabObservedRecord("sid-1", TabRecordInputs{Role: ledgerRole})
			gomega.Expect(record.Role).To(gomega.Equal(recordRole))
		},
		ginkgo.Entry("human is worker", "human", "worker"),
		ginkgo.Entry("agent is worker", "agent", "worker"),
		ginkgo.Entry("manager is manager", "manager", "manager"),
		ginkgo.Entry("no ledger role stays empty", "", ""),
	)

	ginkgo.It("forces busy and carries a permission question with its tool-use id", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "waiting-on-operator"},
			Open: &TabOpenItem{
				ItemID:    "hash-1",
				Kind:      "permission",
				Detail:    "Bash: rm -rf build",
				ToolName:  "Bash",
				ToolUseID: "toolu_1",
				Event:     "PermissionRequest",
				TS:        1765500000.5,
			},
		})
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("toolu_1"))
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionPermission))
		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelPane))
		gomega.Expect(record.Question.Text).To(gomega.Equal("Bash: rm -rf build"))
		gomega.Expect(record.Question.OpenedAt).NotTo(gomega.BeNil())
	})

	ginkgo.It("carries hook-permission for a permission prompt a live hook holds", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "waiting-on-operator"},
			Open: &TabOpenItem{
				ItemID:    "hash-1",
				Kind:      "permission",
				Detail:    "Bash: git push",
				ToolName:  "Bash",
				ToolUseID: "toolu_1",
				Event:     "PermissionRequest",
				TS:        1765500000.5,
			},
			HookHeld: true,
		})
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionPermission))
		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelHookPermission))
	})

	ginkgo.It("keeps a held hook from changing a choice prompt's pane channel", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "busy"},
			Open: &TabOpenItem{
				Kind:      "question",
				Detail:    "Which one?",
				ToolUseID: "toolu_2",
				Event:     "PermissionRequest",
				ToolName:  "AskUserQuestion",
				Options:   []TabOption{{Label: "A"}},
			},
			HookHeld: true,
		})
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionChoice))
		gomega.Expect(record.Question.Channel).To(gomega.Equal(ObservedChannelPane))
	})

	ginkgo.It("maps an AskUserQuestion onto a choice with its options", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "busy"},
			Open: &TabOpenItem{
				Kind:      "question",
				Detail:    "Which one?",
				ToolUseID: "toolu_2",
				Event:     "PermissionRequest",
				ToolName:  "AskUserQuestion",
				Options:   []TabOption{{Label: "A"}, {Label: "B"}},
			},
		})
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionChoice))
		gomega.Expect(record.Question.Options).To(gomega.Equal([]string{"A", "B"}))
	})

	ginkgo.It("maps a Stop question onto a closer and synthesises its id", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "idle"},
			Open: &TabOpenItem{
				Kind:   "question",
				Detail: "pick — 1. X · 2. Y",
				Event:  "Stop",
				TS:     1765500000,
			},
		})
		// A closer is minted at Stop, after the turn ended, so the activity file's
		// idle stands and the closer is the question beside it.
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityIdle))
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.Kind).To(gomega.Equal(ObservedQuestionCloser))
		gomega.Expect(record.Question.ID).To(gomega.Equal("sid-1:closer:1765500000.000000"))
	})

	// Two closers in one session are two turn ends and carry two ids.
	ginkgo.It("gives two closers in one session different ids", func() {
		closer := func(ts float64) *ObservedQuestion {
			return BuildTabObservedRecord("sid-1", TabRecordInputs{
				Heartbeat: &TabHeartbeat{State: "idle"},
				Open: &TabOpenItem{
					Kind:   "question",
					Detail: "pick — 1. X · 2. Y",
					Event:  "Stop",
					TS:     ts,
				},
			}).Question
		}

		first := closer(1765500000)
		second := closer(1765500060)

		gomega.Expect(first).NotTo(gomega.BeNil())
		gomega.Expect(second).NotTo(gomega.BeNil())
		gomega.Expect(first.ID).To(gomega.Equal("sid-1:closer:1765500000.000000"))
		gomega.Expect(second.ID).To(gomega.Equal("sid-1:closer:1765500060.000000"))
		gomega.Expect(first.ID).NotTo(gomega.Equal(second.ID))
	})

	ginkgo.It("reads exited when a tracked session's activity file is gone", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{WasTracked: true})
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityExited))
	})

	ginkgo.It("reads busy, never exited, when a present activity file carries an unknown word", func() {
		// ⚠️ Only SessionEnd removes the file, so a present file proves the session
		// is alive. An unrecognised state must not read as `exited` just because the
		// writer saw the session before.
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat:  &TabHeartbeat{State: "something-new"},
			WasTracked: true,
		})
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityBusy))
	})

	ginkgo.It("reads starting for a tab never seen before", func() {
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{})
		gomega.Expect(record.Activity).To(gomega.Equal(ObservedActivityStarting))
	})

	ginkgo.DescribeTable("carries the close cause",
		func(closedBy, want string) {
			record := BuildTabObservedRecord("sid-1", TabRecordInputs{
				Heartbeat: &TabHeartbeat{State: "idle"},
				Close:     &TabCloseLine{ItemID: "hash-1", QuestionID: "toolu_1", ClosedBy: closedBy},
			})
			gomega.Expect(record.Question).To(gomega.BeNil())
			gomega.Expect(record.Closed).NotTo(gomega.BeNil())
			gomega.Expect(record.Closed.QuestionID).To(gomega.Equal("toolu_1"))
			gomega.Expect(record.Closed.By).To(gomega.Equal(want))
		},
		ginkgo.Entry("an answer typed into the pane", "PostToolUse", "pane"),
		ginkgo.Entry("the next prompt", "UserPromptSubmit", "moved-on"),
		ginkgo.Entry("a replacing question", "SupersededByNewItem", "replaced"),
		ginkgo.Entry("SessionEnd", "SessionEnd", "exit"),
	)
})

var _ = ginkgo.Describe("ReadTabLastClose", func() {
	ginkgo.It("names the closed question by the open line's tool-use id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.events.jsonl",
			`{"type":"open","item_id":"hash-1","kind":"permission","tool_use_id":"toolu_1","ts":1765500000}`+"\n"+
				`{"item_id":"hash-1","closed_by":"PostToolUse","ts":1765500001}`+"\n")
		closeLine, ok := ReadTabLastClose(dir, "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(closeLine.ClosedBy).To(gomega.Equal("PostToolUse"))
		gomega.Expect(closeLine.QuestionID).To(gomega.Equal("toolu_1"))
	})

	ginkgo.It("synthesises a closer's id from the open line's ts", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.events.jsonl",
			`{"type":"open","item_id":"hash-2","kind":"question","event":"Stop","ts":1765500000}`+"\n"+
				`{"item_id":"hash-2","closed_by":"UserPromptSubmit","ts":1765500002}`+"\n")
		closeLine, ok := ReadTabLastClose(dir, "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(closeLine.QuestionID).To(gomega.Equal("sid-1:closer:1765500000.000000"))
	})
})

var _ = ginkgo.Describe("ReadTabHeartbeat", func() {
	ginkgo.It("parses the hook's own stamp", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.json",
			`{"session_id":"sid-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)
		heartbeat, ok := ReadTabHeartbeat(dir, "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(heartbeat.State).To(gomega.Equal("busy"))
		gomega.Expect(heartbeat.At.UTC()).To(gomega.Equal(
			time.Date(2026, 12, 13, 9, 41, 11, 123456000, time.UTC),
		))
	})

	ginkgo.It("reports an absent file", func() {
		_, ok := ReadTabHeartbeat(ginkgo.GinkgoT().TempDir(), "sid-1")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("ReadTabQuestionState", func() {
	closerOpenLine := `{"type":"open","item_id":"hash-1","kind":"question","event":"Stop","detail":"pick — 1. X · 2. Y","ts":1765500000}`
	machineBefore := func(cutoff int64) PromptKindFunc {
		return func(_ string, ts time.Time, _ TabPromptShape) TabPromptKind {
			if ts.Unix() < cutoff {
				return TabPromptMachine
			}
			return TabPromptOperator
		}
	}

	ginkgo.DescribeTable("keeps the question open across machine messages",
		func(events []string) {
			dir := ginkgo.GinkgoT().TempDir()
			writeTabFile(dir, "sid-1.events.jsonl", strings.Join(events, "\n")+"\n")
			state := ReadTabQuestionState(dir, "sid-1", machineBefore(1765500060))
			gomega.Expect(state.Found).To(gomega.BeTrue())
			gomega.Expect(state.Open).NotTo(gomega.BeNil())
			gomega.Expect(state.Closed).To(gomega.BeNil())
			record := BuildTabObservedRecord("sid-1", TabRecordInputs{
				Heartbeat: &TabHeartbeat{State: "idle"},
				Question:  &state,
			})
			gomega.Expect(record.Question).NotTo(gomega.BeNil())
			gomega.Expect(record.Question.ID).To(gomega.Equal("sid-1:closer:1765500000.000000"))
			gomega.Expect(record.Closed).To(gomega.BeNil())
		},
		ginkgo.Entry("envelope close (task notification, system reminder, slash-command envelope, hook text)", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"UserPromptSubmit","forward":false,"ts":1765500002}`,
		}),
		ginkgo.Entry("two machine messages in a row with idle rows between", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"idle-1","ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
			`{"item_id":"idle-1","closed_by":"UserPromptSubmit","ts":1765500010}`,
			`{"type":"open","item_id":"idle-2","kind":"idle","event":"Stop","ts":1765500010}`,
		}),
		ginkgo.Entry("three machine messages in a row with idle rows between", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"UserPromptSubmit","forward":false,"ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
			`{"item_id":"idle-1","closed_by":"UserPromptSubmit","ts":1765500010}`,
			`{"type":"open","item_id":"idle-2","kind":"idle","event":"Stop","ts":1765500010}`,
			`{"item_id":"idle-2","closed_by":"UserPromptSubmit","ts":1765500020}`,
			`{"type":"open","item_id":"idle-3","kind":"idle","event":"Stop","ts":1765500020}`,
		}),
	)

	ginkgo.It("keeps the question open when the prompt is undecidable", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.events.jsonl", strings.Join([]string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"idle-1","ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
		}, "\n")+"\n")
		undecidable := func(_ string, _ time.Time, _ TabPromptShape) TabPromptKind {
			return TabPromptUndecidable
		}
		state := ReadTabQuestionState(dir, "sid-1", undecidable)
		gomega.Expect(state.Found).To(gomega.BeTrue())
		gomega.Expect(state.Open).NotTo(gomega.BeNil())
		gomega.Expect(state.Closed).To(gomega.BeNil())
	})

	ginkgo.DescribeTable("ends the question on a legitimate ending",
		func(events []string, wantBy, wantQuestionID string) {
			dir := ginkgo.GinkgoT().TempDir()
			writeTabFile(dir, "sid-1.events.jsonl", strings.Join(events, "\n")+"\n")
			state := ReadTabQuestionState(dir, "sid-1", machineBefore(1765500060))
			gomega.Expect(state.Found).To(gomega.BeTrue())
			gomega.Expect(state.Open).To(gomega.BeNil())
			gomega.Expect(state.Closed).NotTo(gomega.BeNil())
			record := BuildTabObservedRecord("sid-1", TabRecordInputs{
				Heartbeat: &TabHeartbeat{State: "idle"},
				Question:  &state,
			})
			gomega.Expect(record.Question).To(gomega.BeNil())
			gomega.Expect(record.Closed).NotTo(gomega.BeNil())
			gomega.Expect(record.Closed.By).To(gomega.Equal(wantBy))
			gomega.Expect(record.Closed.QuestionID).To(gomega.Equal(wantQuestionID))
		},
		ginkgo.Entry("a real operator prompt ends it after machine messages", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"UserPromptSubmit","forward":false,"ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
			`{"item_id":"idle-1","closed_by":"UserPromptSubmit","ts":1765500120}`,
			`{"type":"open","item_id":"idle-2","kind":"idle","event":"Stop","ts":1765500120}`,
		}, "moved-on", "sid-1:closer:1765500000.000000"),
		ginkgo.Entry("a board answer after a machine message ends it", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"idle-1","ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
			`{"item_id":"idle-1","closed_by":"UserPromptSubmit","ts":1765500120}`,
		}, "moved-on", "sid-1:closer:1765500000.000000"),
		ginkgo.Entry("an operator prompt after an idle row ends it", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"UserPromptSubmit","forward":false,"ts":1765500002}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500002}`,
			`{"item_id":"idle-1","closed_by":"UserPromptSubmit","ts":1765500120}`,
		}, "moved-on", "sid-1:closer:1765500000.000000"),
		ginkgo.Entry("a real operator prompt that moves on (supersede-by-idle)", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"idle-1","ts":1765500120}`,
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500120}`,
		}, "replaced", "sid-1:closer:1765500000.000000"),
		ginkgo.Entry("an answer typed into the pane", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"PostToolUse","ts":1765500002}`,
		}, "pane", "sid-1:closer:1765500000.000000"),
		ginkgo.Entry("a refused or cancelled menu", []string{
			`{"type":"open","item_id":"hash-1","kind":"question","tool_use_id":"toolu_1","event":"PermissionRequest","tool_name":"AskUserQuestion","ts":1765500000}`,
			`{"item_id":"hash-1","closed_by":"PostToolUseFailure","ts":1765500002}`,
		}, "pane", "toolu_1"),
		ginkgo.Entry("the session's end", []string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SessionEnd","ts":1765500002}`,
		}, "exit", "sid-1:closer:1765500000.000000"),
	)

	ginkgo.It("carries a newer question replacing it as the open question", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.events.jsonl", strings.Join([]string{
			closerOpenLine,
			`{"item_id":"hash-1","closed_by":"SupersededByNewItem","superseded_by":"q-2","ts":1765500002}`,
			`{"type":"open","item_id":"q-2","kind":"question","event":"Stop","detail":"new ask","ts":1765500002}`,
		}, "\n")+"\n")
		state := ReadTabQuestionState(dir, "sid-1", machineBefore(1765500060))
		gomega.Expect(state.Found).To(gomega.BeTrue())
		gomega.Expect(state.Open).NotTo(gomega.BeNil())
		gomega.Expect(state.Open.ItemID).To(gomega.Equal("q-2"))
		gomega.Expect(state.Closed).To(gomega.BeNil())
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "idle"},
			Question:  &state,
		})
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("sid-1:closer:1765500002.000000"))
		gomega.Expect(record.Closed).To(gomega.BeNil())
	})

	ginkgo.It("falls back to the open item and last close when no question open line exists", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTabFile(dir, "sid-1.events.jsonl",
			`{"type":"open","item_id":"idle-1","kind":"idle","event":"Stop","ts":1765500000}`+"\n")
		state := ReadTabQuestionState(dir, "sid-1", machineBefore(1765500060))
		gomega.Expect(state.Found).To(gomega.BeFalse())
		record := BuildTabObservedRecord("sid-1", TabRecordInputs{
			Heartbeat: &TabHeartbeat{State: "busy"},
			Open:      &TabOpenItem{ItemID: "perm-1", Kind: "permission", ToolUseID: "toolu_9", TS: 1765500000},
			Question:  &state,
		})
		gomega.Expect(record.Question).NotTo(gomega.BeNil())
		gomega.Expect(record.Question.ID).To(gomega.Equal("toolu_9"))
	})
})
