// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("keepalive output parsers", func() {
	ctx := context.Background()

	ginkgo.Describe("ParseTopicKeepaliveVerdict", func() {
		// The fixture lines are the script's own vocabulary, copied from its
		// docstring — a word it never prints would test a contract no run meets.
		ginkgo.DescribeTable("reads the first non-empty line as the verdict",
			func(output, want string) {
				got, err := ParseTopicKeepaliveVerdict(ctx, output)
				gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
				gomega.Expect(got).To(gomega.Equal(want))
			},
			ginkgo.Entry("resume", "resume\n", "resume"),
			ginkgo.Entry("restart", "restart\n", "restart"),
			ginkgo.Entry("crash-loop", "crash-loop\n", "crash-loop"),
			ginkgo.Entry("claim-taken", "claim-taken\n", "claim-taken"),
			ginkgo.Entry("leading blank line", "\n\nleave\n", "leave"),
		)

		ginkgo.It("refuses output with no verdict", func() {
			_, err := ParseTopicKeepaliveVerdict(ctx, "\n\n")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		// A two-token first line is prose, not a verdict — accepting it would make
		// the mapping fall through to an unknown word at act time.
		ginkgo.It("refuses a first line that is not one token", func() {
			_, err := ParseTopicKeepaliveVerdict(ctx, "the probe could not run\n")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})

	ginkgo.Describe("ParseParkNudges", func() {
		ginkgo.It("reads the session id, roster name and verbatim message", func() {
			output := "NUDGE abc123 quiet 42m (worker-a) :: still waiting on the PR\n"

			nudges, err := ParseParkNudges(ctx, output)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(nudges).To(gomega.Equal([]ParkNudge{{
				SessionID: "abc123",
				Name:      "worker-a",
				Message:   "still waiting on the PR",
			}}))
		})

		// ⚠️ Only the FIRST `::` separates. A message quoting one must survive
		// intact, or the operator reads a truncated instruction.
		ginkgo.It("keeps a message that contains its own ::", func() {
			output := "NUDGE abc123 quiet 42m (worker-a) :: note the key :: value pair\n"

			nudges, err := ParseParkNudges(ctx, output)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(nudges[0].Message).To(gomega.Equal("note the key :: value pair"))
		})

		ginkgo.It("reads an empty name for a session the roster cannot map", func() {
			output := "NUDGE abc123 quiet 42m () :: still quiet\n"

			nudges, err := ParseParkNudges(ctx, output)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(nudges[0].Name).To(gomega.BeEmpty())
		})

		ginkgo.It("ignores the summary line and any other output", func() {
			output := "park-nudge: 1 nudged · 0 suppressed\nNUDGE abc123 quiet 42m (worker-a) :: x\n"

			nudges, err := ParseParkNudges(ctx, output)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(nudges).To(gomega.HaveLen(1))
		})

		ginkgo.It("refuses a nudge line with no message separator", func() {
			_, err := ParseParkNudges(ctx, "NUDGE abc123 quiet 42m (worker-a)\n")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})

})
