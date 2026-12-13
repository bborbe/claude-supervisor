// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"math"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("BuildSessions", func() {
	ginkgo.It("projects every documented field", func() {
		rows := []fleetboard.Row{{
			SessionID:       "s1",
			Bucket:          fleetboard.BucketNeedsInput,
			Label:           "Worker",
			Role:            fleetboard.RoleWorker,
			TaskTitle:       "Some Task",
			TaskTitleReason: "stamped title",
			Subject:         "",
			Parent:          "m1",
			Age:             age(12.3456),
			Unblocks:        "operator-keystroke",
		}}

		got := fleetboard.BuildSessions(rows)

		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(got[0].Bucket).To(gomega.Equal(fleetboard.BucketNeedsInput))
		gomega.Expect(got[0].TaskTitle).NotTo(gomega.BeNil())
		gomega.Expect(*got[0].TaskTitle).To(gomega.Equal("Some Task"))
		gomega.Expect(got[0].Parent).NotTo(gomega.BeNil())
		gomega.Expect(*got[0].Parent).To(gomega.Equal("m1"))
		// An absent field is null, never "": the Python emits null and the frozen
		// fixture records it, so "" is a divergence a JSON consumer can see.
		gomega.Expect(got[0].Subject).To(gomega.BeNil())
		gomega.Expect(*got[0].Age).To(gomega.Equal(12.346))
	})

	ginkgo.It("emits a nil age for a missing or infinite one", func() {
		rows := []fleetboard.Row{
			{SessionID: "missing", Age: nil},
			{SessionID: "never", Age: age(math.Inf(1))},
		}

		got := fleetboard.BuildSessions(rows)

		gomega.Expect(got[0].Age).To(gomega.BeNil())
		gomega.Expect(got[1].Age).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("ManagersOf", func() {
	ginkgo.It("keeps only the sessions the grouping calls managers", func() {
		registry := map[string]string{"m1": "Manager One", "w1": "Worker One", "w2": "Worker Two"}
		g := &fleetboard.Grouping{Roles: map[string]fleetboard.Role{
			"m1": fleetboard.RoleManager,
			"w1": fleetboard.RoleWorker,
		}}

		got := fleetboard.ManagersOf(registry, g)

		gomega.Expect(got).To(gomega.Equal(map[string]string{"m1": "Manager One"}))
	})
})
