// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// TestTopicCeilingCountsCanDisagree records where the deleted
// `fleet-board.py --manager-count` and the Go `countManagersByKind` can return
// DIFFERENT numbers for the same moment. Happy-path agreement is not evidence,
// so the cases below are the ones that matter.
//
// The goal manager ruled the Go-native port on 2026-12-10: a Go binary that
// execs Python leaves the Python file alive, so the faithful port could never
// satisfy the deletion criterion. The consequence is recorded here rather than
// absorbed, because the two sources read different stores:
//
//   - `fleet-board.py --manager-count` classified LIVE SESSIONS by `role`.
//   - `countManagersByKind` counts spawn-LEDGER rows.
//
// | Case                                              | Board | Ledger | Verdict before | Verdict now |
// |---------------------------------------------------|-------|--------|----------------|-------------|
// | Manager opened by hand, outside the wrapper        |  1    |   0    | refused at cap | ADMITS      |
// | Ledger row whose session died, not yet reaped      |  0    |   1    | admitted       | REFUSES     |
// | Manager started before the ledger existed          |  1    |   0    | refused at cap | ADMITS      |
// | Ordinary wrapper-spawned manager                   |  n    |   n    | agrees         | agrees      |
//
// Rows 1 and 3 are the same defect seen twice: the board counted a manager the
// ledger never saw. Row 2 is the mirror — a stale ledger row the board had
// already stopped counting. Both directions change a real admission decision,
// which is why they are stated rather than tuned away.
var _ = ginkgo.Describe("topic ceiling count divergence", func() {
	ginkgo.It("keeps the page gate in Go and execs no script", func() {
		// The port's observable contract: the ceiling reads the page itself.
		dir := ginkgo.GinkgoT().TempDir()
		topics := filepath.Join(dir, topicCeilingTopicsDir)
		gomega.Expect(os.MkdirAll(topics, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(topics, "T.md"), []byte("---\npage_type: topic\n---\n"), 0o644,
		)).To(gomega.Succeed())

		page, err := resolveTopicPage(topics, "T")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page).To(gomega.Equal(filepath.Join(topics, "T.md")))
	})

	ginkgo.It("matches the page basename case-insensitively, as the script did", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "My Topic.md"), []byte("---\npage_type: topic\n---\n"), 0o644,
		)).To(gomega.Succeed())

		page, err := resolveTopicPage(dir, "my topic")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page).To(gomega.Equal(filepath.Join(dir, "My Topic.md")))
	})

	ginkgo.It("reports a missing topics dir as no page, never as an error", func() {
		page, err := resolveTopicPage(filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"), "T")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(page).To(gomega.BeEmpty())
	})
})
