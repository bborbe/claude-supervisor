// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"io"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("detectBranch and recordBranches", func() {
	var (
		state  string
		runner *Runner
	)

	ginkgo.BeforeEach(func() {
		state = ginkgo.GinkgoT().TempDir()
		runner = &Runner{Out: io.Discard, Err: io.Discard, Config: Config{StateDir: state}}
	})

	ginkgo.It("selects a branch from a cadence record", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "topic--probe.cadence"), []byte("900"), 0o600)).
			To(gomega.Succeed())

		gomega.Expect(runner.detectBranch("Probe", ginkgo.GinkgoT().TempDir())).To(gomega.Equal("topic"))
	})

	ginkgo.It("does not select a branch from a marker-only record", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "topic--probe.stopped"), []byte(""), 0o600)).
			To(gomega.Succeed())

		gomega.Expect(runner.detectBranch("Probe", ginkgo.GinkgoT().TempDir())).To(gomega.Equal("goal"))
	})

	ginkgo.It("does not count a branch holding only a .stopped marker as a record", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe.stopped"), []byte(""), 0o600)).
			To(gomega.Succeed())

		gomega.Expect(runner.recordBranches("Probe")).To(gomega.BeEmpty())
	})

	ginkgo.It("counts a branch holding a cadence record", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe.cadence"), []byte("900"), 0o600)).
			To(gomega.Succeed())

		gomega.Expect(runner.recordBranches("Probe")).To(gomega.Equal([]string{"goal"}))
	})
})
