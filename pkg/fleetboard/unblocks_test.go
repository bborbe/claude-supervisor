// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"context"
	"math"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("UnblocksFor", func() {
	var (
		ctx  context.Context
		now  time.Time
		sid  string
		none map[string]bool
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		sid = "s1"
		none = map[string]bool{}
	})

	nudging := func() *fleetboard.TaskMeta {
		return &fleetboard.TaskMeta{Status: "in_progress", Phase: "execution", OpenBoxes: 2}
	}

	ginkgo.It("returns operator-keystroke when the session is in the panel set", func() {
		got := fleetboard.UnblocksFor(ctx, sid, age(9999), nudging(),
			map[string]bool{sid: true}, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksOperator))
	})

	ginkgo.It("returns reap/close for a completed task, outranking a nudge", func() {
		meta := &fleetboard.TaskMeta{Status: "completed", Phase: "execution", OpenBoxes: 1}
		got := fleetboard.UnblocksFor(ctx, sid, age(9999), meta, none, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksReap))
	})

	ginkgo.It("returns nudge for an inactive execution row holding an open box", func() {
		got := fleetboard.UnblocksFor(ctx, sid, age(1800), nudging(), none, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksNudge))
	})

	ginkgo.It("treats an infinite age as past the threshold", func() {
		got := fleetboard.UnblocksFor(ctx, sid, age(math.Inf(1)), nudging(), none, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksNudge))
	})

	ginkgo.It("never nudges a session that declared a wait", func() {
		got := fleetboard.UnblocksFor(ctx, sid, age(9999), nudging(),
			none, map[string]bool{sid: true}, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksWorking))
	})

	ginkgo.It("never nudges a row whose task is deferred into the future", func() {
		meta := nudging()
		meta.DeferDate = "2026-12-20"
		got := fleetboard.UnblocksFor(ctx, sid, age(9999), meta, none, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksWorking))
	})

	ginkgo.It("nudges again once the defer date has passed", func() {
		meta := nudging()
		meta.DeferDate = "2026-12-01"
		got := fleetboard.UnblocksFor(ctx, sid, age(9999), meta, none, none, now)
		gomega.Expect(got).To(gomega.Equal(fleetboard.UnblocksNudge))
	})

	ginkgo.It("returns working below the threshold, without a task, or outside execution", func() {
		gomega.Expect(fleetboard.UnblocksFor(ctx, sid, age(60), nudging(), none, none, now)).
			To(gomega.Equal(fleetboard.UnblocksWorking), "young transcript")
		gomega.Expect(fleetboard.UnblocksFor(ctx, sid, age(9999), nil, none, none, now)).
			To(gomega.Equal(fleetboard.UnblocksWorking), "no task")
		planning := &fleetboard.TaskMeta{Status: "in_progress", Phase: "planning", OpenBoxes: 2}
		gomega.Expect(fleetboard.UnblocksFor(ctx, sid, age(9999), planning, none, none, now)).
			To(gomega.Equal(fleetboard.UnblocksWorking), "not in execution")
		noBox := &fleetboard.TaskMeta{Status: "in_progress", Phase: "execution", OpenBoxes: 0}
		gomega.Expect(fleetboard.UnblocksFor(ctx, sid, age(9999), noBox, none, none, now)).
			To(gomega.Equal(fleetboard.UnblocksWorking), "no open box")
	})
})
