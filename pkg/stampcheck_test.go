// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	stderrors "errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// stampCheckFakeVaults serves a fixed vault list for the name resolver.
type stampCheckFakeVaults struct {
	vaults []Vault
	err    error
}

func (f stampCheckFakeVaults) List(context.Context) ([]Vault, error) {
	return f.vaults, f.err
}

// stampCheckFakeClient serves fixed typed task rows for one vault.
type stampCheckFakeClient struct {
	VaultScopedTaskLister
	rows   []VaultAPIRow
	err    error
	vaults *[]string
}

func (c stampCheckFakeClient) ListVault(_ context.Context, _ string, vault string) ([]VaultAPIRow, error) {
	if c.vaults != nil {
		*c.vaults = append(*c.vaults, vault)
	}
	return c.rows, c.err
}

// stampCheckSuite pins the classification branches the Python suite covered one
// test at a time, so the single end-to-end fixture run is not the only evidence
// that a branch still behaves. Each case is a typed vault-api row read through the
// same classifier the command uses.
var _ = ginkgo.Describe("stamp-check classification", func() {
	row := func(name, stamp, status string, workers ...string) VaultAPIRow {
		return VaultAPIRow{
			Title:           name,
			Path:            "25 Tasks/" + name + ".md",
			SessionID:       stamp,
			Status:          status,
			MetricsSessions: workers,
		}
	}
	classify := func(rows ...VaultAPIRow) StampCheckDocument {
		return StampCheckClassifyRows(rows)
	}

	ginkgo.It("treats an empty stamp as no stamp", func() {
		document := classify(row("A", "", "in_progress"))
		gomega.Expect(document.Unstamped).To(gomega.Equal(1))
		gomega.Expect(document.Stamps).To(gomega.Equal(0))
	})

	ginkgo.It("reads a quoted stamp", func() {
		document := classify(row("A", "abcdef12-0000-4000-8000-000000000001", "in_progress"))
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Unstamped).To(gomega.Equal(0))
	})

	ginkgo.It("counts a single-file stamp without listing it", func() {
		document := classify(
			row("A", "abcdef12", "in_progress"),
			row("B", "", "in_progress"),
		)
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Files).To(gomega.Equal(2))
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.BeEmpty())
	})

	ginkgo.It("defaults a missing status to open, so two open tasks are a violation", func() {
		document := classify(
			row("A", "abcdef12", ""),
			row("B", "abcdef12", ""),
		)
		gomega.Expect(document.Violations).To(gomega.HaveLen(1))
		gomega.Expect(document.Violations[0].Open).To(gomega.ConsistOf("A", "B"))
	})

	ginkgo.It("permits history behind one open task", func() {
		document := classify(
			row("A", "abcdef12", "in_progress"),
			row("B", "abcdef12", "completed"),
			row("C", "abcdef12", "completed"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.ConsistOf("A"))
	})

	ginkgo.It("permits a stamp whose only files are terminal", func() {
		document := classify(
			row("A", "abcdef12", "completed"),
			row("B", "abcdef12", "aborted"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.BeEmpty())
	})

	ginkgo.It("flags an open task worked by someone else as a suspect", func() {
		document := classify(
			row("A", "abcdef12", "in_progress", "ffffffff-0000-4000-8000-000000000002"),
			row("B", "abcdef12", "completed"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.HaveLen(1))
		gomega.Expect(document.Suspects[0].WorkedBy).To(
			gomega.ConsistOf("ffffffff-0000-4000-8000-000000000002"))
	})

	ginkgo.It("does not suspect an open task worked by its own stamp", func() {
		const own = "abcdef12-0000-4000-8000-000000000001"
		document := classify(
			row("A", own, "in_progress", own),
			row("B", own, "completed"),
		)
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
	})

	ginkgo.It("counts a duplicate base-name row once, so one page cannot fabricate a violation", func() {
		first := row("A", "abcdef12", "in_progress")
		first.Path = "25 Tasks/A.md"
		duplicate := row("A", "abcdef12", "in_progress")
		duplicate.Path = "archive/25 Tasks/A.md"
		document := classify(first, duplicate)
		gomega.Expect(document.Files).To(gomega.Equal(1))
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
	})

	ginkgo.It("resolves the registered vault name from the configured path, not the directory basename", func() {
		root := ginkgo.GinkgoT().TempDir()
		vaultDir := filepath.Join(root, "Personal")
		tasksDir := filepath.Join(vaultDir, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		lister := stampCheckFakeVaults{vaults: []Vault{{
			Name: "private-personal", Path: vaultDir, TasksDir: "25 Tasks",
		}}}
		vault, err := StampCheckVaultForTasksDir(context.Background(), lister, tasksDir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(vault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("matches a symlinked tasks dir against the configured vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		realVault := filepath.Join(root, "private-personal")
		tasksDir := filepath.Join(realVault, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		link := filepath.Join(root, "Personal")
		gomega.Expect(os.Symlink(realVault, link)).To(gomega.Succeed())
		lister := stampCheckFakeVaults{vaults: []Vault{{
			Name: "private-personal", Path: realVault, TasksDir: "25 Tasks",
		}}}
		vault, err := StampCheckVaultForTasksDir(
			context.Background(), lister, filepath.Join(link, "25 Tasks"),
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(vault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("refuses a tasks dir no configured vault names", func() {
		tasksDir := filepath.Join(ginkgo.GinkgoT().TempDir(), "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		_, err := StampCheckVaultForTasksDir(
			context.Background(), stampCheckFakeVaults{}, tasksDir,
		)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no configured vault"))
	})

	ginkgo.It("refuses an ambiguous tasks dir", func() {
		root := ginkgo.GinkgoT().TempDir()
		tasksDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		lister := stampCheckFakeVaults{vaults: []Vault{
			{Name: "private-personal", Path: root, TasksDir: "25 Tasks"},
			{Name: "alias-personal", Path: root, TasksDir: "25 Tasks"},
		}}
		_, err := StampCheckVaultForTasksDir(context.Background(), lister, tasksDir)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("ambiguous"))
	})

	ginkgo.It("reports a vault list outage", func() {
		tasksDir := filepath.Join(ginkgo.GinkgoT().TempDir(), "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		lister := stampCheckFakeVaults{err: ErrVaultListUnreadable}
		_, err := StampCheckVaultForTasksDir(context.Background(), lister, tasksDir)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("vault list"))
	})

	ginkgo.It("takes the client's rows over a disagreeing page on disk", func() {
		// The disk page carries a stamp on two open tasks (a violation); the
		// client's typed rows carry different stamps (no violation). The client's
		// answer wins because the page is never parsed.
		dir := ginkgo.GinkgoT().TempDir()
		for _, name := range []string{"A", "B"} {
			body := "---\nclaude_session_id: diskstamp\nstatus: in_progress\n---\n"
			gomega.Expect(os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600)).
				To(gomega.Succeed())
		}
		client := stampCheckFakeClient{rows: []VaultAPIRow{
			row("A", "client-stamp-a", "in_progress"),
			row("B", "client-stamp-b", "in_progress"),
		}}
		document, err := StampCheckClassify(context.Background(), client, "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Stamps).To(gomega.Equal(2))
	})

	resolveVault := func(context.Context, string) (string, error) {
		return "private-personal", nil
	}

	ginkgo.DescribeTable("the exit code",
		func(rows []VaultAPIRow, expected int) {
			var out, errOut bytes.Buffer
			code := RunStampCheck(
				context.Background(),
				stampCheckFakeClient{rows: rows},
				resolveVault,
				ginkgo.GinkgoT().TempDir(),
				true,
				&out,
				&errOut,
			)
			gomega.Expect(code).To(gomega.Equal(expected))
		},
		ginkgo.Entry("clean exits 0",
			[]VaultAPIRow{row("A", "abcdef12", "in_progress")}, 0),
		ginkgo.Entry("a violation exits 1",
			[]VaultAPIRow{
				row("A", "abcdef12", "in_progress"),
				row("B", "abcdef12", "in_progress"),
			}, 1),
	)

	ginkgo.DescribeTable("a vault that cannot be reported clean",
		func(client stampCheckFakeClient, expected int, reason string) {
			tasksDir := filepath.Join(ginkgo.GinkgoT().TempDir(), "25 Tasks")
			gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := RunStampCheck(
				context.Background(),
				client,
				resolveVault,
				tasksDir,
				true,
				&out,
				&errOut,
			)
			gomega.Expect(code).To(gomega.Equal(expected))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("refusing to report it clean"))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring(reason))
		},
		ginkgo.Entry("a failed vault read exits 2",
			stampCheckFakeClient{err: ErrVaultAPIUnavailable}, 2, "unreadable"),
		ginkgo.Entry("an empty vault exits 2", stampCheckFakeClient{}, 2, "no task files"),
	)

	ginkgo.It("a vault-name resolution failure exits 2 without reading rows", func() {
		tasksDir := filepath.Join(ginkgo.GinkgoT().TempDir(), "25 Tasks")
		gomega.Expect(os.MkdirAll(tasksDir, 0o755)).To(gomega.Succeed())
		var out, errOut bytes.Buffer
		code := RunStampCheck(
			context.Background(),
			stampCheckFakeClient{rows: []VaultAPIRow{row("A", "abcdef12", "in_progress")}},
			func(context.Context, string) (string, error) {
				return "", stderrors.New("no configured vault has tasks_dir")
			},
			tasksDir,
			true,
			&out,
			&errOut,
		)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("refusing to report it clean"))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("no configured vault"))
	})
})
