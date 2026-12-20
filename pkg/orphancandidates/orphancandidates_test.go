// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package orphancandidates_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/orphancandidates"
)

func TestOrphanCandidates(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "orphancandidates suite")
}

// fixtureVaultAPI serves a temp tasks directory through the vault-api row shape,
// and an outage on demand. It is test code: the fixture pages are parsed here,
// in a _test.go file.
type fixtureVaultAPI struct {
	root     string
	tasksDir string
	err      error
	override []pkg.VaultAPIRow
}

var fixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)

func (f *fixtureVaultAPI) ListFields(
	_ context.Context, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.override != nil {
		return f.override, nil
	}
	entries, err := os.ReadDir(f.tasksDir)
	if err != nil {
		return nil, err
	}
	rows := []pkg.VaultAPIRow{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(f.tasksDir, entry.Name()))
		if readErr != nil {
			continue
		}
		match := fixtureFrontmatterRe.FindStringSubmatch(string(raw))
		if match == nil {
			continue
		}
		block := match[1]
		rel, relErr := filepath.Rel(f.root, filepath.Join(f.tasksDir, entry.Name()))
		if relErr != nil {
			continue
		}
		rows = append(rows, pkg.VaultAPIRow{
			ID:           strings.TrimSuffix(entry.Name(), ".md"),
			Title:        strings.TrimSuffix(entry.Name(), ".md"),
			Path:         filepath.ToSlash(rel),
			Vault:        "v",
			Status:       fixtureScalar(block, "status"),
			DeferDateRaw: fixtureScalar(block, "defer_date"),
			CreatedBy:    fixtureScalar(block, "created_by"),
			SessionID:    fixtureScalar(block, "claude_session_id"),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Path < rows[j].Path })
	return rows, nil
}

func fixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

type fixtureVaultLister struct{ vault pkg.Vault }

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{l.vault}, nil
}

func wireFixture(d orphancandidates.Deps, tasksDir string) orphancandidates.Deps {
	root := filepath.Dir(tasksDir)
	d.VaultAPI = &fixtureVaultAPI{root: root, tasksDir: tasksDir}
	d.Vaults = fixtureVaultLister{vault: pkg.Vault{Name: "v", Path: root}}
	return d
}

var _ = ginkgo.Describe("helpers", func() {
	ginkgo.It("extracts recent live ids only", func() {
		ids := orphancandidates.ParseLiveIDs(
			"32d5e57c 5m ago\ncccc3333 2h ago\ndddd4444 5h ago\nno id here\n")
		gomega.Expect(ids).To(gomega.HaveKey("32d5e57c"))
		gomega.Expect(ids).To(gomega.HaveKey("cccc3333"))
		gomega.Expect(ids).NotTo(gomega.HaveKey("dddd4444"))
	})
	ginkgo.It("parks future and recurring, not due-today", func() {
		now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
		parked, _ := orphancandidates.IsParked(context.Background(), "2026-12-18", "", now)
		gomega.Expect(parked).To(gomega.Equal("defer_date"))
		parked, _ = orphancandidates.IsParked(context.Background(), "2026-12-17", "", now)
		gomega.Expect(parked).To(gomega.BeEmpty())
		parked, _ = orphancandidates.IsParked(context.Background(), "", "recurring-task-creator", now)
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
		d := wireFixture(deps("deadbeef 1m ago\n"), tasks)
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
		d := wireFixture(deps("deadbeef 1m ago\n"), tasks)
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
		d := wireFixture(deps("deadbeef 1m ago\n"), tasks)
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
	ginkgo.It("answers from the client even when an on-disk page says otherwise", func() {
		dir := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		// The disk page is an in_progress orphan; the client row is completed, so
		// the task must not be a candidate.
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "A.md"),
			[]byte("---\nstatus: in_progress\nclaude_session_id: cafebabe-1\n---\n"), 0o600)).To(gomega.Succeed())
		d := wireFixture(deps("deadbeef 1m ago\n"), tasks)
		d.VaultAPI = &fixtureVaultAPI{
			root: dir, tasksDir: tasks,
			override: []pkg.VaultAPIRow{{
				ID: "A", Title: "A", Path: "tasks/A.md", Vault: "v",
				Status: "completed", SessionID: "cafebabe-1",
			}},
		}
		var stderr strings.Builder
		found, err := orphancandidates.Candidates(context.Background(), d, tasks,
			time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC), 7, map[string]bool{}, &stderr)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeEmpty())
	})
	ginkgo.It("matches rows when --tasks-dir is relative or symlinked", func() {
		dir := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "A.md"),
			[]byte("---\nstatus: in_progress\nclaude_session_id: cafebabe-1\n---\n"), 0o600)).To(gomega.Succeed())
		link := filepath.Join(dir, "link")
		gomega.Expect(os.Symlink(tasks, link)).To(gomega.Succeed())
		now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
		var stderr strings.Builder
		found, err := orphancandidates.Candidates(context.Background(), wireFixture(deps("deadbeef 1m ago\n"), tasks), link, now, 7, map[string]bool{}, &stderr)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.HaveLen(1))
		old, err := os.Getwd()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.Chdir(tasks)).To(gomega.Succeed())
		defer func() { _ = os.Chdir(old) }()
		found, err = orphancandidates.Candidates(context.Background(), wireFixture(deps("deadbeef 1m ago\n"), tasks), ".", now, 7, map[string]bool{}, &stderr)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.HaveLen(1))
	})
	ginkgo.It("fails closed on a vault-api outage", func() {
		dir := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(dir, "tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
		d := wireFixture(deps("deadbeef 1m ago\n"), tasks)
		d.VaultAPI = &fixtureVaultAPI{root: dir, tasksDir: tasks, err: pkg.ErrVaultAPIUnavailable}
		var stderr strings.Builder
		_, err := orphancandidates.Candidates(context.Background(), d, tasks,
			time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC), 7, map[string]bool{}, &stderr)
		gomega.Expect(err).To(gomega.MatchError(pkg.ErrVaultAPIUnavailable))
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
		d := wireFixture(deps(""), dir)
		exit, out, errOut := runOrphan(d,
			"--tasks-dir="+dir, "--fleet-sessions="+script, "--json")
		gomega.Expect(exit).To(gomega.Equal(0), errOut)
		gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("[]"))
	})
})
