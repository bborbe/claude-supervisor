// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"io"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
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
		runner = &Runner{Config: Config{StateDir: stateDir}, Err: io.Discard}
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

	ginkgo.Describe("writing it", func() {
		var instant time.Time

		ginkgo.BeforeEach(func() {
			instant = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
			runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
				return libtime.DateTime(instant)
			})
		})

		ginkgo.It("writes .stopped and .reset under the prefixed slug and returns it", func() {
			slugReturned, err := runner.WriteStanddownMarker(ginkgo.GinkgoT().Context(), "My Subject", "goal")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(slugReturned).To(gomega.Equal("goal--my-subject"))

			stopped, err := os.ReadFile(filepath.Join(stateDir, "goal--my-subject.stopped"))
			gomega.Expect(err).To(gomega.BeNil())
			// `%Y-%m-%dT%H:%M:%S%z` — local time, offset without a colon.
			gomega.Expect(string(stopped)).To(gomega.Equal(
				instant.In(time.Local).Format("2006-01-02T15:04:05-0700") + "\n"))

			reset, err := os.ReadFile(filepath.Join(stateDir, "goal--my-subject.reset"))
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(string(reset)).To(gomega.Equal("1796925600\n"))
		})

		ginkgo.It("makes the subject read as stopped", func() {
			_, err := runner.WriteStanddownMarker(ginkgo.GinkgoT().Context(), "My Subject", "goal")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(runner.IsSubjectStopped("My Subject", "goal")).To(gomega.BeTrue())
		})

		// A legacy `.stopped` is RENAMED, never removed: deleting it would
		// destroy a stand-down still in force, and the subject would then read
		// as clear.
		ginkgo.It("migrates a legacy .stopped by renaming it", func() {
			legacy := filepath.Join(stateDir, "my-subject.stopped")
			gomega.Expect(os.WriteFile(legacy, []byte("old\n"), 0o644)).To(gomega.Succeed())

			_, err := runner.WriteStanddownMarker(ginkgo.GinkgoT().Context(), "My Subject", "goal")
			gomega.Expect(err).To(gomega.BeNil())

			gomega.Expect(legacy).NotTo(gomega.BeAnExistingFile())
			gomega.Expect(filepath.Join(stateDir, "goal--my-subject.stopped")).To(gomega.BeAnExistingFile())
			gomega.Expect(runner.IsSubjectStopped("My Subject", "goal")).To(gomega.BeTrue())
		})

		ginkgo.It("retires the legacy cadence, arms and reset records", func() {
			for _, ext := range []string{"cadence", "arms", "reset"} {
				gomega.Expect(os.WriteFile(
					filepath.Join(stateDir, "my-subject."+ext), []byte("old\n"), 0o644)).To(gomega.Succeed())
			}

			_, err := runner.WriteStanddownMarker(ginkgo.GinkgoT().Context(), "My Subject", "goal")
			gomega.Expect(err).To(gomega.BeNil())

			for _, ext := range []string{"cadence", "arms"} {
				gomega.Expect(filepath.Join(stateDir, "my-subject."+ext)).NotTo(gomega.BeAnExistingFile())
			}
			// The prefixed .reset is the one the write just produced.
			gomega.Expect(filepath.Join(stateDir, "goal--my-subject.reset")).To(gomega.BeAnExistingFile())
		})
	})
})
