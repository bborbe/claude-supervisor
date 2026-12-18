// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("answer-tier resolver", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.Describe("AnswerTier.Mismatch", func() {
		ginkgo.It("is false when the answerer is the expected tier", func() {
			gomega.Expect(AnswerTier{Allowed: true, Expected: "m1", Tier: "goal"}.Mismatch()).
				To(gomega.BeFalse())
		})

		ginkgo.It("is true when a resolved tier differs from the answerer", func() {
			gomega.Expect(AnswerTier{Allowed: false, Expected: "m1", Tier: "goal"}.Mismatch()).
				To(gomega.BeTrue())
		})

		ginkgo.It("is false on cannot-tell, which is never a refusal", func() {
			gomega.Expect(AnswerTier{
				Allowed: false, Expected: "", Tier: AnswerTierCannotTell,
			}.Mismatch()).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("RosterToolServer.answerTier", func() {
		ginkgo.It("uses the injected resolver", func() {
			server := &RosterToolServer{
				AnswerTier: fakeAnswerTier{tier: AnswerTier{
					Allowed: true, Expected: "m1", Tier: "goal", Answerer: "m1",
				}},
			}

			out, failure := server.answerTier(ctx, "w1", "m1")

			gomega.Expect(failure).To(gomega.BeEmpty())
			gomega.Expect(out.Expected).To(gomega.Equal("m1"))
			gomega.Expect(out.Tier).To(gomega.Equal("goal"))
		})

		ginkgo.It("reports an unconfigured probe when neither resolver nor script is set", func() {
			out, failure := (&RosterToolServer{}).answerTier(ctx, "w1", "m1")

			gomega.Expect(out).To(gomega.Equal(AnswerTier{}))
			gomega.Expect(failure).To(gomega.ContainSubstring("not wired"))
		})
	})
})
