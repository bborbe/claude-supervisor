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

var _ = ginkgo.Describe("helpers", func() {
	ginkgo.It("reads frontmatter fields only", func() {
		text := "---\nstatus: in_progress\n---\n\nstatus: completed\n"
		gomega.Expect(orphancandidates.Frontmatter(text)).To(gomega.Equal("status: in_progress"))
		gomega.Expect(orphancandidates.Frontmatter("# none\n")).To(gomega.BeEmpty())
		block := "defer_date: \"2026-09-19\"\nstatus: in_progress"
		gomega.Expect(orphancandidates.Field(block, "defer_date")).To(gomega.Equal("2026-09-19"))
		gomega.Expect(orphancandidates.Field(block, "missing")).To(gomega.BeEmpty())
	})
	ginkgo.It("extracts recent live ids only", func() {
		ids := orphancandidates.ParseLiveIDs(
			"32d5e57c 5m ago\ncccc3333 2h ago\ndddd4444 5h ago\nno id here\n")
		gomega.Expect(ids).To(gomega.HaveKey("32d5e57c"))
		gomega.Expect(ids).To(gomega.HaveKey("cccc3333"))
		gomega.Expect(ids).NotTo(gomega.HaveKey("dddd4444"))
	})
	ginkgo.It("parks future and recurring, not due-today", func() {
		now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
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

var _ = ginkgo.Describe("Hold window and unreadable dir", func() {
	ginkgo.It("drops a held session sitting in the Hold window", func() {
		dir := ginkgo.GinkgoT().TempDir()
		roleMap := filepath.Join(dir, "role-map.json")
		gomega.Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":11}}`), 0o600)).To(gomega.Succeed())
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		held := "aaaaaaaa-1111-2222-3333-444444444444"
		free := "bbbbbbbb-1111-2222-3333-444444444444"
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "held.md"), []byte("---\nstatus: in_progress\nclaude_session_id: "+held+"\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "free.md"), []byte("---\nstatus: in_progress\nclaude_session_id: "+free+"\n---\n"), 0o600)).To(gomega.Succeed())
		d := deps("deadbeef 1m ago\n")
		d.RoleMapPath = roleMap
		d.RegistryNames = func() map[string]string { return map[string]string{"⚙ held": held} }
		d.Panes = func() ([]orphancandidates.Pane, bool) {
			return []orphancandidates.Pane{{PaneID: float64(874), WindowID: float64(11), Title: "✳ ⚙ held"}}, true
		}
		exit, out, _ := runOrphan(d, "--tasks-dir", tasks, "--fleet-sessions", "/dev/null")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("free"))
		gomega.Expect(out).NotTo(gomega.ContainSubstring("held"))
	})
	ginkgo.It("reads a hold from the legacy store when the moved store does not exist", func() {
		dir := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		held := "aaaaaaaa-1111-2222-3333-444444444444"
		free := "bbbbbbbb-1111-2222-3333-444444444444"
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "held.md"), []byte("---\nstatus: in_progress\nclaude_session_id: "+held+"\n---\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "free.md"), []byte("---\nstatus: in_progress\nclaude_session_id: "+free+"\n---\n"), 0o600)).To(gomega.Succeed())
		legacy := filepath.Join(dir, "legacy-holds.json")
		gomega.Expect(os.WriteFile(legacy, []byte(`{"holds":{"`+held+`":{"reason":"operator"}}}`), 0o600)).To(gomega.Succeed())
		d := deps("deadbeef 1m ago\n")
		d.HoldsPath = filepath.Join(dir, "missing-holds.json")
		d.LegacyHoldsPath = legacy
		exit, out, _ := runOrphan(d, "--tasks-dir", tasks, "--fleet-sessions", "/dev/null")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("free"))
		gomega.Expect(out).NotTo(gomega.ContainSubstring("held"))
	})
	ginkgo.It("escapes JSON strings like Python and honours max-age-days 0", func() {
		dir := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		name := "A & <B> é.md"
		gomega.Expect(os.WriteFile(filepath.Join(tasks, name), []byte("---\nstatus: in_progress\nclaude_session_id: cafebabe-1\n---\n"), 0o600)).To(gomega.Succeed())
		d := deps("deadbeef 1m ago\n")
		d.Now = func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) }
		exit, out, _ := runOrphan(d, "--tasks-dir", tasks, "--fleet-sessions", "/dev/null", "--json", "--max-age-days", "0")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring(`"task": "A & <B> \u00e9"`))
	})
	ginkgo.It("fails closed when the tasks directory cannot be read", func() {
		notDir := filepath.Join(ginkgo.GinkgoT().TempDir(), "file.md")
		gomega.Expect(os.WriteFile(notDir, []byte("x"), 0o600)).To(gomega.Succeed())
		var stderr strings.Builder
		_, err := orphancandidates.Candidates(context.Background(), deps(""), notDir, time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC), 7, map[string]bool{}, &stderr)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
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
