// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ParsePayload", func() {
	ginkgo.It("parses a Bash payload", func() {
		tool, input := attentionaskpost.ParsePayload("Bash: git status")
		gomega.Expect(tool).To(gomega.Equal("Bash"))
		gomega.Expect(input["command"]).To(gomega.Equal("git status"))
	})

	ginkgo.It("parses a file tool payload, first line only", func() {
		tool, input := attentionaskpost.ParsePayload("Edit: /tmp/a.txt\nsecond line")
		gomega.Expect(tool).To(gomega.Equal("Edit"))
		gomega.Expect(input["file_path"]).To(gomega.Equal("/tmp/a.txt"))
	})

	ginkgo.It("parses a Skill payload", func() {
		tool, input := attentionaskpost.ParsePayload("Skill: /coding:commit some args")
		gomega.Expect(tool).To(gomega.Equal("Skill"))
		gomega.Expect(input["skill"]).To(gomega.Equal("coding:commit"))
		gomega.Expect(input["args"]).To(gomega.Equal("some args"))
	})

	ginkgo.It("returns nil when the payload names no tool", func() {
		tool, input := attentionaskpost.ParsePayload("no colon here")
		gomega.Expect(tool).To(gomega.BeEmpty())
		gomega.Expect(input).To(gomega.BeNil())
	})

	ginkgo.It("returns nil when the tool token is not an identifier", func() {
		tool, _ := attentionaskpost.ParsePayload("not a tool: x")
		gomega.Expect(tool).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("PayloadTruncatedAtCap", func() {
	ginkgo.It("is true at or above the cap when capped", func() {
		gomega.Expect(attentionaskpost.PayloadTruncatedAtCap(strings.Repeat("a", 2000), true)).To(gomega.BeTrue())
	})

	ginkgo.It("is false when the caller holds the full payload", func() {
		gomega.Expect(attentionaskpost.PayloadTruncatedAtCap(strings.Repeat("a", 2500), false)).To(gomega.BeFalse())
	})
})
