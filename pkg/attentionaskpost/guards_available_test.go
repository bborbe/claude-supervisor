// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("Guard availability", func() {
	ginkgo.It("reports the inlined guards as available", func() {
		gomega.Expect(attentionaskpost.ManagerGuardAvailable()).To(gomega.BeTrue())
		gomega.Expect(attentionaskpost.WideReachGuardAvailable()).To(gomega.BeTrue())
	})

	ginkgo.It("keeps the Python fail-open warning strings", func() {
		gomega.Expect(attentionaskpost.ManagerGuardUnavailableWarning).To(gomega.ContainSubstring("manager-owned check skipped"))
		gomega.Expect(attentionaskpost.WideReachGuardUnavailableWarning).To(gomega.ContainSubstring("task-decision resolver unavailable"))
	})
})
