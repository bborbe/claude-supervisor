// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The merged key: `check drive-audit-budget` asserts the leg's prose, and `--value` computes
// the bound's verdict. These pin the tool mode's contract -- identical arguments, stdout and
// exit codes to the deleted `scripts/drive-audit-budget.py`.
var _ = ginkgo.Describe("drive-audit-budget --value", func() {
	value := func(args ...string) (string, string, int) {
		return runCheck6bArgs(runDriveAuditBudget, "", append([]string{"--value"}, args...))
	}

	ginkgo.It("continues while the leg is inside its bound", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z", "--now", "2026-12-10T10:05:00Z")
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("CONTINUE elapsed=300s remaining=600s audited=0/?\n"))
	})

	ginkgo.It("reports progress against a supplied total", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z", "--audited", "4", "--total", "9")
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("CONTINUE elapsed=300s remaining=600s audited=4/9\n"))
	})

	ginkgo.It("stops loudly at the bound and counts what it left", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:20:00Z", "--audited", "4", "--total", "9")
		gomega.Expect(code).To(gomega.Equal(3), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"TERMINAL: drive audit budget exhausted -- elapsed 1200s >= budget 900s; " +
				"audited 4/9 rows, 5 left unaudited -- reported as a failure, never a hold\n"))
	})

	ginkgo.It("refuses a missing --started-at rather than guessing a bound", func() {
		_, stderr, code := value()
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required: --started-at"))
	})

	ginkgo.It("refuses a stamp in the future, because an unreadable elapsed is not a verdict", func() {
		_, stderr, code := value("--started-at", "2026-12-10T12:00:00Z", "--now", "2026-12-10T10:00:00Z")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("is 7200s in the future"))
	})

	ginkgo.It("refuses a non-positive budget rather than reading it as unbounded", func() {
		_, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z", "--budget-seconds", "0")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--budget-seconds must be positive: 0"))
	})

	ginkgo.It("refuses a negative count rather than defaulting it", func() {
		_, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z", "--audited", "-1")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--audited is negative: -1"))
	})

	// The boundary is the whole contract: 899 is inside the bound, 900 and 901 are past it.
	// A port that read `>` instead of `>=` would let one more dispatch run at exactly the
	// bound, which is the off-by-one the deleted Python's suite pinned.
	ginkgo.It("continues at 899s, one second inside the bound", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:14:59Z")
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("CONTINUE elapsed=899s remaining=1s audited=0/?\n"))
	})

	ginkgo.It("stops at exactly 900s, the bound itself", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:15:00Z")
		gomega.Expect(code).To(gomega.Equal(3), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"TERMINAL: drive audit budget exhausted -- elapsed 900s >= budget 900s; " +
				"audited 0/? rows, 0 left unaudited -- reported as a failure, never a hold\n"))
	})

	ginkgo.It("stops at 901s, one second past the bound", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:15:01Z")
		gomega.Expect(code).To(gomega.Equal(3), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("elapsed 901s >= budget 900s"))
	})

	// The default is a value, not an absence: omitting --budget-seconds must behave exactly
	// as passing 900 does, so a port that defaulted to "no bound" cannot pass this.
	ginkgo.It("defaults the bound to 900s rather than to no bound", func() {
		implicit, _, implicitCode := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z")
		explicit, _, explicitCode := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z", "--budget-seconds", "900")
		gomega.Expect(implicitCode).To(gomega.Equal(explicitCode))
		gomega.Expect(implicit).To(gomega.Equal(explicit))
	})

	// A refused read is not a verdict, so it must print no verdict: a REFUSED that also
	// wrote a CONTINUE line would be read as a bound by every caller that parses stdout.
	ginkgo.It("writes no verdict to stdout when it refuses", func() {
		for _, args := range [][]string{
			{},
			{"--started-at", "not-a-stamp"},
			{"--started-at", "2026-12-10T10:00:00Z", "--audited", "-1"},
			{"--started-at", "2026-12-10T10:00:00Z", "--budget-seconds", "0"},
			{"--started-at", "2026-12-10T12:00:00Z", "--now", "2026-12-10T10:00:00Z"},
			{"--started-at", "2026-12-10T10:00:00Z", "--nonsense", "1"},
		} {
			stdout, stderr, code := value(args...)
			gomega.Expect(code).To(gomega.Equal(2), "args %v", args)
			gomega.Expect(stdout).To(gomega.BeEmpty(), "args %v", args)
			gomega.Expect(stderr).To(gomega.ContainSubstring("REFUSED"), "args %v", args)
		}
	})

	// A start less than one second ahead is still in the future: the Python compared
	// the float, so truncating to an integer first turns REFUSED into CONTINUE.
	ginkgo.It("refuses a start less than one second in the future", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T09:59:59.500Z")
		gomega.Expect(code).To(gomega.Equal(2), stderr)
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("in the future"))
	})

	ginkgo.It("refuses a non-integer count rather than defaulting it", func() {
		stdout, stderr, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:05:00Z", "--audited", "three")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("is not an integer"))
	})

	ginkgo.It("reads an offset stamp and a naive stamp the way the Python did", func() {
		offsetOut, _, offsetCode := value("--started-at", "2026-12-10T11:00:00+01:00",
			"--now", "2026-12-10T10:10:00Z")
		gomega.Expect(offsetCode).To(gomega.Equal(0))
		gomega.Expect(offsetOut).To(gomega.Equal("CONTINUE elapsed=600s remaining=300s audited=0/?\n"))

		// A naive stamp is read as local time: both stamps naive, so the difference is
		// 300s in every host zone.
		naiveOut, naiveErr, naiveCode := value("--started-at", "2026-12-10T10:00:00",
			"--now", "2026-12-10T10:05:00")
		gomega.Expect(naiveCode).To(gomega.Equal(0), naiveErr)
		gomega.Expect(naiveOut).To(gomega.Equal("CONTINUE elapsed=300s remaining=600s audited=0/?\n"))
	})

	ginkgo.It("moves the boundary with a custom budget", func() {
		_, _, atBound := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:01:00Z", "--budget-seconds", "60")
		gomega.Expect(atBound).To(gomega.Equal(3))
		_, _, under := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:00:59Z", "--budget-seconds", "60")
		gomega.Expect(under).To(gomega.Equal(0))
	})

	ginkgo.It("never reports a negative remainder", func() {
		stdout, _, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:20:00Z", "--audited", "9", "--total", "4")
		gomega.Expect(code).To(gomega.Equal(3))
		gomega.Expect(stdout).To(gomega.ContainSubstring("0 left unaudited"))
	})

	ginkgo.It("prints the TERMINAL verdict on exactly one line", func() {
		stdout, _, code := value("--started-at", "2026-12-10T10:00:00Z",
			"--now", "2026-12-10T10:20:00Z")
		gomega.Expect(code).To(gomega.Equal(3))
		gomega.Expect(len(stdout) > 0 && stdout[len(stdout)-1] == '\n').To(gomega.BeTrue())
		gomega.Expect(stdout[:len(stdout)-1]).NotTo(gomega.ContainSubstring("\n"))
	})
})

// The tool mode runs from the leg's own working directory -- a vault, with no go.mod above
// it. The dispatcher must not refuse it there, and must still refuse a tree-reading check.
var _ = ginkgo.Describe("rootless tool mode", func() {
	ginkgo.It("exempts only the drive-audit-budget tool mode from the repository root", func() {
		gomega.Expect(rootlessInvocation([]string{"drive-audit-budget", "--value"})).To(gomega.BeTrue())
		gomega.Expect(rootlessInvocation([]string{"drive-audit-budget",
			"--value", "--started-at", "x"})).To(gomega.BeTrue())

		// The bare assertion reads agents/goal-drive.md, so it still needs the root.
		gomega.Expect(rootlessInvocation([]string{"drive-audit-budget"})).To(gomega.BeFalse())
		gomega.Expect(rootlessInvocation([]string{"drive-audit-budget", "--started-at", "x"})).
			To(gomega.BeFalse())
		gomega.Expect(rootlessInvocation([]string{"budget", "--value"})).To(gomega.BeFalse())
		gomega.Expect(rootlessInvocation(nil)).To(gomega.BeFalse())
	})
})
