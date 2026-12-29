// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const tabSessionID = "11111111-2222-4333-8444-555555555555"

// The entries a real transcript carries, reduced to the fields that are read.
func userEntry(text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":"2026-12-29T10:00:01.500Z","message":{"role":"user","content":%q}}`, text)
}

func enqueueEntry(text string) string {
	return fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-29T10:00:01.500Z","content":%q}`, text)
}

func commandEntry(name string, args string) string {
	return userEntry("<command-name>" + name + "</command-name>\n            <command-message>" + name[1:] +
		"</command-message>\n            <command-args>" + args + "</command-args>")
}

func localCommandEntry(name string, args string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"local_command","timestamp":"2026-12-29T10:00:01.500Z","content":%q}`,
		"<command-name>"+name+"</command-name>\n            <command-message>"+name[1:]+
			"</command-message>\n            <command-args>"+args+"</command-args>")
}

const (
	turnEndEntry = `{"type":"system","subtype":"turn_duration","timestamp":"2026-12-29T10:05:00Z"}`
	dequeueEntry = `{"type":"queue-operation","operation":"dequeue","timestamp":"2026-12-29T10:00:02Z"}`
	popAllEntry  = `{"type":"queue-operation","operation":"popAll","timestamp":"2026-12-29T10:00:03Z"}`
)

func appendEntries(path string, entries ...string) {
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(gomega.Succeed())
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer file.Close()
	for _, entry := range entries {
		_, err = file.WriteString(entry + "\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	}
}

var _ = ginkgo.Describe("TabTranscripts", func() {
	var (
		ctx         context.Context
		projects    string
		path        string
		transcripts TabTranscripts
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		projects = ginkgo.GinkgoT().TempDir()
		path = filepath.Join(projects, "-work", tabSessionID+".jsonl")
		transcripts = NewTabTranscripts(projects)
	})

	size := func() int64 {
		size, err := transcripts.Size(ctx, tabSessionID)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return size
	}

	ginkgo.It("reads 0 for a session without a transcript and the file's size otherwise", func() {
		gomega.Expect(size()).To(gomega.BeZero())
		appendEntries(path, turnEndEntry)
		gomega.Expect(size()).To(gomega.Equal(int64(len(turnEndEntry) + 1)))
	})

	ginkgo.It("reports an unreadable directory as an error, not as an empty transcript", func() {
		file := filepath.Join(projects, "file")
		gomega.Expect(os.WriteFile(file, nil, 0o600)).To(gomega.Succeed())
		_, err := NewTabTranscripts(file).Size(ctx, tabSessionID)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("reads the copy written last when a session has several", func() {
		appendEntries(path, turnEndEntry)
		newer := filepath.Join(projects, "-moved", tabSessionID+".jsonl")
		appendEntries(newer, turnEndEntry, turnEndEntry)
		old := time.Now().Add(-time.Hour)
		gomega.Expect(os.Chtimes(path, old, old)).To(gomega.Succeed())
		gomega.Expect(size()).To(gomega.Equal(int64(2 * (len(turnEndEntry) + 1))))
	})

	ginkgo.DescribeTable("finds a message only in an entry that holds exactly its text",
		func(entry string, text string, found bool) {
			appendEntries(path, turnEndEntry)
			start := size()
			appendEntries(path, turnEndEntry, entry)

			proof, next, err := transcripts.Find(ctx, tabSessionID, start, text)

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			if !found {
				gomega.Expect(proof).To(gomega.BeNil())
				gomega.Expect(next).To(gomega.Equal(size()))
				return
			}
			gomega.Expect(proof).NotTo(gomega.BeNil())
			gomega.Expect(proof.Offset).To(gomega.Equal(start + int64(len(turnEndEntry)+1)))
			gomega.Expect(proof.At.Time()).To(gomega.BeTemporally("==",
				time.Date(2026, 12, 29, 10, 0, 1, 500_000_000, time.UTC)))
		},
		ginkgo.Entry("a turn", userEntry("fix it"), "fix it", true),
		ginkgo.Entry("a turn recorded as one text block",
			`{"type":"user","timestamp":"2026-12-29T10:00:01.500Z","message":{"content":[{"type":"text","text":"fix it"}]}}`,
			"fix it", true),
		ginkgo.Entry("a queued message", enqueueEntry("fix it"), "fix it", true),
		ginkgo.Entry("spaces around the text, which the input box drops", userEntry("fix it"), "fix it ", true),
		ginkgo.Entry("a command without arguments", commandEntry("/compact", ""), "/compact", true),
		ginkgo.Entry("a command with arguments", commandEntry("/model", "opus"), "/model opus", true),
		ginkgo.Entry("a command entry without an arguments tag",
			userEntry("<command-message>compact</command-message>\n<command-name>/compact</command-name>"), "/compact", true),
		ginkgo.Entry("a plugin's command",
			userEntry("<command-message>vault-cli:prepare-compact</command-message>\n<command-name>/vault-cli:prepare-compact</command-name>"),
			"/vault-cli:prepare-compact", true),
		ginkgo.Entry("the same command with other arguments", commandEntry("/model", "haiku"), "/model opus", false),
		ginkgo.Entry("a command that never reaches the model", localCommandEntry("/color", "green"), "/color green", true),
		ginkgo.Entry("such a command with other arguments", localCommandEntry("/color", "red"), "/color green", false),
		ginkgo.Entry("another command", commandEntry("/compact", ""), "/reload-plugins", false),
		ginkgo.Entry("a longer text", userEntry("fix it now"), "fix it", false),
		ginkgo.Entry("a text in another case", userEntry("Fix it"), "fix it", false),
		ginkgo.Entry("two messages joined into one", userEntry("fix it\nand that"), "fix it", false),
		ginkgo.Entry("a longer queued message", enqueueEntry("fix it now"), "fix it", false),
		ginkgo.Entry("the queue letting the message go",
			`{"type":"queue-operation","operation":"remove","timestamp":"2026-12-29T10:00:01.500Z","content":"fix it"}`, "fix it", true),
		ginkgo.Entry("a queue entry without its text",
			`{"type":"queue-operation","operation":"enqueue"}`, "fix it", false),
		ginkgo.Entry("a subagent's prompt",
			`{"type":"user","isSidechain":true,"message":{"content":"fix it"}}`, "fix it", false),
		ginkgo.Entry("an entry the harness wrote",
			`{"type":"user","isMeta":true,"message":{"content":"fix it"}}`, "fix it", false),
		ginkgo.Entry("a tool result quoting the text",
			`{"type":"user","message":{"content":[{"type":"tool_result","content":"fix it"}]}}`, "fix it", false),
		ginkgo.Entry("the assistant quoting the text",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"fix it"}]}}`, "fix it", false),
		ginkgo.Entry("a line that is no JSON", "fix it", "fix it", false),
	)

	ginkgo.It("does not find a message that was there before the offset", func() {
		appendEntries(path, userEntry("go"))
		proof, _, err := transcripts.Find(ctx, tabSessionID, size(), "go")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(proof).To(gomega.BeNil())
	})

	ginkgo.It("leaves a half-written last line for the next search", func() {
		entry := userEntry("go")
		appendEntries(path, turnEndEntry)
		complete := size()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer file.Close()
		_, err = file.WriteString(entry[:20])
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		proof, next, err := transcripts.Find(ctx, tabSessionID, 0, "go")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(proof).To(gomega.BeNil())
		gomega.Expect(next).To(gomega.Equal(complete))

		_, err = file.WriteString(entry[20:] + "\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		proof, _, err = transcripts.Find(ctx, tabSessionID, next, "go")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(proof).NotTo(gomega.BeNil())
	})

	ginkgo.It("refuses a transcript shorter than the offset", func() {
		appendEntries(path, turnEndEntry)
		_, _, err := transcripts.Find(ctx, tabSessionID, 1000, "go")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.DescribeTable("follows a message until the turn containing it ended",
		func(taken bool, takenBack bool, ended bool, entries ...string) {
			appendEntries(path, entries...)

			turn, err := transcripts.Follow(ctx, tabSessionID, TabTurn{}, "fix it")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(turn.Taken).To(gomega.Equal(taken))
			gomega.Expect(turn.TakenBack).To(gomega.Equal(takenBack))
			gomega.Expect(turn.Ended).To(gomega.Equal(ended))
			if ended {
				gomega.Expect(turn.EndedAt.Time()).To(gomega.BeTemporally("==",
					time.Date(2026, 12, 29, 10, 5, 0, 0, time.UTC)))
			}
		},
		ginkgo.Entry("a turn still running", true, false, false, userEntry("fix it")),
		ginkgo.Entry("a turn that ended", true, false, true, userEntry("fix it"), turnEndEntry),
		ginkgo.Entry("still queued", false, false, false, enqueueEntry("fix it")),
		ginkgo.Entry("still queued when the turn before it ended", false, false, false,
			enqueueEntry("fix it"), turnEndEntry),
		ginkgo.Entry("queued, then its own turn", true, false, true,
			enqueueEntry("fix it"), turnEndEntry, dequeueEntry, userEntry("fix it"), turnEndEntry),
		ginkgo.Entry("queued, then taken into the running turn", true, false, true,
			enqueueEntry("fix it"),
			`{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn","content":"fix it"}`,
			turnEndEntry),
		ginkgo.Entry("queued, then attached to the running turn", true, false, true,
			enqueueEntry("fix it"),
			`{"type":"attachment","attachment":{"type":"queued_command","prompt":"fix it"}}`,
			turnEndEntry),
		ginkgo.Entry("pulled back into the input box", false, true, false,
			enqueueEntry("fix it"), popAllEntry, turnEndEntry),
		ginkgo.Entry("pulled back and sent again by the person", false, true, false,
			enqueueEntry("fix it"), popAllEntry, userEntry("fix it"), turnEndEntry),
		ginkgo.Entry("the queue pulled back after the message left it", true, false, true,
			enqueueEntry("fix it"), userEntry("fix it"), popAllEntry, turnEndEntry),
	)

	ginkgo.It("ends a command that never reaches the model with its own entry", func() {
		appendEntries(path, localCommandEntry("/color", "green"))
		turn, err := transcripts.Follow(ctx, tabSessionID, TabTurn{}, "/color green")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(turn.Taken).To(gomega.BeTrue())
		gomega.Expect(turn.Ended).To(gomega.BeTrue())
	})

	ginkgo.It("continues following where the last reading stopped", func() {
		appendEntries(path, userEntry("fix it"))
		turn, err := transcripts.Follow(ctx, tabSessionID, TabTurn{}, "fix it")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(turn.Offset).To(gomega.Equal(size()))
		appendEntries(path, turnEndEntry)
		turn, err = transcripts.Follow(ctx, tabSessionID, turn, "fix it")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(turn.Ended).To(gomega.BeTrue())
	})
})
