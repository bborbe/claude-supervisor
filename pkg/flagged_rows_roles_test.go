// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Expected values captured from the Python (template_slug / normalise_role).
var _ = ginkgo.Describe("flagged-rows role helpers", func() {
	ginkgo.It("extracts the schedule slug from the # Source footer", func() {
		gomega.Expect(FlaggedTemplateSlug(
			"x `bborbe/nuke/task/recurring-schedules/prod/start-day.yaml` y",
		)).To(gomega.Equal("start-day"))
		gomega.Expect(FlaggedTemplateSlug("no match")).To(gomega.Equal(""))
		gomega.Expect(FlaggedTemplateSlug(
			"`bborbe/nuke/task/recurring-schedules/prod/foo.bar-baz_1.yaml`",
		)).To(gomega.Equal("foo.bar-baz_1"))
	})

	ginkgo.It("normalises a known role to itself, else to agent with the raw value", func() {
		cases := []struct{ in, norm, raw string }{
			{"agent", "agent", ""},
			{"manager", "manager", ""},
			{"human", "human", ""},
			{"weird", "agent", "weird"},
			{"", "agent", ""},
		}
		for _, tc := range cases {
			norm, raw := FlaggedNormaliseRole(tc.in)
			gomega.Expect(norm).To(gomega.Equal(tc.norm))
			gomega.Expect(raw).To(gomega.Equal(tc.raw))
		}
	})
})
