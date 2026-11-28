// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("manager names", func() {
	ginkgo.DescribeTable("ManagerName",
		func(subject, kind, expected string) {
			gomega.Expect(ManagerName(subject, kind)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("a goal manager carries its tier", "Build a Thing", OpenKindGoal,
			"Build a Thing Goal Manager"),
		ginkgo.Entry("a topic manager carries its tier", "AI Character Studio", OpenKindTopic,
			"AI Character Studio Topic Manager"),
		ginkgo.Entry("an unknown kind keeps the legacy bare form", "Something", "",
			"Something Manager"),
		ginkgo.Entry("a task kind keeps the legacy bare form", "Some Task", OpenKindTask,
			"Some Task Manager"),
	)

	ginkgo.It("offers the tier form first, then both tiers, then the legacy form", func() {
		gomega.Expect(ManagerNameCandidates("Build a Thing", OpenKindGoal)).To(gomega.Equal([]string{
			"Build a Thing Goal Manager",
			"Build a Thing Topic Manager",
			"Build a Thing Manager",
		}))
	})

	ginkgo.It("finds a live manager still running under the legacy bare name", func() {
		live := []OpenLiveEntry{
			{PID: 7, SessionID: "legacy-session", Name: "Build a Thing Manager"},
		}
		entry, found := liveEntryByManagerName(live, "Build a Thing", OpenKindGoal)
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(entry.SessionID).To(gomega.Equal("legacy-session"))
	})

	ginkgo.It("prefers the tier-qualified entry when both forms are live", func() {
		live := []OpenLiveEntry{
			{PID: 7, SessionID: "legacy-session", Name: "Build a Thing Manager"},
			{PID: 8, SessionID: "goal-session", Name: "Build a Thing Goal Manager"},
		}
		entry, found := liveEntryByManagerName(live, "Build a Thing", OpenKindGoal)
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(entry.SessionID).To(gomega.Equal("goal-session"))
	})

	ginkgo.It("reports no live manager when neither form is present", func() {
		live := []OpenLiveEntry{
			{PID: 9, SessionID: "other", Name: "Another Subject Goal Manager"},
		}
		_, found := liveEntryByManagerName(live, "Build a Thing", OpenKindGoal)
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("managerSuffixStrippedNames",
		func(name string, expected []string) {
			gomega.Expect(managerSuffixStrippedNames(name)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("a goal manager", "Build a Thing Goal Manager",
			[]string{"Build a Thing Goal", "Build a Thing"}),
		ginkgo.Entry("a topic manager", "Build a Thing Topic Manager",
			[]string{"Build a Thing Topic", "Build a Thing"}),
		ginkgo.Entry("a legacy manager", "Build a Thing Manager",
			[]string{"Build a Thing"}),
		ginkgo.Entry("case-insensitively", "build a thing goal manager",
			[]string{"build a thing goal", "build a thing"}),
		ginkgo.Entry("a plain subject", "Build a Thing", nil),
	)

	ginkgo.DescribeTable("openTabName",
		func(request OpenTabRequest, expected string) {
			gomega.Expect(openTabName(request)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("a goal manager", OpenTabRequest{Role: RoleManager, Kind: OpenKindGoal,
			Subject: "Build a Thing"}, "Build a Thing Goal Manager"),
		ginkgo.Entry("a topic manager", OpenTabRequest{Role: RoleManager, Kind: OpenKindTopic,
			Subject: "AI Character Studio"}, "AI Character Studio Topic Manager"),
		ginkgo.Entry("a worker keeps the bare subject", OpenTabRequest{Role: RoleAgent,
			Kind: OpenKindTask, Subject: "Some Task"}, "Some Task"),
	)
})
