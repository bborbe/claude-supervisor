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

var _ = ginkgo.Describe("the per-invocation file memos", func() {
	var stateDir string

	ginkgo.BeforeEach(func() {
		stateDir = ginkgo.GinkgoT().TempDir()
	})

	newRunner := func() *Runner {
		return &Runner{Config: Config{StateDir: stateDir}}
	}

	ginkgo.It("reads a subject's session marker once per invocation", func() {
		marker := filepath.Join(stateDir, "goal--x.session")
		gomega.Expect(os.WriteFile(
			marker, []byte("11111111-2222-3333-4444-555555555555\n"), 0o644,
		)).To(gomega.Succeed())
		runner := newRunner()

		sid, ok := runner.readSessionMarkerMemo("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(sid).To(gomega.Equal("11111111-2222-3333-4444-555555555555"))

		// A change after the first read is not re-read by the same invocation.
		gomega.Expect(os.WriteFile(
			marker, []byte("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee\n"), 0o644,
		)).To(gomega.Succeed())
		sid, ok = runner.readSessionMarkerMemo("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(sid).To(gomega.Equal("11111111-2222-3333-4444-555555555555"))

		// A fresh invocation sees the new value.
		sid, ok = newRunner().readSessionMarkerMemo("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(sid).To(gomega.Equal("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"))
	})

	ginkgo.It("reads a subject's cadence file once per invocation", func() {
		cadence := filepath.Join(stateDir, "goal--x.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("300\n"), 0o644)).To(gomega.Succeed())
		runner := newRunner()

		interval, ok := runner.declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(300))

		gomega.Expect(os.WriteFile(cadence, []byte("600\n"), 0o644)).To(gomega.Succeed())
		interval, ok = runner.declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(300))

		interval, ok = newRunner().declaredInterval("goal--x")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(interval).To(gomega.Equal(600))
	})

	ginkgo.It("reports an unparseable sleep marker as pending but not sleeping", func() {
		gomega.Expect(os.WriteFile(
			filepath.Join(stateDir, "goal--x.sleeping"), []byte("not-a-date\n"), 0o644,
		)).To(gomega.Succeed())
		until, _, ok, present := newRunner().readSleepState("goal--x")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(present).To(gomega.BeTrue())
		gomega.Expect(until).To(gomega.Equal(0.0))

		_, _, ok, present = newRunner().readSleepState("goal--y")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(present).To(gomega.BeFalse())
	})
})
