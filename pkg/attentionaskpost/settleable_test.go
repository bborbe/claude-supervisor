// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ManagerSettleableOnly", func() {
	ginkgo.It("is false for an option-less card", func() {
		gomega.Expect(attentionaskpost.ManagerSettleableOnly(nil, "p")).To(gomega.BeFalse())
	})

	ginkgo.It("is false when the producer is not a manager session", func() {
		gomega.Expect(attentionaskpost.ManagerSettleableOnly(
			[]attentionaskpost.Option{{Label: "Open the approved row"}}, "nobody",
		)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("OperatorOnlyByForm", func() {
	ginkgo.It("is true for an approve: closer", func() {
		gomega.Expect(attentionaskpost.OperatorOnlyByForm("approve: run the deploy", "")).To(gomega.BeTrue())
	})

	ginkgo.It("is false for a plain prose payload", func() {
		gomega.Expect(attentionaskpost.OperatorOnlyByForm("", "which option do you prefer?")).To(gomega.BeFalse())
	})
})
