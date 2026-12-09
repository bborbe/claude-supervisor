// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// parkedLeverSuite pins the properties the Python suite graded: a vague lever is
// refused, the owner taxonomy is closed, and every row carries all four fields.

var _ = ginkgo.Describe("parked-lever", func() {
	noLink := func(string) string { return "jump:123" }

	render := func(config ParkedLeverConfig, jumpLink ParkedLeverJumpLink) string {
		line, err := ParkedLeverRender(config, jumpLink)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return line
	}

	ginkgo.Describe("rejected levers", func() {
		ginkgo.It("refuses the fleet and CI", func() {
			for _, lever := range []string{"the fleet", "fleet", "CI", "ci", "the CI",
				"the pipeline", "someone", "wait", "time", "eventually", "tbd"} {
				_, err := ParkedLeverRender(ParkedLeverConfig{
					Pane: "-", Waits: "x", Lever: lever, Owner: "manager"}, noLink)
				gomega.Expect(err).To(gomega.HaveOccurred(), "lever %q must be refused", lever)
			}
		})

		ginkgo.It("accepts a concrete act", func() {
			for _, lever := range []string{
				"nudge the worker with the disk evidence",
				"re-arm the attention watcher",
				"reap: send the close evidence",
				"approve the todo row",
			} {
				gomega.Expect(parkedLeverValidateLever(lever)).To(gomega.Equal(lever))
			}
		})

		ginkgo.It("refuses an empty lever", func() {
			_, err := parkedLeverValidateLever("   ")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})

	ginkgo.Describe("owner taxonomy", func() {
		ginkgo.DescribeTable("accepts the three kinds",
			func(raw, want string) {
				got, err := parkedLeverValidateOwner(raw)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(got).To(gomega.Equal(want))
			},
			ginkgo.Entry("manager", "manager", "manager"),
			ginkgo.Entry("operator case-folded", "Operator", "operator"),
			ginkgo.Entry("machine names its watcher",
				"machine: attention-watcher", "machine: attention-watcher"),
			ginkgo.Entry("machine keeps the watcher's case",
				" Machine:  CronJob ", "machine: CronJob"),
		)

		ginkgo.It("refuses a machine with no watcher", func() {
			for _, raw := range []string{"machine:", "machine:   "} {
				_, err := parkedLeverValidateOwner(raw)
				gomega.Expect(err).To(gomega.HaveOccurred())
			}
		})

		ginkgo.It("refuses a machine naming a non-watcher", func() {
			_, err := parkedLeverValidateOwner("machine: the fleet")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("refuses an unknown owner", func() {
			for _, raw := range []string{"the fleet", "nobody", "everyone", "ops", ""} {
				_, err := parkedLeverValidateOwner(raw)
				gomega.Expect(err).To(gomega.HaveOccurred(), "owner %q must be refused", raw)
			}
		})
	})

	ginkgo.Describe("row shape", func() {
		ginkgo.It("renders all four fields in order", func() {
			row := render(ParkedLeverConfig{
				Pane: "123", Waits: "an approve: card", Lever: "nudge it", Owner: "manager",
			}, noLink)
			gomega.Expect(row).To(gomega.Equal(
				"jump:123 · waits: an approve: card · lever: nudge it · owner: manager"))
		})

		ginkgo.It("renders the two pane absences distinctly", func() {
			gomega.Expect(render(ParkedLeverConfig{
				Pane: "-", Waits: "a gate", Lever: "approve it", Owner: "operator"}, noLink)).
				To(gomega.HavePrefix("no pane (headless)"))
			gomega.Expect(render(ParkedLeverConfig{
				Pane: "?", Waits: "a gate", Lever: "approve it", Owner: "operator"}, noLink)).
				To(gomega.HavePrefix("pane unresolved (tab worker"))
		})

		ginkgo.It("falls back to the command form when the resolver cannot answer", func() {
			row := render(ParkedLeverConfig{
				Pane: "42", Waits: "a gate", Lever: "approve it", Owner: "manager",
			}, func(string) string { return "" })
			gomega.Expect(row).To(gomega.HavePrefix("/supervisor:jump 42"))
		})

		ginkgo.It("collapses whitespace in every field", func() {
			row := render(ParkedLeverConfig{
				Pane: "-", Waits: "  a   gate  ", Lever: " approve  it ", Owner: "manager",
			}, noLink)
			gomega.Expect(row).To(gomega.ContainSubstring("waits: a gate"))
			gomega.Expect(row).To(gomega.ContainSubstring("lever: approve it"))
		})

		// The refusal must not pay for a link it will never print.
		ginkgo.It("does not resolve a link for a refused row", func() {
			called := false
			_, err := ParkedLeverRender(ParkedLeverConfig{
				Pane: "123", Waits: "  ", Lever: "nudge it", Owner: "manager",
			}, func(string) string { called = true; return "jump:123" })
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(called).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RunParkedLever", func() {
		ginkgo.It("exits 2 with REFUSED on stderr", func() {
			var stdout, stderr bytes.Buffer
			exit := RunParkedLever(ParkedLeverConfig{
				Pane: "-", Waits: "x", Lever: "CI", Owner: "manager"}, noLink, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(2))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
			gomega.Expect(stderr.String()).To(gomega.HavePrefix("REFUSED: "))
		})

		ginkgo.It("exits 0 and prints the row", func() {
			var stdout, stderr bytes.Buffer
			exit := RunParkedLever(ParkedLeverConfig{
				Pane: "-", Waits: "a gate", Lever: "approve it", Owner: "manager"},
				noLink, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.BeEmpty())
			gomega.Expect(stdout.String()).To(gomega.HaveSuffix("owner: manager\n"))
		})
	})
})
