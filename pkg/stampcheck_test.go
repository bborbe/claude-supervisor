// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// stampCheckSuite pins the classification branches the Python suite covered one
// test at a time, so the single end-to-end fixture run is not the only evidence
// that a branch still behaves. Each case is a real file on disk read through the
// same classifier the command uses.
var _ = ginkgo.Describe("stamp-check classification", func() {
	writeTasks := func(files map[string]string) string {
		dir := ginkgo.GinkgoT().TempDir()
		for name, body := range files {
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, name+".md"), []byte(body), 0o600,
			)).To(gomega.Succeed())
		}
		return dir
	}

	page := func(stamp, status, extra string) string {
		body := "---\n"
		if stamp != "" {
			body += "claude_session_id: " + stamp + "\n"
		}
		if status != "" {
			body += "status: " + status + "\n"
		}
		body += extra
		return body + "---\n\n# Task\n"
	}

	ginkgo.It("treats an empty stamp as no stamp", func() {
		dir := writeTasks(map[string]string{"A": page("", "in_progress", "")})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Unstamped).To(gomega.Equal(1))
		gomega.Expect(document.Stamps).To(gomega.Equal(0))
	})

	ginkgo.It("does not read a stamp declared in the body", func() {
		dir := writeTasks(map[string]string{
			"A": "---\nstatus: in_progress\n---\n\nclaude_session_id: abcdef12\n",
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Stamps).To(gomega.Equal(0))
		gomega.Expect(document.Unstamped).To(gomega.Equal(1))
	})

	ginkgo.It("reads a quoted stamp", func() {
		dir := writeTasks(map[string]string{
			"A": page(`"abcdef12-0000-4000-8000-000000000001"`, "in_progress", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Unstamped).To(gomega.Equal(0))
	})

	ginkgo.It("counts a single-file stamp without listing it", func() {
		dir := writeTasks(map[string]string{
			"A": page("abcdef12", "in_progress", ""),
			"B": page("", "in_progress", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Files).To(gomega.Equal(2))
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.BeEmpty())
	})

	ginkgo.It("defaults a missing status to open, so two open tasks are a violation", func() {
		dir := writeTasks(map[string]string{
			"A": page("abcdef12", "", ""),
			"B": page("abcdef12", "", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Violations).To(gomega.HaveLen(1))
		gomega.Expect(document.Violations[0].Open).To(gomega.ConsistOf("A", "B"))
	})

	ginkgo.It("permits history behind one open task", func() {
		dir := writeTasks(map[string]string{
			"A": page("abcdef12", "in_progress", ""),
			"B": page("abcdef12", "completed", ""),
			"C": page("abcdef12", "completed", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.ConsistOf("A"))
	})

	ginkgo.It("permits a stamp whose only files are terminal", func() {
		dir := writeTasks(map[string]string{
			"A": page("abcdef12", "completed", ""),
			"B": page("abcdef12", "aborted", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.BeEmpty())
	})

	ginkgo.It("flags an open task worked by someone else as a suspect", func() {
		dir := writeTasks(map[string]string{
			"A": page("abcdef12", "in_progress",
				"metrics_sessions:\n    - session_id: ffffffff-0000-4000-8000-000000000002\n"),
			"B": page("abcdef12", "completed", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.HaveLen(1))
		gomega.Expect(document.Suspects[0].WorkedBy).To(
			gomega.ConsistOf("ffffffff-0000-4000-8000-000000000002"))
	})

	ginkgo.It("does not suspect an open task worked by its own stamp", func() {
		const own = "abcdef12-0000-4000-8000-000000000001"
		dir := writeTasks(map[string]string{
			"A": page(own, "in_progress",
				"metrics_sessions:\n    - session_id: "+own+"\n"),
			"B": page(own, "completed", ""),
		})
		document := StampCheckClassify(dir)
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
	})

	ginkgo.DescribeTable("the exit code",
		func(files map[string]string, expected int) {
			var out, errOut bytes.Buffer
			code := RunStampCheck(writeTasks(files), true, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(expected))
		},
		ginkgo.Entry("clean exits 0",
			map[string]string{"A": page("abcdef12", "in_progress", "")}, 0),
		ginkgo.Entry("a violation exits 1",
			map[string]string{
				"A": page("abcdef12", "in_progress", ""),
				"B": page("abcdef12", "in_progress", ""),
			}, 1),
	)

	ginkgo.DescribeTable("a directory that cannot be reported clean",
		func(dir func() string, expected int) {
			var out, errOut bytes.Buffer
			code := RunStampCheck(dir(), true, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(expected))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("refusing to report it clean"))
		},
		ginkgo.Entry("a missing directory exits 2", func() string {
			return filepath.Join(ginkgo.GinkgoT().TempDir(), "absent")
		}, 2),
		ginkgo.Entry("an empty directory exits 2", func() string {
			return ginkgo.GinkgoT().TempDir()
		}, 2),
	)
})
