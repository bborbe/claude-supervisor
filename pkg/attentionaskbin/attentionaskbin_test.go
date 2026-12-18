// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskbin_test

import (
	"os"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskbin"
)

func TestAttentionAskBin(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "attentionaskbin suite")
}

var _ = ginkgo.Describe("Bin", func() {
	ginkgo.It("honours the ATTENTION_ASK_BIN override", func() {
		gomega.Expect(os.Setenv("ATTENTION_ASK_BIN", "/custom/attention-ask")).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Unsetenv("ATTENTION_ASK_BIN") })
		gomega.Expect(attentionaskbin.Bin()).To(gomega.Equal("/custom/attention-ask"))
	})

	ginkgo.It("resolves a path ending in attention-ask", func() {
		_ = os.Unsetenv("ATTENTION_ASK_BIN")
		gomega.Expect(strings.HasSuffix(attentionaskbin.Bin(), "attention-ask")).To(gomega.BeTrue())
	})
})
