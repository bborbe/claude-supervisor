// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ParseLivenessRows", func() {
	ginkgo.It("parses the JSON body after a header line", func() {
		rows, ok := attentionaskpost.ParseLivenessRows(`rows=1 registry_live=1 degraded=0
[{"sessionId":"abc","alive":true}]`)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(rows).To(gomega.HaveLen(1))
	})

	ginkgo.It("returns false when there is no JSON array", func() {
		_, ok := attentionaskpost.ParseLivenessRows("no rows here")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("returns false for invalid JSON", func() {
		_, ok := attentionaskpost.ParseLivenessRows("[not json")
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("SubjectLive", func() {
	rows := []map[string]any{
		{"sessionId": "abcdef1234", "alive": true},
		{"session_id": "zzz999", "alive": false},
	}

	ginkgo.It("returns true for a live matching prefix", func() {
		got := attentionaskpost.SubjectLive("abc", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeTrue())
	})

	ginkgo.It("matches the snake_case session_id field", func() {
		got := attentionaskpost.SubjectLive("ZZZ", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeFalse())
	})

	ginkgo.It("returns false when no row matches", func() {
		got := attentionaskpost.SubjectLive("nope", rows)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.BeFalse())
	})

	ginkgo.It("returns nil for an unknown read", func() {
		gomega.Expect(attentionaskpost.SubjectLive("abc", nil)).To(gomega.BeNil())
		gomega.Expect(attentionaskpost.SubjectLive("", rows)).To(gomega.BeNil())
	})
})
