// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeline_test

import (
	"bytes"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closeline"
)

// Expected shapes ported from scripts/tests/test_close_line.py.
var _ = ginkgo.Describe("close-line", func() {
	const (
		sid  = "5384b63b-07b5-45d7-ad60-d78d0e4d3b87"
		task = "A Reap Notice Goes Stale Between Emission and Read"
	)
	now := time.Date(2026, 10, 7, 9, 30, 0, 0, time.UTC)

	ginkgo.It("renders a runnable line with stamp + full-id re-check + action", func() {
		line, runnable := closeline.Render(task, sid, closeline.LivenessLive, "", now)
		gomega.Expect(runnable).To(gomega.BeTrue())
		gomega.Expect(line).To(gomega.ContainSubstring("✅ DONE — CLOSE:"))
		gomega.Expect(line).To(gomega.ContainSubstring("[" + sid[:8] + "]"))
		gomega.Expect(line).To(gomega.ContainSubstring("— verified 2026-10-07T09:30:00Z"))
		gomega.Expect(line).To(gomega.ContainSubstring("· re-check: "))
		gomega.Expect(line).To(gomega.ContainSubstring(
			"run /vault-cli:sync-progress + /vault-cli:session-close"))
		gomega.Expect(line).To(gomega.ContainSubstring(
			"re-check: claude-wrapper liveness-oracle --check " + sid))
		gomega.Expect(line).ToNot(gomega.ContainSubstring("python3"))
		gomega.Expect(line).ToNot(gomega.ContainSubstring("liveness-oracle.py"))
	})

	ginkgo.It("treats parked liveness as runnable", func() {
		_, runnable := closeline.Render(task, sid, closeline.LivenessParked, "", now)
		gomega.Expect(runnable).To(gomega.BeTrue())
	})

	ginkgo.It("renders the candidate for absent/unknown with no command", func() {
		for _, liveness := range []string{closeline.LivenessAbsent, closeline.LivenessUnknown} {
			line, runnable := closeline.Render(task, sid, liveness, "", now)
			gomega.Expect(runnable).To(gomega.BeFalse())
			gomega.Expect(line).To(gomega.ContainSubstring("🔧 CLOSE-ME CANDIDATE:"))
			gomega.Expect(line).ToNot(gomega.ContainSubstring("re-check"))
		}
	})

	ginkgo.It("suppresses the runnable line on a closed/parked closer, own wording", func() {
		line, runnable := closeline.Render(task, sid, closeline.LivenessLive, closeline.CloserClosed, now)
		gomega.Expect(runnable).To(gomega.BeFalse())
		gomega.Expect(line).To(gomega.ContainSubstring(
			"session already closed clean — the close it asks for has run"))
		gomega.Expect(line).ToNot(gomega.ContainSubstring("terminal, liveness UNVERIFIED"))

		line, runnable = closeline.Render(task, sid, closeline.LivenessLive, closeline.CloserParked, now)
		gomega.Expect(runnable).To(gomega.BeFalse())
		gomega.Expect(line).To(gomega.ContainSubstring(
			"session parked on the operator's own decision — its gate is already in their queue"))
	})

	ginkgo.It("lets an open/unreadable closer leave the liveness verdict deciding", func() {
		for _, closer := range []string{closeline.CloserOpen, closeline.CloserUnreadable} {
			_, runnable := closeline.Render(task, sid, closeline.LivenessLive, closer, now)
			gomega.Expect(runnable).To(gomega.BeTrue())
		}
	})

	ginkgo.It("drives the exit code from the render", func() {
		run := func(args ...string) int {
			var out, errOut bytes.Buffer
			return closeline.Run(args, &out, &errOut)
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
		gomega.Expect(closeline.Stamp(now)).To(gomega.Equal("2026-10-07T09:30:00Z"))
		line, _ := closeline.Render(task, sid, closeline.LivenessLive, "", now)
		gomega.Expect(strings.Contains(line, "verified 2026-10-07T09:30:00Z")).To(gomega.BeTrue())
	})
})
