// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

var _ = ginkgo.Describe("pageProgressEntries", func() {
	ginkgo.It("reads the log file's dated entries when the page has one", func() {
		page := pkg.VaultWaitPage{
			Body: "# Progress\n\n- 2026-12-01 — old page entry\n",
			Log:  "---\npage_type: log\n---\n\n- 2026-12-23 — fleet-triage: restarting, the wait is over.\n- 2026-12-24 — a newer line\n",
		}
		gomega.Expect(flaggedtriage.PageProgressEntries(page)).To(gomega.HaveLen(2))
	})
	ginkgo.It("falls back to the page's # Progress when the log holds no dated entry", func() {
		page := pkg.VaultWaitPage{
			Body: "# Progress\n\n- 2026-12-01 — old page entry\n",
			Log:  "---\npage_type: log\n---\n",
		}
		gomega.Expect(flaggedtriage.PageProgressEntries(page)).To(gomega.HaveLen(1))
	})
})
