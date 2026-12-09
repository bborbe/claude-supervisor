// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Expected values captured from the Python (_beside / _sibling).
var _ = ginkgo.Describe("flagged-rows launcher helpers", func() {
	ginkgo.It("resolves a launcher beside the arm's launcher", func() {
		gomega.Expect(FlaggedBesideLauncher("cc-mgr", "/scripts/cc-private")).
			To(gomega.Equal("/scripts/cc-mgr"))
		gomega.Expect(FlaggedBesideLauncher("/abs/cc-mgr", "/scripts/cc-private")).
			To(gomega.Equal("/abs/cc-mgr"))
		gomega.Expect(FlaggedBesideLauncher("cc-mgr", "")).To(gomega.Equal("cc-mgr"))
	})

	ginkgo.It("derives the -claude sibling, stripping -deepseek first", func() {
		gomega.Expect(FlaggedSiblingLauncher("/scripts/cc-private", "-deepseek", "-claude")).
			To(gomega.Equal("/scripts/cc-private-claude"))
		gomega.Expect(FlaggedSiblingLauncher("/scripts/cc-private-claude", "-deepseek", "-claude")).
			To(gomega.Equal("/scripts/cc-private-claude"))
		gomega.Expect(FlaggedSiblingLauncher("/scripts/cc-x-deepseek", "-deepseek", "-claude")).
			To(gomega.Equal("/scripts/cc-x-claude"))
	})
})
