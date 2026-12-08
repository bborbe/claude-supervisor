// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package operatorwords_test

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/operatorwords"
)

func TestOperatorWords(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Operator Words Suite")
}

var _ = ginkgo.Describe("Matches", func() {
	ginkgo.DescribeTable("the operator-only vocabulary",
		func(text string, expected bool) {
			gomega.Expect(operatorwords.Matches(text)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("prod", "deploy this to prod", true),
		ginkgo.Entry("production", "production is down", true),
		ginkgo.Entry("deploy", "deploy the service", true),
		ginkgo.Entry("make apply", "run make apply", true),
		ginkgo.Entry("make buca", "run make buca", true),
		ginkgo.Entry("merge", "merge the PR", true),
		ginkgo.Entry("release", "cut a release", true),
		ginkgo.Entry("delete", "delete the namespace", true),
		ginkgo.Entry("force", "force push", true),
		ginkgo.Entry("secret", "rotate the secret", true),
		ginkgo.Entry("credential", "the credential expired", true),
		ginkgo.Entry("token", "renew the token", true),
		ginkgo.Entry("live trade", "place a live trade", true),
		ginkgo.Entry("TDR", "ack the TDR", true),
		ginkgo.Entry("approve: verb", "approve: make apply", true),
		ginkgo.Entry("case-insensitive PROD", "PROD", true),
		ginkgo.Entry("a word bound keeps production out of prod", "production", true),
		ginkgo.Entry("a plain question matches nothing", "which colour should the header be?", false),
		ginkgo.Entry("a substring does not match", "productionize", false),
		ginkgo.Entry("empty text", "", false),
	)

	ginkgo.It("exposes the pattern so a reader can embed it", func() {
		gomega.Expect(operatorwords.Pattern).To(gomega.ContainSubstring("make apply"))
	})
})
