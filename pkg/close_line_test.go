// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Expected shapes ported from scripts/tests/test_close_line.py.
var _ = ginkgo.Describe("close-line", func() {
	const (
		sid  = "5384b63b-07b5-45d7-ad60-d78d0e4d3b87"
		task = "A Reap Notice Goes Stale Between Emission and Read"
		root = "/opt/plugin"
	)
	now := time.Date(2026, 10, 7, 9, 30, 0, 0, time.UTC)

	ginkgo.It("renders a runnable line with stamp + full-id re-check + action", func() {
		line, runnable := RenderCloseLine(task, sid, CloseLineLivenessLive, "", now, root)
		gomega.Expect(runnable).To(gomega.BeTrue())
		gomega.Expect(line).To(gomega.ContainSubstring("✅ DONE — CLOSE:"))
		gomega.Expect(line).To(gomega.ContainSubstring("[" + sid[:8] + "]"))
		gomega.Expect(line).To(gomega.ContainSubstring("— verified 2026-10-07T09:30:00Z"))
		gomega.Expect(line).To(gomega.ContainSubstring("· re-check: "))
		gomega.Expect(line).To(gomega.ContainSubstring(closeLineAction))
		gomega.Expect(line).To(gomega.ContainSubstring("--check " + sid))
		gomega.Expect(line).To(gomega.ContainSubstring(root + "/scripts/session-liveness.py"))
	})

	ginkgo.It("treats parked liveness as runnable", func() {
		_, runnable := RenderCloseLine(task, sid, CloseLineLivenessParked, "", now, root)
		gomega.Expect(runnable).To(gomega.BeTrue())
	})

	ginkgo.It("renders the candidate for absent/unknown with no command", func() {
		for _, liveness := range []string{CloseLineLivenessAbsent, CloseLineLivenessUnknown} {
			line, runnable := RenderCloseLine(task, sid, liveness, "", now, root)
			gomega.Expect(runnable).To(gomega.BeFalse())
			gomega.Expect(line).To(gomega.ContainSubstring("🔧 CLOSE-ME CANDIDATE:"))
			gomega.Expect(line).ToNot(gomega.ContainSubstring("re-check"))
			gomega.Expect(line).ToNot(gomega.ContainSubstring(closeLineAction))
		}
	})

	ginkgo.It("suppresses the runnable line on a closed/parked closer, own wording", func() {
		line, runnable := RenderCloseLine(task, sid, CloseLineLivenessLive, CloseLineCloserClosed, now, root)
		gomega.Expect(runnable).To(gomega.BeFalse())
		gomega.Expect(line).To(gomega.ContainSubstring(closeLineClosedSuffix))
		gomega.Expect(line).ToNot(gomega.ContainSubstring(closeLineCandidateSuffix))

		line, runnable = RenderCloseLine(task, sid, CloseLineLivenessLive, CloseLineCloserParked, now, root)
		gomega.Expect(runnable).To(gomega.BeFalse())
		gomega.Expect(line).To(gomega.ContainSubstring(closeLineParkedSuffix))
		gomega.Expect(line).ToNot(gomega.ContainSubstring(closeLineClosedSuffix))
	})

	ginkgo.It("lets an open/unreadable closer leave the liveness verdict deciding", func() {
		for _, closer := range []string{CloseLineCloserOpen, CloseLineCloserUnreadable} {
			_, runnable := RenderCloseLine(task, sid, CloseLineLivenessLive, closer, now, root)
			gomega.Expect(runnable).To(gomega.BeTrue())
		}
	})

	ginkgo.It("drives the exit code from the render", func() {
		run := func(args ...string) int {
			var out, errOut bytes.Buffer
			return RunCloseLine(args, &out, &errOut)
		}
		base := []string{"--task", task, "--session", sid}
		gomega.Expect(run(append(base, "--liveness", "live")...)).To(gomega.Equal(0))
		gomega.Expect(run(append(base, "--liveness", "parked")...)).To(gomega.Equal(0))
		gomega.Expect(run(append(base, "--liveness", "absent")...)).To(gomega.Equal(1))
		gomega.Expect(run(append(base, "--liveness", "unknown")...)).To(gomega.Equal(1))
		gomega.Expect(run(append(base, "--liveness", "live", "--closer", "closed")...)).To(gomega.Equal(1))
		gomega.Expect(run(append(base, "--liveness", "live", "--closer", "open")...)).To(gomega.Equal(0))
		gomega.Expect(run(append(base, "--liveness", "live", "--now", "yesterday")...)).To(gomega.Equal(2))
	})

	ginkgo.It("stamps the emission moment, UTC and Z-suffixed", func() {
		gomega.Expect(CloseLineStamp(now)).To(gomega.Equal("2026-10-07T09:30:00Z"))
		line, _ := RenderCloseLine(task, sid, CloseLineLivenessLive, "", now, root)
		gomega.Expect(strings.Contains(line, "verified 2026-10-07T09:30:00Z")).To(gomega.BeTrue())
	})
})
