// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// topicLegendFixtureBuckets is the legend in the shape the guard parses: five buckets, each
// definition naming its `status` key, `phase: execution` present only in the orphan shape.
const topicLegendFixtureBuckets = "\n" +
	"   - **`✅ done`** — `status: completed`. ` · aborted` suffix when `status: aborted`.\n" +
	"   - **`⏸️ blocked/hold`** — `status: hold`. ⚠️ **`status: backlog` renders NO glyph** per the\n" +
	"     render doc.\n" +
	"   - **`⚠️ problem`** — `status: in_progress`, `phase: execution`, and no `claude_session_id`.\n" +
	"   - **`🔄 progressing`** — `status: in_progress`, and not `⚠️ problem` above.\n" +
	"   - **`🚀 ready-to-start`** — `status: next`, **or its legacy alias `status: todo`**. ⚠️ **A\n" +
	"     `next` goal renders `🚀` whatever its `phase`.**\n"

const (
	topicLegendFixtureHead = "3. **Classify each goal row.** One cell per goal, keyed on `status`.\n\n"
	topicLegendFixtureTail = "\n4. **Count the goals.** The topic tier has no per-goal slot.\n"
)

// topicLegendFixture renders a whole agent document around a bucket block.
func topicLegendFixture(buckets string) string {
	return topicLegendFixtureHead + buckets + topicLegendFixtureTail
}

var _ = ginkgo.Describe("topic-goal-row-legend", func() {
	var root, path string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		path = filepath.Join(root, "legend.md")
		writeFixture(root, "legend.md", topicLegendFixture(topicLegendFixtureBuckets))
	})

	run := func() (string, string, int) {
		var stdout, stderr strings.Builder
		code := runTopicGoalRowLegend(root, []string{path}, &stdout, &stderr)
		return stdout.String(), stderr.String(), code
	}
	fails := func(text, needle string) {
		writeFixture(root, "legend.md", text)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1), stderr)
		gomega.Expect(stderr).To(gomega.ContainSubstring(needle))
	}

	ginkgo.It("passes a status-keyed legend", func() {
		stdout, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"  goal-row legend status-keyed (5 buckets, no liveness/phase key)\n"))
	})

	ginkgo.It("passes the repository's own legend", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var stdout, stderr strings.Builder
		code := runTopicGoalRowLegend(repoRoot, nil, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.Equal(
			"  goal-row legend status-keyed (6 buckets, no liveness/phase key)\n"))
	})

	ginkgo.It("fails a `⌛` bucket — the whole label is the key, never the glyph alone", func() {
		fails(topicLegendFixture(topicLegendFixtureBuckets+
			"   - **`⌛ waiting-approval`** — `phase: todo`.\n"), "`⌛` is a bucket again")
	})

	ginkgo.It("fails a bucket that names no status key", func() {
		fails(topicLegendFixture(strings.Replace(topicLegendFixtureBuckets,
			"`status: next`", "`phase` `planning`", 1)), "does not name its key")
	})

	ginkgo.It("fails every retracted liveness predicate", func() {
		for _, phrase := range []string{"the topic manager is live", "is not live", "LIVE"} {
			bad := strings.Replace(topicLegendFixtureBuckets,
				"`status: in_progress`, and not `⚠️ problem` above.",
				"`status: in_progress` and "+phrase+".", 1)
			fails(topicLegendFixture(bad), "carries the retracted key")
		}
	})

	ginkgo.It("fails `phase: todo` used as the ready bucket's key", func() {
		fails(topicLegendFixture(strings.Replace(topicLegendFixtureBuckets,
			"`status: next`, **or its legacy alias `status: todo`**", "`phase: todo`", 1)),
			"does not name its key")
	})

	ginkgo.It("fails a legend that drops the `status: todo` legacy alias", func() {
		fails(topicLegendFixture(strings.Replace(topicLegendFixtureBuckets,
			", **or its legacy alias `status: todo`**", "", 1)), "legacy alias")
	})

	ginkgo.It("fails a block that no longer states backlog renders no glyph", func() {
		fails(topicLegendFixture(strings.Replace(topicLegendFixtureBuckets,
			"renders NO glyph", "renders a glyph", 1)), "backlog")
	})

	ginkgo.It("fails a missing bucket", func() {
		fails(topicLegendFixture(strings.Replace(topicLegendFixtureBuckets,
			"   - **`🔄 progressing`**", "   - removed", 1)), "missing bucket")
	})

	ginkgo.It("fails an unbounded block loudly", func() {
		writeFixture(root, "legend.md", topicLegendFixtureHead+topicLegendFixtureBuckets)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Count the goals"))
	})

	ginkgo.It("fails a document with no step 3", func() {
		writeFixture(root, "legend.md", "# Agent\n\nno steps\n")
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Classify each goal row"))
	})
})
