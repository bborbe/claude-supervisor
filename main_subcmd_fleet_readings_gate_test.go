// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// `fleet-readings-gate` is a registered subcommand; its argument, output and parity
// behaviour live in `pkg/fleetreadingsgate`.
var _ = ginkgo.Describe("fleet-readings-gate subcommand", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("fleet-readings-gate"))
	})

	ginkgo.It("dispatches the helper and refuses an unknown flag with exit 2", func() {
		code, handled := dispatchSubcommand(
			[]string{"claude-wrapper", "fleet-readings-gate", "--no-such-flag"})
		gomega.Expect(handled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(2))
	})
})
