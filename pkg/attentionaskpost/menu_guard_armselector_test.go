// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("NormSessionName", func() {
	ginkgo.It("strips a leading decoration and lowercases", func() {
		gomega.Expect(attentionaskpost.NormSessionName("⚙ Some Topic Manager")).
			To(gomega.Equal("some topic manager"))
	})
})

var _ = ginkgo.Describe("ManagerNameForms", func() {
	ginkgo.It("strips the manager and tier suffixes", func() {
		forms := attentionaskpost.ManagerNameForms("Some Topic Manager")
		gomega.Expect(forms).To(gomega.ContainElement("Some Topic Manager"))
		gomega.Expect(forms).To(gomega.ContainElement("Some Topic"))
		gomega.Expect(forms).To(gomega.ContainElement("Some"))
	})
})

var _ = ginkgo.Describe("ManagerSubject", func() {
	topics := map[string]string{"some topic": "Some Topic"}
	goals := map[string]string{"my goal": "My Goal"}

	ginkgo.It("matches a topic by suffix-stripped name", func() {
		kind, title := attentionaskpost.ManagerSubject("Some Topic Manager", topics, goals)
		gomega.Expect(kind).To(gomega.Equal("topic"))
		gomega.Expect(title).To(gomega.Equal("Some Topic"))
	})

	ginkgo.It("matches a goal through the leading-decoration strip", func() {
		kind, title := attentionaskpost.ManagerSubject("⚙ My Goal Manager", topics, goals)
		gomega.Expect(kind).To(gomega.Equal("goal"))
		gomega.Expect(title).To(gomega.Equal("My Goal"))
	})

	ginkgo.It("returns empty when nothing matches", func() {
		kind, _ := attentionaskpost.ManagerSubject("Nobody", topics, goals)
		gomega.Expect(kind).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ManagerArm", func() {
	topics := map[string]string{"some topic": "Some Topic"}

	ginkgo.It("returns root for the root name", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Fleet Manager"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmRoot))
	})

	ginkgo.It("returns name when the name resolves to a page", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Some Topic Manager"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmName))
	})

	ginkgo.It("returns empty when no arm matches", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Nobody", "sessionId": "s1"}, topics, nil,
		)).To(gomega.BeEmpty())
	})
})
