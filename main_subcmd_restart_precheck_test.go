// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("restart-precheck subcommand", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("restart-precheck"))
	})

	ginkgo.It("parses <session-id> and --sessions-dir", func() {
		sid, dir, help, ok := parseRestartPrecheckArgs(
			[]string{"sid-1", "--sessions-dir", "/tmp/s"},
		)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(help).To(gomega.BeFalse())
		gomega.Expect(sid).To(gomega.Equal("sid-1"))
		gomega.Expect(dir).To(gomega.Equal("/tmp/s"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		_, _, _, ok := parseRestartPrecheckArgs([]string{"sid-1", "--bogus"})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})
