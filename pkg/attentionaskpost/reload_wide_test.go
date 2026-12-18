// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ReloadRouteVerdict", func() {
	live := true
	dead := false

	ginkgo.It("is not this rule when no /reload-plugins is named", func() {
		refusal, note := attentionaskpost.ReloadRouteVerdict(nil, "plain", "", nil)
		gomega.Expect(refusal).To(gomega.BeNil())
		gomega.Expect(note).To(gomega.BeNil())
	})

	ginkgo.It("refuses when --subject is missing", func() {
		refusal, _ := attentionaskpost.ReloadRouteVerdict(nil, "run /reload-plugins", "", nil)
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("--subject is required"))
	})

	ginkgo.It("refuses when --subject is whitespace-only", func() {
		refusal, note := attentionaskpost.ReloadRouteVerdict(nil, "run /reload-plugins", "   ", nil)
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("--subject is required"))
		gomega.Expect(note).To(gomega.BeNil())
	})

	ginkgo.It("refuses when the subject is live", func() {
		refusal, _ := attentionaskpost.ReloadRouteVerdict(nil, "run /reload-plugins", "abc123", &live)
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("is addressable"))
	})

	ginkgo.It("accepts with a note when the subject is absent", func() {
		refusal, note := attentionaskpost.ReloadRouteVerdict(nil, "run /reload-plugins", "abc123", &dead)
		gomega.Expect(refusal).To(gomega.BeNil())
		gomega.Expect(note).NotTo(gomega.BeNil())
		gomega.Expect(*note).To(gomega.ContainSubstring("no addressable session"))
	})
})

var _ = ginkgo.Describe("WideReachRefusal", func() {
	opts := []attentionaskpost.Option{{Label: "decide"}}

	ginkgo.It("allows an option-less card", func() {
		gomega.Expect(attentionaskpost.WideReachRefusal(nil, attentionaskpost.ResolverResult{Status: attentionaskpost.StatusPending}, true)).To(gomega.BeNil())
	})

	ginkgo.It("refuses when the resolver is unavailable", func() {
		refusal := attentionaskpost.WideReachRefusal(opts, attentionaskpost.ResolverResult{}, false)
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("unavailable"))
	})

	ginkgo.DescribeTable("maps the resolver status",
		func(status string, wantRefusal bool) {
			refusal := attentionaskpost.WideReachRefusal(opts, attentionaskpost.ResolverResult{
				Status: status, Record: "rec", Reason: "why",
			}, true)
			if wantRefusal {
				gomega.Expect(refusal).NotTo(gomega.BeNil())
			} else {
				gomega.Expect(refusal).To(gomega.BeNil())
			}
		},
		ginkgo.Entry("no-task allows", attentionaskpost.StatusNoTask, false),
		ginkgo.Entry("none allows", attentionaskpost.StatusNone, false),
		ginkgo.Entry("accepted allows", attentionaskpost.StatusAccepted, false),
		ginkgo.Entry("pending refuses", attentionaskpost.StatusPending, true),
		ginkgo.Entry("scan-failed refuses", attentionaskpost.StatusScanFailed, true),
	)
})
