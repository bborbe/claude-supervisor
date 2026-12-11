// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("the parked verb", func() {
	ginkgo.It("recognises a later-on closer", func() {
		gomega.Expect(managerfleet.IsParkedVerb("later (on card 3f9a1c7e answered): re-run")).To(gomega.BeTrue())
	})

	ginkgo.It("does not treat a plain next step as parked", func() {
		gomega.Expect(managerfleet.IsParkedVerb("nothing")).To(gomega.BeFalse())
	})

	// The entity is text a pane renders. Before normalization a padded `nothing`
	// failed the comparison and a parked session read as an open question.
	ginkgo.It("strips the nbsp entity before comparing", func() {
		gomega.Expect(managerfleet.NormalizeCloser("&nbsp;&nbsp;&nbsp;&nbsp;nothing")).To(gomega.Equal("nothing"))
		gomega.Expect(managerfleet.IsParkedVerb("&nbsp;later (on card answered): re-run")).To(gomega.BeTrue())
	})

	ginkgo.It("collapses internal whitespace", func() {
		gomega.Expect(managerfleet.NormalizeCloser("later   (on\n card  )")).To(gomega.Equal("later (on card )"))
	})

	// A bare `later` with no `(on …` is not the parked form: the verb is the whole
	// phrase, and a looser match would park anything that merely starts `later`.
	ginkgo.It("does not park a bare later", func() {
		gomega.Expect(managerfleet.IsParkedVerb("later")).To(gomega.BeFalse())
		gomega.Expect(managerfleet.IsParkedVerb("later on")).To(gomega.BeFalse())
	})
})
