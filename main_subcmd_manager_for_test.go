// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("manager-for and approved-not-started subcommand wiring", func() {
	ginkgo.It("registers both helpers", func() {
		names := subcommandNames()
		gomega.Expect(names).To(gomega.ContainElement("manager-for"))
		gomega.Expect(names).To(gomega.ContainElement("approved-not-started"))
	})

	ginkgo.It("task-claim's manager-for reports a missing vault as UNKNOWN", func() {
		_, ok, detail := taskClaimManagerFor("Sample Goal", filepath.Join(ginkgo.GinkgoT().TempDir(), "nope"))
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(detail).To(gomega.ContainSubstring("manager-for exited 2"))
	})
})
