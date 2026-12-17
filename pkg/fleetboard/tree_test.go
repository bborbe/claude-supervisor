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

func age(v float64) *float64 { return &v }

func row(sid, label, parent string, role fleetboard.Role, a *float64) fleetboard.Row {
	return fleetboard.Row{
		SessionID: sid,
		Label:     label,
		Role:      role,
		Parent:    parent,
		Age:       a,
		Cells:     []string{label, "", "", "", ""},
	}
}

var _ = ginkgo.Describe("BuildTree", func() {
	ginkgo.It("draws the root flush, its children branching and a grandchild carrying the bar", func() {
		rows := []fleetboard.Row{
			row("root", "Fleet", "", fleetboard.RoleManager, age(1)),
			row("a", "A", "root", fleetboard.RoleWorker, age(4)), // more inactive than B, so first
			row("a1", "A1", "a", fleetboard.RoleWorker, age(3)),
			row("b", "B", "root", fleetboard.RoleWorker, age(2)),
		}
		g := &fleetboard.Grouping{Root: "root"}

		render, ordered, sids := fleetboard.BuildTree(rows, g)

		gomega.Expect(render).To(gomega.HaveLen(4))
		gomega.Expect(render[0][0]).To(gomega.Equal("Fleet"))
		gomega.Expect(render[1][0]).To(gomega.Equal("├ A"))
		gomega.Expect(render[2][0]).To(gomega.Equal("│   └ A1"))
		gomega.Expect(render[3][0]).To(gomega.Equal("└ B"))
		gomega.Expect(ordered).To(gomega.Equal([]string{"root", "a", "a1", "b"}))
		gomega.Expect(sids).To(gomega.HaveLen(4))
		for _, sid := range sids {
			gomega.Expect(sid).NotTo(gomega.BeNil())
		}
	})

	ginkgo.It("carries every session row exactly once", func() {
		rows := []fleetboard.Row{
			row("root", "Fleet", "", fleetboard.RoleManager, age(1)),
			row("a", "A", "root", fleetboard.RoleWorker, age(2)),
			row("a1", "A1", "a", fleetboard.RoleWorker, age(3)),
		}
		_, ordered, _ := fleetboard.BuildTree(rows, &fleetboard.Grouping{Root: "root"})

		seen := map[string]int{}
		for _, sid := range ordered {
			seen[sid]++
		}
		gomega.Expect(seen).To(gomega.HaveLen(3))
		for sid, n := range seen {
			gomega.Expect(n).To(gomega.Equal(1), "session %s", sid)
		}
	})

	ginkgo.It("adds the Unmanaged header as a group row, not a session", func() {
		rows := []fleetboard.Row{
			row("u1", "U1", fleetboard.ParentUnmanaged, fleetboard.RoleWorker, age(2)),
			row("u2", "U2", fleetboard.ParentUnmanaged, fleetboard.RoleWorker, age(1)),
		}

		render, ordered, sids := fleetboard.BuildTree(rows, nil)

		gomega.Expect(render[0][0]).To(gomega.Equal("Unmanaged"))
		gomega.Expect(render[1][0]).To(gomega.Equal("├ U1"))
		gomega.Expect(render[2][0]).To(gomega.Equal("└ U2"))
		gomega.Expect(ordered).To(gomega.Equal([]string{"u1", "u2"}))
		gomega.Expect(sids[0]).To(gomega.BeNil(), "the header has no session id")
		gomega.Expect(*sids[1]).To(gomega.Equal("u1"))
	})

	ginkgo.It("draws top-level rows flush when there is no live root", func() {
		rows := []fleetboard.Row{
			row("t1", "T1", "", fleetboard.RoleWorker, age(2)),
			row("t2", "T2", "", fleetboard.RoleWorker, age(1)),
		}

		render, _, _ := fleetboard.BuildTree(rows, nil)

		gomega.Expect(render[0][0]).To(gomega.Equal("T1"))
		gomega.Expect(render[1][0]).To(gomega.Equal("T2"))
	})

	ginkgo.It("leads a sibling group with its manager regardless of age", func() {
		rows := []fleetboard.Row{
			row("root", "Fleet", "", fleetboard.RoleManager, age(1)),
			row("w", "Worker", "root", fleetboard.RoleWorker, age(100)),
			row("m", "Manager", "root", fleetboard.RoleManager, age(2)),
		}
		_, ordered, _ := fleetboard.BuildTree(rows, &fleetboard.Grouping{Root: "root"})

		gomega.Expect(ordered).To(gomega.Equal([]string{"root", "m", "w"}))
	})

	ginkgo.It("orders siblings longest-inactive first", func() {
		rows := []fleetboard.Row{
			row("root", "Fleet", "", fleetboard.RoleManager, age(1)),
			row("young", "Young", "root", fleetboard.RoleWorker, age(10)),
			row("old", "Old", "root", fleetboard.RoleWorker, age(100)),
		}
		_, ordered, _ := fleetboard.BuildTree(rows, &fleetboard.Grouping{Root: "root"})

		gomega.Expect(ordered).To(gomega.Equal([]string{"root", "old", "young"}))
	})

	ginkgo.It("puts a missing age last and an infinite age first", func() {
		inf := age(math.Inf(1))

		rows := []fleetboard.Row{
			row("root", "Fleet", "", fleetboard.RoleManager, age(1)),
			row("missing", "Missing", "root", fleetboard.RoleWorker, nil),
			row("never", "Never", "root", fleetboard.RoleWorker, inf),
			row("recent", "Recent", "root", fleetboard.RoleWorker, age(5)),
		}
		_, ordered, _ := fleetboard.BuildTree(rows, &fleetboard.Grouping{Root: "root"})

		gomega.Expect(ordered).To(gomega.Equal([]string{"root", "never", "recent", "missing"}))
	})
})
