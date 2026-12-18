// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = ginkgo.Describe("ReadPaneWithEscapes", func() {
	ginkgo.It("returns nil, never an empty string, when the read cannot run", func() {
		// The distinction this test exists for: an EMPTY pane and an UNREADABLE one are
		// different verdicts, and only the second is `error:unreadable`. A reader that
		// returned "" on failure would let a broken pane read as a live empty
		// composer and licence a wake.
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:1")
		got := pkg.ReadPaneWithEscapes(context.Background(), "definitely-not-a-wezterm-binary", "1")
		gomega.Expect(got).To(gomega.BeNil())
	})
})
