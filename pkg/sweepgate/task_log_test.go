// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("TaskLog", func() {
	const logWithOne = "---\npage_type: log\n---\n\n- 2026-12-29 — first entry\n"

	ginkgo.It("names the log file under logs/tasks", func() {
		gomega.Expect(TaskLogPath("Alpha")).To(gomega.Equal("logs/tasks/Alpha Log.md"))
	})

	ginkgo.It("hashes the dated entry body, so an append moves the hash", func() {
		before := LogProgressHash(logWithOne)
		after := LogProgressHash(logWithOne + "- 2026-12-29 — second entry\n")
		gomega.Expect(after).NotTo(gomega.Equal(before))
	})

	ginkgo.It("ignores the frontmatter, so a bulk move leaves the hash unchanged", func() {
		gomega.Expect(LogProgressHash(logWithOne)).To(gomega.Equal(
			LogProgressHash("- 2026-12-29 — first entry\n"),
		))
	})

	ginkgo.It("reads a log with no dated entry as an empty body", func() {
		gomega.Expect(LogEntryBody("---\npage_type: log\n---\n\n")).To(gomega.BeEmpty())
		gomega.Expect(LogProgressHash("---\npage_type: log\n---\n\n")).To(gomega.Equal(
			LogProgressHash(""),
		))
	})

	ginkgo.It("tails the last non-empty entry line", func() {
		gomega.Expect(LogProgressTail(logWithOne + "- 2026-12-29 — second entry\n")).To(gomega.Equal(
			"- 2026-12-29 — second entry",
		))
		gomega.Expect(LogProgressTail("---\npage_type: log\n---\n\n")).To(gomega.BeEmpty())
	})
})
