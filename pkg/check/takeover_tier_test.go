// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// removeFixture deletes root/rel, so a test can prove a missing file fails loudly rather than
// passing silently.
func removeFixture(root, rel string) error {
	return os.Remove(filepath.Join(root, rel))
}

var _ = ginkgo.Describe("takeover-tier", func() {
	const (
		topicBody = "**name the tier it must ask as: `tier: topic`.**\n"
		goalBody  = "  --tier <the tier your dispatch named: topic, else goal> --action reap\n"
	)

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, takeoverTierTopicRel, topicBody)
		writeFixture(root, takeoverTierGoalRel, goalBody)
	})

	ginkgo.It("passes when the dispatch names the tier and the gate reads it", func() {
		stdout, stderr, code := runCheck(runTakeoverTier, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"takeover-tier ok: the topic act leg names tier: topic and goal-drive reads the named tier\n"))
	})

	ginkgo.It("fails a dispatch that names no tier", func() {
		writeFixture(root, takeoverTierTopicRel, "dispatch without a tier\n")
		_, stderr, code := runCheck(runTakeoverTier, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("takeover-tier FAILED: 1 problem(s)"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name 'tier: topic'"))
	})

	ginkgo.It("fails a gate line that reads a constant instead of the named tier", func() {
		writeFixture(root, takeoverTierGoalRel, "  --tier <this leg's tier>\n")
		_, stderr, code := runCheck(runTakeoverTier, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("takeover-tier FAILED: 2 problem(s)"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not read 'the tier your dispatch named'"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("still carries \"--tier <this leg's tier>\""))
	})

	ginkgo.It("fails a missing topic act leg", func() {
		gomega.Expect(removeFixture(root, takeoverTierTopicRel)).To(gomega.Succeed())
		_, stderr, code := runCheck(runTakeoverTier, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot be read"))
	})
})
