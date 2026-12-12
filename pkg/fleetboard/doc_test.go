// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func ptr(s string) *string { return &s }

var _ = ginkgo.Describe("BuildDoc", func() {
	var in fleetboard.BuildDocInput

	ginkgo.BeforeEach(func() {
		in = fleetboard.BuildDocInput{
			Registry: fleetboard.Registry{
				"s1": {Name: "A", Status: "busy"},
				"s2": {Name: "B", Status: "idle"},
			},
			Rows: []fleetboard.Row{
				{SessionID: "s1", Bucket: fleetboard.BucketRunning, Label: "A", Unblocks: "working"},
				{SessionID: "s2", Bucket: fleetboard.BucketIdle, Label: "B", Unblocks: "nudge"},
			},
			Tree:  [][]string{{"A"}, {"B"}},
			Order: []string{"s1", "s2"},
			URLs:  []*string{ptr("s1"), ptr("s2")},
			Fresh: map[string]bool{"s1": true},
		}
	})

	ginkgo.It("assembles the counts, saturation and coverage of a complete board", func() {
		doc := fleetboard.BuildDoc(in)

		gomega.Expect(doc.RegistryCount).To(gomega.Equal(2))
		gomega.Expect(doc.RowCount).To(gomega.Equal(2))
		gomega.Expect(doc.TreeRows).To(gomega.Equal(2))
		gomega.Expect(doc.Counts[fleetboard.BucketRunning]).To(gomega.Equal(1))
		gomega.Expect(doc.Counts[fleetboard.BucketIdle]).To(gomega.Equal(1))
		gomega.Expect(doc.Counts[fleetboard.BucketProblem]).To(gomega.Equal(0))
		gomega.Expect(doc.UnblocksCounts[fleetboard.UnblocksWorking]).To(gomega.Equal(1))
		gomega.Expect(doc.UnblocksCounts[fleetboard.UnblocksNudge]).To(gomega.Equal(1))
		gomega.Expect(doc.Saturation.Numerator).To(gomega.Equal(1))
		gomega.Expect(doc.Saturation.Denominator).To(gomega.Equal(2))
		gomega.Expect(doc.CoverageOK).To(gomega.BeTrue())
		gomega.Expect(doc.Residual).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps every fixed-set key present even at zero", func() {
		doc := fleetboard.BuildDoc(in)

		gomega.Expect(doc.Counts).To(gomega.HaveLen(len(fleetboard.BucketOrder)))
		gomega.Expect(doc.UnblocksCounts).To(gomega.HaveLen(len(fleetboard.UnblocksValues)))
		gomega.Expect(doc.Counts).To(gomega.HaveKey(fleetboard.BucketProblem))
		gomega.Expect(doc.UnblocksCounts).To(gomega.HaveKey(fleetboard.UnblocksReap))
	})

	ginkgo.It("fails coverage when a row never reaches the tree", func() {
		in.Order = []string{"s1"}
		doc := fleetboard.BuildDoc(in)

		gomega.Expect(doc.CoverageOK).To(gomega.BeFalse())
		gomega.Expect(doc.CoverageErrors).To(gomega.ContainElement(
			gomega.ContainSubstring("session rows missing from the tree: ['s2']")))
	})

	ginkgo.It("reports a residual without treating it as an error", func() {
		in.Fresh = map[string]bool{"s1": true, "ghost": true}
		doc := fleetboard.BuildDoc(in)

		gomega.Expect(doc.Residual).To(gomega.Equal([]string{"ghost"}))
		gomega.Expect(doc.CoverageOK).To(gomega.BeTrue())
	})
})
