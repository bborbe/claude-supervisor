// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the stand-down marker", func() {
	var (
		stateDir string
		runner   *Runner
	)

	ginkgo.BeforeEach(func() {
		stateDir = ginkgo.GinkgoT().TempDir()
		runner = &Runner{Config: Config{StateDir: stateDir}}
	})

	ginkgo.It("reports not stopped when no record exists", func() {
		gomega.Expect(runner.StoppedMarker("My Subject", "goal")).To(gomega.BeEmpty())
		gomega.Expect(runner.IsSubjectStopped("My Subject", "goal")).To(gomega.BeFalse())
	})

	ginkgo.It("reports stopped when the branch-prefixed record exists", func() {
		path := filepath.Join(stateDir, "goal--my-subject.stopped")
		gomega.Expect(os.WriteFile(path, []byte("2026-12-10T18:00:00+0100\n"), 0o644)).To(gomega.Succeed())

		gomega.Expect(runner.StoppedMarker("My Subject", "goal")).To(gomega.Equal(path))
		gomega.Expect(runner.IsSubjectStopped("My Subject", "goal")).To(gomega.BeTrue())
	})

	// A pre-split record carries no branch prefix. It still counts, and the
	// RESOLVED path is returned — a caller that re-composed `<branch>--<slug>`
	// would report a file that does not exist and read a standing stop as clear.
	ginkgo.It("reports stopped when only the legacy unprefixed record exists", func() {
		legacy := filepath.Join(stateDir, "my-subject.stopped")
		gomega.Expect(os.WriteFile(legacy, []byte("2026-10-20T09:00:00+0200\n"), 0o644)).To(gomega.Succeed())

		gomega.Expect(runner.StoppedMarker("My Subject", "goal")).To(gomega.Equal(legacy))
		gomega.Expect(runner.IsSubjectStopped("My Subject", "goal")).To(gomega.BeTrue())
	})

	// The branch is part of the path, so one branch's stop never stands down
	// the same subject name under another tier.
	ginkgo.It("does not leak a stop across branches", func() {
		path := filepath.Join(stateDir, "goal--my-subject.stopped")
		gomega.Expect(os.WriteFile(path, []byte("x\n"), 0o644)).To(gomega.Succeed())

		gomega.Expect(runner.IsSubjectStopped("My Subject", "topic")).To(gomega.BeFalse())
	})
})
