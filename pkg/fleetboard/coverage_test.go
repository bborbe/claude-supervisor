// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func set(ids ...string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func joined(errs []string) string { return strings.Join(errs, "\n") }

var _ = ginkgo.Describe("FleetSaturation", func() {
	ginkgo.It("returns a nil ratio for an empty fleet", func() {
		s := fleetboard.FleetSaturation(nil)
		gomega.Expect(s.Numerator).To(gomega.Equal(0))
		gomega.Expect(s.Denominator).To(gomega.Equal(0))
		gomega.Expect(s.Ratio).To(gomega.BeNil())
	})

	ginkgo.It("counts the raw status, so a busy session holding a gate still counts", func() {
		s := fleetboard.FleetSaturation([]string{"busy", "idle", "shell", "waiting"})
		gomega.Expect(s.Numerator).To(gomega.Equal(2))
		gomega.Expect(s.Denominator).To(gomega.Equal(4))
		gomega.Expect(*s.Ratio).To(gomega.Equal(0.5))
	})

	ginkgo.It("returns 1 for a fully working fleet and 0 for a fully idle one", func() {
		gomega.Expect(*fleetboard.FleetSaturation([]string{"busy", "shell"}).Ratio).To(gomega.Equal(1.0))
		gomega.Expect(*fleetboard.FleetSaturation([]string{"idle", "waiting"}).Ratio).To(gomega.Equal(0.0))
	})
})

var _ = ginkgo.Describe("CoverageErrors", func() {
	ginkgo.It("passes a complete board", func() {
		gomega.Expect(fleetboard.CoverageErrors(
			[]string{"a", "b"}, set("a", "b"), set("a"), nil,
		)).To(gomega.BeEmpty())
	})

	ginkgo.It("fails a dropped registry row", func() {
		errs := fleetboard.CoverageErrors([]string{"a"}, set("a", "b"), nil, nil)
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("registry entries with no row: ['b']"))
	})

	ginkgo.It("fails a transcript-fresh registry row that never reached the rows", func() {
		errs := fleetboard.CoverageErrors([]string{"a"}, set("a", "b"), set("a", "b"), nil)
		gomega.Expect(joined(errs)).
			To(gomega.ContainSubstring("transcript-fresh sessions missing from the rows: ['b']"))
	})

	ginkgo.It("fails a duplicated row", func() {
		errs := fleetboard.CoverageErrors([]string{"a", "a"}, set("a"), nil, nil)
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("duplicate rows for one session id"))
	})

	ginkgo.It("does not treat a residual as an error", func() {
		gomega.Expect(fleetboard.CoverageErrors(
			[]string{"a"}, set("a"), set("a", "fresh-only"), nil,
		)).To(gomega.BeEmpty())
	})

	ginkgo.It("catches a row from neither source", func() {
		errs := fleetboard.CoverageErrors([]string{"a", "ghost"}, set("a"), nil, nil)
		gomega.Expect(joined(errs)).
			To(gomega.ContainSubstring("rows from neither the registry nor the heartbeat store: ['ghost']"))
	})

	ginkgo.It("fails a heartbeat session with no row", func() {
		errs := fleetboard.CoverageErrors([]string{"a"}, set("a"), nil, set("beat"))
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("heartbeat sessions with no row: ['beat']"))
	})

	ginkgo.It("accepts a covered heartbeat row", func() {
		gomega.Expect(fleetboard.CoverageErrors(
			[]string{"a", "beat"}, set("a"), nil, set("beat"),
		)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("TreeErrors", func() {
	ginkgo.It("passes a tree carrying every row once", func() {
		gomega.Expect(fleetboard.TreeErrors([]string{"a", "b"}, []string{"a", "b"})).To(gomega.BeEmpty())
	})

	ginkgo.It("fails a row drawn twice", func() {
		errs := fleetboard.TreeErrors([]string{"a", "a"}, []string{"a"})
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("a session appears more than once in the tree"))
	})

	ginkgo.It("fails a built row that never reaches the paper", func() {
		errs := fleetboard.TreeErrors([]string{"a"}, []string{"a", "b"})
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("session rows missing from the tree: ['b']"))
	})

	ginkgo.It("fails a drawn row with no session behind it", func() {
		errs := fleetboard.TreeErrors([]string{"a", "ghost"}, []string{"a"})
		gomega.Expect(joined(errs)).To(gomega.ContainSubstring("tree rows with no session row behind them: ['ghost']"))
	})
})
