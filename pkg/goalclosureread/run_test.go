// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalclosureread_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

func TestGoalClosureRead(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "goal-closure-read suite")
}

// These cover the argument surface, which the parity fixture cannot see: it always
// passes a well-formed `--kind goal <page>`.
var _ = ginkgo.Describe("goal-closure-read argument handling", func() {
	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := goalclosureread.Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("refuses no arguments", func() {
		exit, stdout, stderr := run()
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("usage: goal-closure-read"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses --kind with no value", func() {
		exit, _, stderr := run("--kind")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--kind needs a value"))
	})

	ginkgo.It("refuses an unknown kind", func() {
		exit, _, stderr := run("--kind", "nope", "x.md")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("usage: goal-closure-read"))
	})

	ginkgo.It("refuses two positional pages", func() {
		exit, _, _ := run("--kind", "goal", "a.md", "b.md")
		gomega.Expect(exit).To(gomega.Equal(2))
	})

	ginkgo.It("reports an unreadable page with exit 2", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "nope.md")
		exit, stdout, stderr := run("--kind", "goal", missing)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot read " + missing))
		gomega.Expect(stderr).To(gomega.ContainSubstring("[Errno 2]"))
	})

	ginkgo.It("accepts the --kind=value form", func() {
		page := filepath.Join(ginkgo.GinkgoT().TempDir(), "page.md")
		gomega.Expect(os.WriteFile(page, []byte(
			"---\nstatus: in_progress\ncreated: \"2026-12-01\"\n---\n\n"+
				"# Success Criteria\n\n- [x] **SC1** one\n\n# Definition of Done\n\n- [x] done\n"), 0o600)).To(gomega.Succeed())
		exit, stdout, _ := run("--kind=goal", page)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("VERDICT: CLOSE (basis: boxes)"))
	})
})
