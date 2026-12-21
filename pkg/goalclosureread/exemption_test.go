// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalclosureread_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

var _ = ginkgo.Describe("ExemptionFor", func() {
	ginkgo.It("admits a goal page with a frontmatter fence and no Definition of Done", func() {
		body := "# Success Criteria\n- [ ] a\n"
		text := "---\npage_type: goal\ncreated: 2026-06-01\n---\n" + body
		gomega.Expect(goalclosureread.ExemptionFor("goal", text, &body)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a goal page without a frontmatter fence", func() {
		body := "# Success Criteria\n- [ ] a\n"
		text := "page_type: goal\ncreated: 2026-06-01\n" + body
		gomega.Expect(goalclosureread.ExemptionFor("goal", text, &body)).To(gomega.BeFalse())
	})
})
