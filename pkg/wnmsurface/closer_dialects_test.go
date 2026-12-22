// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/driveunverifiable"
	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// The closer-dialect guard: both readers must recognise the same shapes — the
// transcript reader (CloserFromTranscriptFile) and the pane reader (LastCloser).
// A shape one recognises and the other misses is the defect that reported a
// healthy session as silent for three consecutive rounds.
var _ = ginkgo.Describe("the closer-dialect guard", func() {
	// The condensed closer a goal manager renders — state inline in the 📌 line,
	// no 👤 You: line anywhere.
	condensed := "🎯 Goal: Trading Services Move One by One to Their Own Repos — 8/8 SC · 4/4 DoD\n" +
		"📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · 19 parks answered · " +
		"2 PRs open, 0 merged · ⏰ Ends: either PR's reviewDecision turning APPROVED or a " +
		"task file's Status: leaving in_progress\n" +
		"✻ Brewed for 7s · done 8:55 PM\n" +
		"❯\n"

	// The four-label resume block /vault-cli:post-compact emits — no 👤 You: line.
	resume := "Next action: Drive the AI Character Studio topic's 5 open boxes\n" +
		"Live background: nothing running\n" +
		"Un-pushed / uncommitted: none\n" +
		"Open decision: approve the topic-spawn for Trading Strategy Factory\n" +
		"✻ Worked for 49s · done 9:42 AM\n" +
		"❯\n"

	// A clock-bound wait declared on its own line.
	endsOnly := "⏰ Ends: topic-spawn.py --topic \"Trading Strategy Factory\" --topic-open --print " +
		"returning open-ok (fleet loop, 15m)\n" +
		"❯\n"

	// A session with no closer at all — both readers must report it absent.
	absent := "✻ Worked for 49s · done 9:42 AM\n" +
		"⏵⏵ auto mode on\n" +
		"❯\n"

	transcriptCloser := func(sample string) string {
		got, err := wnmsurface.CloserFromTranscriptFile(
			context.Background(), writeTranscript([]string{sample}))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return got
	}

	ginkgo.It("is read by the transcript reader and the pane reader alike", func() {
		for _, sample := range []string{condensed, resume, endsOnly} {
			gomega.Expect(transcriptCloser(sample)).NotTo(gomega.BeEmpty(),
				"transcript reader: %q", sample)
			gomega.Expect(driveunverifiable.LastCloser(sample)).NotTo(gomega.BeEmpty(),
				"pane reader: %q", sample)
		}
	})

	ginkgo.It("reports an absent closer as absent in both readers", func() {
		gomega.Expect(transcriptCloser(absent)).To(gomega.BeEmpty())
		gomega.Expect(driveunverifiable.LastCloser(absent)).To(gomega.BeEmpty())
	})

	ginkgo.It("extracts the inline declaration from the condensed line", func() {
		line := transcriptCloser(condensed)
		gomega.Expect(declaredwait.EndsText(line)).To(gomega.Equal(
			"either PR's reviewDecision turning APPROVED or a task file's Status: " +
				"leaving in_progress"))
	})
})
