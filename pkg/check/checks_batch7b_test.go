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
})
