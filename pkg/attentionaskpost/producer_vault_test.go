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

var _ = ginkgo.Describe("TruncatedRef", func() {
	ginkgo.It("accepts a 32-char dashless uuid", func() {
		gomega.Expect(attentionaskpost.TruncatedRef("owner:" + strings.Repeat("a", 32))).To(gomega.BeEmpty())
	})

	ginkgo.It("returns a short hex subject as truncated", func() {
		ref := "owner:" + strings.Repeat("a", 8)
		gomega.Expect(attentionaskpost.TruncatedRef(ref)).To(gomega.Equal(ref))
	})

	ginkgo.It("ignores a non-matching ref and the empty string", func() {
		gomega.Expect(attentionaskpost.TruncatedRef("drive-escalate")).To(gomega.BeEmpty())
		gomega.Expect(attentionaskpost.TruncatedRef("")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ProducerOrRefuse", func() {
	ginkgo.It("defaults to the owner liveness ref", func() {
		producer, ref, refusal := attentionaskpost.ProducerOrRefuse("p1", "", "")
		gomega.Expect(refusal).To(gomega.BeNil())
		gomega.Expect(producer).To(gomega.Equal("p1"))
		gomega.Expect(ref).To(gomega.Equal("owner:p1"))
	})

	ginkgo.It("falls back to the session id when no producer is passed", func() {
		producer, ref, refusal := attentionaskpost.ProducerOrRefuse("", "", "sess-1")
		gomega.Expect(refusal).To(gomega.BeNil())
		gomega.Expect(producer).To(gomega.Equal("sess-1"))
		gomega.Expect(ref).To(gomega.Equal("owner:sess-1"))
	})

	ginkgo.It("refuses when there is no producer at all", func() {
		_, _, refusal := attentionaskpost.ProducerOrRefuse("", "", "")
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("no --producer-id"))
	})

	ginkgo.It("refuses a truncated liveness ref", func() {
		_, _, refusal := attentionaskpost.ProducerOrRefuse("p1", "owner:abcdef12", "")
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.ContainSubstring("truncated session id"))
	})
})

var _ = ginkgo.Describe("ResolveVault", func() {
	ginkgo.It("returns an existing explicit vault path", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(attentionaskpost.ResolveVault("p1", nil, dir)).To(gomega.Equal(dir))
	})
})
