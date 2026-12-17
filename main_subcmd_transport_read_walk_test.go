// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// `transport-read-walk` is a registered subcommand; its argument, output and
// parity behaviour live in `pkg/transportreadwalk`.
var _ = ginkgo.Describe("transport-read-walk subcommand", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("transport-read-walk"))
	})

	ginkgo.It("dispatches the helper and refuses an unknown flag with exit 2", func() {
		code, handled := dispatchSubcommand(
			[]string{"claude-wrapper", "transport-read-walk", "--no-such-flag"})
		gomega.Expect(handled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(2))
	})
})
