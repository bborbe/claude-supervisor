// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package unarmedgoals_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/unarmedgoals"
)

func TestUnarmedGoals(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "unarmed-goals suite")
}

// These cover the CLI argument surface, which the parity fixture CANNOT see: every
// captured case passes well-formed flags, so a port that ignored a required flag or
// accepted an unknown one would still replay green. `task-claim` and
// `under-target-state` each shipped exactly that class of defect.
var _ = ginkgo.Describe("unarmed-goals argument handling", func() {
	ginkgo.It("refuses a missing --tasks-dir", func() {
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", "/tmp"}, &stdout, &stderr, unarmedgoals.Deps{})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("required: --tasks-dir"))
	})

	ginkgo.It("refuses a missing --vault", func() {
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--tasks-dir", ginkgo.GinkgoT().TempDir()}, &stdout, &stderr, unarmedgoals.Deps{})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("required: --vault"))
	})

	ginkgo.It("refuses an unknown flag instead of ignoring it", func() {
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", "/tmp", "--tasks-dir", ginkgo.GinkgoT().TempDir(), "--task-dir", "x"},
			&stdout, &stderr, unarmedgoals.Deps{})
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("unrecognized arguments: --task-dir"))
	})

	ginkgo.It("reports an unreadable registry as unknown, never as zero", func() {
		tasksDir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "a.md"),
			[]byte("---\nstatus: in_progress\n---\n"), 0o600)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", "/tmp", "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) { return nil, false },
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("not a count of 0"))
	})

	ginkgo.It("emits the JSON shape on --json", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "a.md"),
			[]byte("---\nstatus: in_progress\nclaude_session_id: abc\ngoals:\n  - \"[[G]]\"\n---\n"),
			0o600)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir, "--json"}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "abc"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					if goal == "G" {
						return "UNARMED", true
					}
					return "", false
				},
				VaultAPI: &fixtureVaultAPI{root: tasksDir, vault: "fixture-vault"},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"unarmed_goals"`))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"count": 1`))
	})

	ginkgo.It("ignores task rows outside --tasks-dir", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "a.md"),
			[]byte("---\nstatus: in_progress\nclaude_session_id: abc\ngoals:\n  - \"[[G]]\"\n---\n"),
			0o600)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "abc"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					return "UNARMED", true
				},
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault", pathPrefix: "24 Tasks/",
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: 0\n"))
	})

	ginkgo.It("reports a --tasks-dir outside the vault as unknown", func() {
		root := ginkgo.GinkgoT().TempDir()
		otherDir := ginkgo.GinkgoT().TempDir()
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", otherDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{}, true
				},
				VaultAPI: &fixtureVaultAPI{root: otherDir, vault: "fixture-vault"},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("not inside"))
	})

	ginkgo.It("reports an unresolvable vault as unknown, never as zero", func() {
		tasksDir := ginkgo.GinkgoT().TempDir()
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(
			context.Background(),
			[]string{"--vault", "/tmp", "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{}, true
				},
				VaultAPI: &fixtureVaultAPI{root: tasksDir, vault: "fixture-vault"},
				Vaults: fixtureVaultLister{vault: pkg.Vault{
					Name: "fixture-vault", Path: "/somewhere-else",
				}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("could not be resolved"))
	})

	ginkgo.It("reports a vault-api failure as unknown, never as zero", func() {
		tasksDir := ginkgo.GinkgoT().TempDir()
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(
			context.Background(),
			[]string{"--vault", "/tmp", "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{}, true
				},
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault", err: errors.New("vault-api down"),
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: "/tmp"}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: unknown\n"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("vault-api task list failed"))
	})

	ginkgo.It("reads status and session ids from the row, not the page text", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "Task A.md"),
			[]byte("---\nstatus: completed\nclaude_session_id: disk-sid\n"+
				"goals:\n  - \"[[Goal One]]\"\n---\n"),
			0o600)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "row-sid"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					if goal == "Goal One" {
						return "UNARMED", true
					}
					return "", false
				},
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault",
					rows: []pkg.VaultAPIRow{{
						ID: "Task A", Title: "Task A", Path: "25 Tasks/Task A.md",
						Vault: "fixture-vault", Status: "in_progress",
						SessionID: "row-sid", Goals: []string{"[[Goal One]]"},
					}},
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("1 unarmed goal · Goal One (1 session)"))
	})

	ginkgo.It("ignores rows in nested subdirectories of --tasks-dir", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(filepath.Join(tasksDir, "archive"), 0o700)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "row-sid"}}, true
				},
				State: func(goal, _ string) (string, bool) { return "UNARMED", true },
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault",
					rows: []pkg.VaultAPIRow{{
						ID: "Task Nested", Title: "Task Nested",
						Path: "25 Tasks/archive/Task Nested.md", Vault: "fixture-vault",
						Status: "in_progress", SessionID: "row-sid",
						Goals: []string{"[[Goal One]]"},
					}},
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.Equal("unarmed goals: 0\n"))
	})

	ginkgo.It("accepts mixed and symlinked spellings of --vault and --tasks-dir", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(tasksDir, "Task A.md"),
			[]byte("---\nstatus: in_progress\nclaude_session_id: abc\ngoals:\n  - \"[[G]]\"\n---\n"),
			0o600)).To(gomega.Succeed())
		link := filepath.Join(ginkgo.GinkgoT().TempDir(), "vault-link")
		gomega.Expect(os.Symlink(root, link)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{
				"--vault", link,
				"--tasks-dir", filepath.Join(root, "25 Tasks") + string(os.PathSeparator) + ".",
			}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "abc"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					if goal == "G" {
						return "UNARMED", true
					}
					return "", false
				},
				VaultAPI: &fixtureVaultAPI{root: tasksDir, vault: "fixture-vault"},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("1 unarmed goal"))
	})

	ginkgo.It("accepts a row path with a leading slash", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "row-sid"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					if goal == "Goal One" {
						return "UNARMED", true
					}
					return "", false
				},
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault",
					rows: []pkg.VaultAPIRow{{
						ID: "Task A", Title: "Task A", Path: "/25 Tasks/Task A.md",
						Vault: "fixture-vault", Status: "in_progress",
						SessionID: "row-sid", Goals: []string{"[[Goal One]]"},
					}},
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("1 unarmed goal"))
	})

	ginkgo.It("keeps a task row the index serves without a path, named by its title", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
		var stdout, stderr bytes.Buffer
		exit := unarmedgoals.Run(context.Background(),
			[]string{"--vault", root, "--tasks-dir", tasksDir}, &stdout, &stderr,
			unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					return []unarmedgoals.LiveRecord{{SessionID: "row-sid"}}, true
				},
				State: func(goal, _ string) (string, bool) {
					if goal == "Goal One" {
						return "UNARMED", true
					}
					return "", false
				},
				VaultAPI: &fixtureVaultAPI{
					root: tasksDir, vault: "fixture-vault",
					rows: []pkg.VaultAPIRow{{
						ID: "task-a", Title: "Task A", Vault: "fixture-vault",
						Status: "in_progress", SessionID: "row-sid",
						Goals: []string{"[[Goal One]]"},
					}},
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: root}},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("1 unarmed goal"))
	})
})
