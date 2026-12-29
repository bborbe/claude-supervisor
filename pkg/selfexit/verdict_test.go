// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/selfexit"
)

const (
	donePanel  = "✅ Nothing to do — safe to close Claude :)\n\n⚪ DONE\n👤 You: nothing — session closed\n⏰ Next: you open a new session"
	closesDone = "👤 You: nothing\n⏰ Next: this pane closes now (session-self-exit)"
	readyPanel = "🔵 READY · nothing running · you decide\n👤 You: approve: /vault-cli:complete-task"
)

// The transcript records one turn is made of, in the harness's own shape.
func prompt(id, text string) string {
	return fmt.Sprintf(`{"type":"user","promptId":%q,"message":{"role":"user","content":%s}}`, id, quote(text))
}

func typedClose(id string) string {
	return prompt(id, "<command-message>vault-cli:session-close</command-message>\n<command-name>/vault-cli:session-close</command-name>")
}

func toolResult(id string) string {
	return fmt.Sprintf(`{"type":"user","promptId":%q,"message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`, id)
}

func says(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`, quote(text))
}

func runsSkill(name string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Skill","input":{"skill":%q}}]}}`, name)
}

const (
	enqueued = `{"type":"queue-operation","operation":"enqueue"}`
	dequeued = `{"type":"queue-operation","operation":"dequeue"}`
	arrived  = `{"type":"attachment","attachment":{"type":"queued_command","prompt":"wait, one more"}}`
)

func sidechain(record string) string { return strings.Replace(record, "{", `{"isSidechain":true,`, 1) }

func quote(text string) string {
	raw, err := json.Marshal(text)
	Expect(err).NotTo(HaveOccurred())
	return string(raw)
}

func (f *fixture) transcriptPath() string {
	return filepath.Join(f.env["PROJECTS_DIR"], "vault", sid+".jsonl")
}

func (f *fixture) transcript(records ...string) {
	Expect(os.WriteFile(f.transcriptPath(), []byte(strings.Join(records, "\n")+"\n"), 0o600)).To(Succeed())
}

// dirtyRepo turns the session's directory into a repository with one new file.
func (f *fixture) dirtyRepo() {
	Expect(exec.Command("git", "init", "-q", f.env["CWD"]).Run()).To(Succeed()) // #nosec G204 -- a test directory
	f.write("CWD", "new.txt", "work")
}

