// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ownership-claim subcommand", func() {
	ginkgo.It("is registered on claude-wrapper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("ownership-claim"))
	})
})
