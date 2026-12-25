// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/selfexit"
)

var _ = ginkgo.Describe("self-exit subcommand", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("self-exit"))
	})

	ginkgo.It("rejects arguments it does not know", func() {
		gomega.Expect(runSelfExit([]string{"--force"})).To(gomega.Equal(selfexit.ExitUsage))
		gomega.Expect(runSelfExit([]string{"stray"})).To(gomega.Equal(selfexit.ExitUsage))
	})
})
