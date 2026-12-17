// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("pane-wake subcommand", func() {
	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("pane-wake"))
	})

	ginkgo.It("exits 0 on --help", func() {
		gomega.Expect(runPaneWake([]string{"--help"})).To(gomega.Equal(0))
	})

	ginkgo.It("refuses an invocation with no --session", func() {
		gomega.Expect(runPaneWake(nil)).To(gomega.Equal(2))
	})
})
