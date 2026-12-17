// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package orphancandidates_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/orphancandidates"
)

func TestOrphanCandidates(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "orphancandidates suite")
}

var _ = ginkgo.Describe("Frontmatter and Field", func() {
	ginkgo.It("reads only the frontmatter block", func() {
		text := "---\nstatus: in_progress\n---\n\nstatus: completed\n"
		gomega.Expect(orphancandidates.Frontmatter(text)).To(gomega.Equal("status: in_progress"))
		gomega.Expect(orphancandidates.Frontmatter("# none\n")).To(gomega.BeEmpty())
		block := "defer_date: \"2026-09-19\"\nstatus: in_progress"
		gomega.Expect(orphancandidates.Field(block, "defer_date")).To(gomega.Equal("2026-09-19"))
		gomega.Expect(orphancandidates.Field(block, "missing")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ParseLiveIDs", func() {
	ginkgo.It("extracts recent ids only", func() {
		out := "32d5e57c 5m ago\ncccc3333 2h ago\ndddd4444 5h ago\nno id here\n"
		ids := orphancandidates.ParseLiveIDs(out)
		gomega.Expect(ids).To(gomega.HaveKey("32d5e57c"))
		gomega.Expect(ids).To(gomega.HaveKey("cccc3333"))
		gomega.Expect(ids).NotTo(gomega.HaveKey("dddd4444"))
	})
})

var _ = ginkgo.Describe("IsParked", func() {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	ginkgo.It("parks future and recurring, not due-today", func() {
		parked, _ := orphancandidates.IsParked(context.Background(),
			"defer_date: \"2026-12-18\"", now)
		gomega.Expect(parked).To(gomega.Equal("defer_date"))
		parked, _ = orphancandidates.IsParked(context.Background(),
			"defer_date: \"2026-12-17\"", now)
		gomega.Expect(parked).To(gomega.BeEmpty())
		parked, _ = orphancandidates.IsParked(context.Background(),
			"created_by: recurring-task-creator", now)
		gomega.Expect(parked).To(gomega.Equal("created_by"))
	})
})

var _ = ginkgo.Describe("Rounding", func() {
	ginkgo.It("rounds half to even like Python", func() {
		gomega.Expect(orphancandidates.Round1(3.0)).To(gomega.Equal(3.0))
		gomega.Expect(orphancandidates.Format0(3.0)).To(gomega.Equal("3"))
		gomega.Expect(orphancandidates.Round1(2.25)).To(gomega.Equal(2.2))
	})
})

type okRunner struct{ stdout string }

func (r okRunner) Run(_ context.Context, _ []string) (int, string, string, error) {
	return 0, r.stdout, "", nil
}

func deps(stdout string) orphancandidates.Deps {
	return orphancandidates.Deps{
		HoldsPath:     filepath.Join(os.TempDir(), "no-holds-orphan-test.json"),
		RoleMapPath:   filepath.Join(os.TempDir(), "no-role-map-orphan-test.json"),
		Now:           time.Now,
		Runner:        okRunner{stdout: stdout},
		Panes:         func() ([]orphancandidates.Pane, bool) { return nil, false },
		RegistryNames: func() map[string]string { return map[string]string{} },
	}
}

func runOrphan(d orphancandidates.Deps, argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := orphancandidates.RunWithDeps(context.Background(), argv, &stdout, &stderr, d)
	return exit, stdout.String(), stderr.String()
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses a missing --tasks-dir", func() {
		exit, _, errOut := runOrphan(deps(""))
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"orphan-candidates.py: error: the following arguments are required: --tasks-dir"))
	})

	ginkgo.It("refuses a non-integer --max-age-days", func() {
		exit, _, errOut := runOrphan(deps(""), "--tasks-dir", "/tmp", "--max-age-days", "abc")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"orphan-candidates.py: error: argument --max-age-days: invalid int value: 'abc'"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := runOrphan(deps(""), "--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"orphan-candidates.py: error: unrecognized arguments: --nope"))
	})

	ginkgo.It("prints help and exits 0", func() {
		exit, out, _ := runOrphan(deps(""), "--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("Enumerate orphan candidates"))
	})

	ginkgo.It("parses --tasks-dir=value and --json", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "fleet-sessions.py")
		gomega.Expect(os.WriteFile(script, []byte(""), 0o600)).To(gomega.Succeed())
		exit, out, errOut := runOrphan(deps(""),
			"--tasks-dir="+dir, "--fleet-sessions="+script, "--json")
		gomega.Expect(exit).To(gomega.Equal(0), errOut)
		gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("[]"))
	})
})