var _ = Describe("a session no page records", func() {
	const reason = "no page records session " + sid
	var f *fixture

	// Every spec starts from a tab that would close, so each refusal below is caused
	// by the one condition the spec adds.
	BeforeEach(func() {
		f = newFixture()
		f.transcript(prompt("p1", "fix my mac"), says("fixed"), typedClose("p2"), toolResult("p2"), says(donePanel))
		f.expectExit(reason)
	})

	It("closes its tab after a clean session-close", func() {
		Expect(f.run(false)).To(Equal(selfexit.ExitTaken), f.out.String())
		Expect(f.killed).To(Equal([]string{"777"}))
	})

	DescribeTable("accepts every way a close is run and printed", func(records ...string) {
		f.transcript(records...)
		f.expectExit(reason)
	},
		Entry("through the Skill tool, with the follow-up closer",
			prompt("p1", "close this"), runsSkill("vault-cli:session-close"), toolResult("p1"),
			says("⚪ DONE\n"+closesDone)),
		Entry("the closer in a code block and bold",
			typedClose("p1"), says("```\n**⚪ DONE**\n**👤 You:** nothing\n```")),
		Entry("the closer spread over two messages", typedClose("p1"), says("⚪ DONE"), says(closesDone)),
		Entry("an open item that the same turn then resolved",
			typedClose("p1"), says(readyPanel), toolResult("p1"), says(donePanel)),
		Entry("a message that arrived mid-turn and was handled",
			typedClose("p1"), enqueued, dequeued, arrived, says("did that"), says(donePanel)),
		Entry("a message queued before the close and delivered during it",
			enqueued, typedClose("p1"), dequeued, arrived, says(donePanel)),
		Entry("a removal record missing two turns ago",
			enqueued, prompt("p1", "hi"), prompt("p2", "and"), typedClose("p3"), says(donePanel)),
		Entry("queued messages the operator took back",
			enqueued, enqueued, `{"type":"queue-operation","operation":"popAll"}`, typedClose("p1"), says(donePanel)),
	)

	DescribeTable("never closes only because it is idle or says so", func(why string, records ...string) {
		f.transcript(records...)
		f.expectStay(why)
		Expect(f.out.String()).To(ContainSubstring("nothing proves the work is finished"))
	},
		Entry("an idle conversation", "did not run in this turn", prompt("p1", "hi"), says("hello")),
		Entry("a DONE closer without a session-close", "did not run in this turn", prompt("p1", "hi"), says(donePanel)),
		Entry("the operator came back after the close", "did not run in this turn",
			typedClose("p1"), says(donePanel), prompt("p2", "one more thing"), says("sure")),
		Entry("a conversation compacted after the close", "did not run in this turn",
			typedClose("p1"), says(donePanel),
			strings.Replace(prompt("p1", "This session is being continued"), "{", `{"isCompactSummary":true,`, 1)),
		Entry("a message that quotes the command", "did not run in this turn",
			prompt("p1", "what does <command-name>/vault-cli:session-close</command-name> do"), says(donePanel)),
		Entry("a close a sub-agent ran", "did not run in this turn",
			prompt("p1", "hi"), sidechain(runsSkill("vault-cli:session-close")), says(donePanel)),
		Entry("no verdict printed yet", "printed no clean closer", typedClose("p1"), says("checking")),
		Entry("a closer from before the close", "printed no clean closer",
			prompt("p1", "hi"), says(donePanel), runsSkill("vault-cli:session-close")),
		Entry("a closer only a sub-agent printed", "printed no clean closer", typedClose("p1"), sidechain(says(donePanel))),
		Entry("outstanding items", "printed no clean closer", typedClose("p1"), says(readyPanel)),
		Entry("a clean closer taken back", "printed no clean closer", typedClose("p1"), says(donePanel), says(readyPanel)),
		Entry("a message that arrived after the closer", "printed no clean closer",
			typedClose("p1"), says(donePanel), enqueued, dequeued, arrived),
		Entry("a message queued behind the close", "a message is waiting for it",
			prompt("p1", "hi"), enqueued, enqueued, dequeued, typedClose("p2"), says(donePanel)),
		Entry("a message queued before the close ran in the same turn", "a message is waiting for it",
			prompt("p1", "hi"), enqueued, runsSkill("vault-cli:session-close"), says(donePanel)),
		Entry("a message still waiting", "a message is waiting for it", typedClose("p1"), says(donePanel), enqueued),
		Entry("DONE that still asks", "printed no clean closer", typedClose("p1"), says("⚪ DONE\n👤 You: pick — 1. close")),
	)

	It("waits for a closer that is still being written", func() {
		f.transcript(typedClose("p1"))
		f.expectStay("printed no clean closer")
		f.deps.VerdictWait = 10 * time.Second
		written := make(chan error, 1)
		go func() {
			time.Sleep(300 * time.Millisecond)
			written <- os.WriteFile(f.transcriptPath(), []byte(typedClose("p1")+"\n"+says(donePanel)+"\n"), 0o600)
		}()
		f.expectExit(reason)
		Expect(<-written).To(Succeed())
	})

	It("does not decide on an older closer while a newer record is being written", func() {
		half := says(readyPanel)
		Expect(os.WriteFile(f.transcriptPath(),
			[]byte(typedClose("p1")+"\n"+says(donePanel)+"\n"+half[:len(half)-20]), 0o600)).To(Succeed())
		f.expectStay("printed no clean closer")
	})

	It("refuses without exactly one transcript", func() {
		second := filepath.Join(f.env["PROJECTS_DIR"], "elsewhere")
		Expect(os.MkdirAll(second, 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(second, sid+".jsonl"), []byte(says("x")), 0o600)).To(Succeed())
		f.expectStay("transcript is not readable (2 found)")
		Expect(os.RemoveAll(f.env["PROJECTS_DIR"])).To(Succeed())
		f.expectStay("transcript is not readable (0 found)")
	})

	It("refuses while it has an open question", func() {
		f.cards = openCard
		f.log(askRec)
		f.expectStay("open attention card store1")
	})

	Describe("the operator's hold", func() {
		It("refuses a held session", func() {
			f.write("HOLDS_DIR", "holds.json", `{"holds":{"`+sid+`":{"reason":"back tomorrow"}}}`)
			f.expectStay("the operator holds this session (back tomorrow)")
		})

		It("refuses a tab in the Hold window", func() {
			f.write("HOLDS_DIR", "roles.json", `{"Hold":{"window_id":9}}`)
			f.expectStay("the operator holds this session (hold-window)")
		})

		It("refuses when a hold cannot be ruled out", func() {
			f.write("HOLDS_DIR", "holds.json", "{")
			f.expectStay("the hold store is unreadable")
			f.write("HOLDS_DIR", "holds.json", "{}")
			f.write("HOLDS_DIR", "roles.json", `{"Hold":{"window_id":9}}`)
			f.holdPanes = errors.New("wezterm is gone")
			f.expectStay("the pane list is unreadable")
			f.write("HOLDS_DIR", "roles.json", `{"Hold":`)
			f.expectStay("roles.json is unreadable")
			Expect(os.Remove(filepath.Join(f.env["HOLDS_DIR"], "roles.json"))).To(Succeed())
			f.expectExit(reason)
			Expect(os.Mkdir(filepath.Join(f.env["HOLDS_DIR"], "roles.json"), 0o750)).To(Succeed())
			f.expectStay("roles.json is unreadable")
		})
	})

	Describe("uncommitted work", func() {
		BeforeEach(func() { f.dirtyRepo() })

		neighbour := func(pid int) {
			f.write("SESSIONS_DIR", "8000.json",
				fmt.Sprintf(`{"pid": %d, "sessionId": %q, "cwd": %q}`, pid, other, f.env["CWD"]))
		}

		It("refuses when only this session works there", func() {
			f.expectStay("has 1 uncommitted change(s) and no other live session works there")
		})

		It("closes when another live session shares the directory", func() {
			f.ps += "8000 1 ttys300 claude\n"
			neighbour(8000)
			f.expectExit(reason)
		})

		It("does not count a session that is gone", func() {
			neighbour(8000)
			f.expectStay("no other live session works there")
		})

		It("refuses when the directory is unknown", func() {
			f.env["CWD"] = ""
			f.registry("cli")
			f.expectStay("the git state of (none) is unreadable")
		})
	})

	It("refuses while a page that lists it is open and has no owner", func() {
		f.page("goal", "G", "in_progress", "", row{MetricsSessions: []string{sid}}, "")
		f.expectStay("goal G is in_progress, lists session " + sid + " and has no owner")
	})

	It("still lets an unfinished page of its own decide", func() {
		f.task("in_progress", row{}, "")
		f.expectStay("task status is in_progress")
	})

	It("refuses a headless session", func() {
		f.registry("sdk-cli")
		f.expectStay("headless SDK query")
	})
})
