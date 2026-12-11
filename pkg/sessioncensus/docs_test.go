// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// censusDocsPath is the tracked page the classification contract lives on. The
// test's working directory is the package directory.
const censusDocsPath = "../../docs/session-census.md"

var _ = ginkgo.Describe("docs: the classification contract names every enum value", func() {
	ginkgo.It("carries every label value, the manager census link and the log path", func() {
		raw, err := os.ReadFile(censusDocsPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred(),
			"docs/session-census.md is missing or unreadable")
		document := string(raw)

		values := make([]string, 0, len(Kinds)+len(Modes)+len(Roles)+len(TaskModes)+2)
		values = append(values, Kinds...)
		values = append(values, Modes...)
		values = append(values, Roles...)
		values = append(values, TaskModes...)
		values = append(values, ReasonEntrypoint, ReasonManagerHeadless)
		for _, value := range values {
			gomega.Expect(document).To(gomega.ContainSubstring("`"+value+"`"),
				"docs/session-census.md does not name the label value %q", value)
		}

		gomega.Expect(document).To(gomega.ContainSubstring("manager-census"),
			"docs/session-census.md does not name the manager census")
		gomega.Expect(document).To(
			gomega.ContainSubstring("~/Library/Logs/claude-session-census.log"),
			"docs/session-census.md does not name the census log path",
		)
	})
})
