// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package subjectreap_test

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

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/subjectreap"
)

func TestSubjectReap(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "subjectreap suite")
}

// fakeVaultAPI serves the goal and topic rows the subject scan reads through
// vault-api, and an outage on demand.
type fakeVaultAPI struct {
	rows            map[string][]pkg.VaultAPIRow
	managerSessions map[string]string
	err             error
}

func (f *fakeVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

func (f *fakeVaultAPI) Page(
	_ context.Context, _, id, _ string,
) (pkg.VaultAPIPage, error) {
	if f.err != nil {
		return pkg.VaultAPIPage{}, f.err
	}
	return pkg.VaultAPIPage{ManagerSessionID: f.managerSessions[id]}, nil
}

type fakeVaultLister struct{ vaults []pkg.Vault }

func (l fakeVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, nil
}

type recRunner struct {
	rc     int
	stdout string
	argv   [][]string
}

func (r *recRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	r.argv = append(r.argv, argv)
	return r.rc, r.stdout, "", nil
}

func deps(r subjectreap.Runner) subjectreap.Deps {
	return subjectreap.Deps{
		Runner:       r,
		Now:          func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) },
		VaultCLICmd:  []string{"vault-cli"},
		LivenessCmd:  []string{"liveness-oracle"},
		AttentionCmd: []string{"attention-ask"},
		VaultAPI:     &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{}},
		Vaults:       fakeVaultLister{},
	}
}

func run(argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := subjectreap.RunWithDeps(context.Background(), argv, &stdout, &stderr, deps(&recRunner{stdout: "[]"}))
	return exit, stdout.String(), stderr.String()
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := run("--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("subject-reap.py: error: unrecognized arguments: --nope"))
	})
	ginkgo.It("parses --name=value and repeatable --vault-root", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		d := deps(&recRunner{stdout: "[]"})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: dir}}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(),
			[]string{"--vault-root=" + dir, "--vault-root", dir, "--json"}, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(stdout.String())).To(gomega.ContainSubstring(`"count": 0`))
	})
	ginkgo.It("accepts an empty configured vault list", func() {
		exit, out, _ := run()
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("SUMMARY | terminal=0 reap=0 silent=0 unknown=0"))
	})
	ginkgo.It("reads a terminal subject row from the client", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		d := deps(&recRunner{stdout: "[]"})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: dir}}}
		d.VaultAPI = &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "G", Title: "G", Path: "24 Goals/G.md", Vault: "v",
				Status: "completed", SessionID: "s1"}},
		}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(),
			[]string{"--vault-root", dir}, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("SUMMARY | terminal=1"))
	})
	ginkgo.It("skips a vault with no goals or topics dir instead of aborting the scan", func() {
		base := ginkgo.GinkgoT().TempDir()
		tasksOnly := filepath.Join(base, "tasks-only")
		gomega.Expect(os.MkdirAll(filepath.Join(tasksOnly, "25 Tasks"), 0o700)).To(gomega.Succeed())
		withGoals := filepath.Join(base, "with-goals")
		gomega.Expect(os.MkdirAll(filepath.Join(withGoals, "24 Goals"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(withGoals, "25 Tasks"), 0o700)).To(gomega.Succeed())
		config := `[{"name":"tasks-only","path":"` + tasksOnly + `","tasks_dir":"25 Tasks"},` +
			`{"name":"with-goals","path":"` + withGoals + `","tasks_dir":"25 Tasks","goals_dir":"24 Goals"}]`
		d := deps(&recRunner{stdout: config})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{
			{Name: "tasks-only", Path: tasksOnly, TasksDir: "25 Tasks"},
			{Name: "with-goals", Path: withGoals, TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
		}}
		d.VaultAPI = &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "G", Title: "G", Path: "24 Goals/G.md", Vault: "with-goals",
				Status: "completed", SessionID: "s1"}},
		}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(), nil, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("SUMMARY | terminal=1"))
	})
	ginkgo.It("reads a terminal row under a nested configured goals_dir", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "meta", "goals"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o700)).To(gomega.Succeed())
		config := `[{"name":"v","path":"` + dir + `","tasks_dir":"25 Tasks","goals_dir":"meta/goals"}]`
		d := deps(&recRunner{stdout: config})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: dir, TasksDir: "25 Tasks", GoalsDir: "meta/goals"}}}
		d.VaultAPI = &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "G", Title: "G", Path: "meta/goals/G.md", Vault: "v",
				Status: "completed", SessionID: "s1"}},
		}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(), nil, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("SUMMARY | terminal=1"))
	})
	ginkgo.It("matches rows when the vault root is spelled through a symlink", func() {
		base := ginkgo.GinkgoT().TempDir()
		real := filepath.Join(base, "real")
		gomega.Expect(os.MkdirAll(filepath.Join(real, "24 Goals"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(real, "25 Tasks"), 0o700)).To(gomega.Succeed())
		link := filepath.Join(base, "link")
		gomega.Expect(os.Symlink(real, link)).To(gomega.Succeed())
		config := `[{"name":"v","path":"` + link + `","tasks_dir":"25 Tasks","goals_dir":"24 Goals"}]`
		d := deps(&recRunner{stdout: config})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: real, TasksDir: "25 Tasks", GoalsDir: "24 Goals"}}}
		d.VaultAPI = &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "G", Title: "G", Path: "24 Goals/G.md", Vault: "v",
				Status: "completed", SessionID: "s1"}},
		}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(), nil, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("SUMMARY | terminal=1"))
	})
	ginkgo.It("answers from the client even when an on-disk page says otherwise", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		// Disk page is completed; client row is in_progress → no terminal subject.
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "G.md"),
			[]byte("---\nstatus: completed\nclaude_session_id: s1\n---\n"), 0o600)).To(gomega.Succeed())
		d := deps(&recRunner{stdout: "[]"})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: dir}}}
		d.VaultAPI = &fakeVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "G", Title: "G", Path: "24 Goals/G.md", Vault: "v",
				Status: "in_progress", SessionID: "s1"}},
		}}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(),
			[]string{"--vault-root", dir}, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("SUMMARY | terminal=0"))
	})
	ginkgo.It("fails closed on a vault-api outage", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		d := deps(&recRunner{stdout: "[]"})
		d.Vaults = fakeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: dir}}}
		d.VaultAPI = &fakeVaultAPI{err: pkg.ErrVaultAPIUnavailable}
		var stdout, stderr bytes.Buffer
		exit := subjectreap.RunWithDeps(context.Background(),
			[]string{"--vault-root", dir}, &stdout, &stderr, d)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("UNKNOWN"))
	})
	ginkgo.It("escapes astral runes as surrogate pairs", func() {
		out := subjectreap.MarshalJSON(deps(&recRunner{}), []subjectreap.Row{{
			Vault: "v", Kind: "goal", Subject: "😀", Status: "completed",
			Session: "s", Field: "claude_session_id", Verdict: "silent", Reason: "r",
		}})
		gomega.Expect(out).To(gomega.ContainSubstring("\\ud83d\\ude00"))
	})
	ginkgo.It("posts a card and returns its item id", func() {
		var errOut strings.Builder
		card := subjectreap.PostCard(context.Background(), deps(&recRunner{stdout: "ITEM_ID: card-1\n"}),
			subjectreap.Row{Vault: "v", Kind: "goal", Subject: "G", Status: "completed", Session: "s1", Path: "/p"}, "", &errOut)
		gomega.Expect(card).NotTo(gomega.BeNil())
		gomega.Expect(*card).To(gomega.Equal("card-1"))
	})
})
