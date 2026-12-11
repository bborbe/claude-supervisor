// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the closer from a transcript", func() {
	var dir string

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("returns the 👤 You: line when the block carries one", func() {
		path := writeEventFile(dir, "events.jsonl",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"👤 You: pick — 1. deploy · 2. wait"}]}}`+"\n")

		gomega.Expect(CloserFromTranscript(path)).To(gomega.Equal("pick — 1. deploy · 2. wait"))
	})

	ginkgo.It("falls back to the ⏰ Next: line", func() {
		path := writeEventFile(dir, "events.jsonl",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"⏰ Next: this pane closes now"}]}}`+"\n")

		gomega.Expect(CloserFromTranscript(path)).To(gomega.Equal("this pane closes now"))
	})

	// `👤 You:` outranks `⏰ Next:` — the ask is the closer, and a block carrying
	// both must not report the next step as the question.
	ginkgo.It("prefers 👤 You: over ⏰ Next: in the same block", func() {
		path := writeEventFile(dir, "events.jsonl",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"👤 You: approve the deploy\n⏰ Next: then close"}]}}`+"\n")

		gomega.Expect(CloserFromTranscript(path)).To(gomega.Equal("approve the deploy"))
	})

	ginkgo.It("returns empty when the block carries no closer", func() {
		path := writeEventFile(dir, "events.jsonl",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"just working on it"}]}}`+"\n")

		gomega.Expect(CloserFromTranscript(path)).To(gomega.BeEmpty())
	})

	// A tool-only final record must not hide a closer stated one record earlier
	// in the same turn — that shape read `broken` while the wait was there.
	ginkgo.It("finds a closer stated before a tool-only final record", func() {
		path := writeEventFile(dir, "events.jsonl",
			`{"type":"assistant","message":{"content":[{"type":"text","text":"👤 You: approve the deploy"}]}}`+"\n"+
				`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash"}]}}`+"\n")

		gomega.Expect(CloserFromTranscript(path)).To(gomega.Equal("approve the deploy"))
	})

	ginkgo.It("returns empty for a missing transcript", func() {
		gomega.Expect(CloserFromTranscript(dir + "/nope.jsonl")).To(gomega.BeEmpty())
	})
})
