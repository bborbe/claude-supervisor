// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeCoverageClient answers the three questions VaultAPIClient asks, from a
// fixed row set — the same seam the tick's own tests use, so the check is
// exercised without a server.
type fakeCoverageClient struct {
	rows map[string][]VaultAPIRow
	err  error
}

func (f fakeCoverageClient) List(
	ctx context.Context, kind string,
) ([]VaultAPIRow, error) {
	return f.ListAll(ctx, kind)
}

func (f fakeCoverageClient) ListAll(
	ctx context.Context, kind string,
) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

func (f fakeCoverageClient) ListFields(
	ctx context.Context, kind string, _ []string,
) ([]VaultAPIRow, error) {
	return f.ListAll(ctx, kind)
}

func (f fakeCoverageClient) ListRunning(
	ctx context.Context, kind string,
) ([]VaultAPIRow, error) {
	rows, err := f.ListAll(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if row.Running {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f fakeCoverageClient) Page(
	ctx context.Context, kind, id, vault string,
) (VaultAPIPage, error) {
	if f.err != nil {
		return VaultAPIPage{}, f.err
	}
	return VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("vault coverage check", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	// flaggedRow is one row as the list endpoint reports it.
	flaggedRow := func(vault, path string, flag bool) VaultAPIRow {
		return VaultAPIRow{Vault: vault, Path: path, Flag: flag, Status: "in_progress"}
	}

	// servedFixtures are the two served families, so a served set naming them
	// matches a configured vault (the check refuses a family that matches none).
	servedFixtures := func() []Vault {
		return []Vault{
			{Name: "private-personal"},
			{Name: "seibert-brogrammers"},
		}
	}

	emptyClient := fakeCoverageClient{rows: map[string][]VaultAPIRow{}}

	ginkgo.It("reports an unserved vault holding a flagged task", func() {
		vaults := append(servedFixtures(), Vault{Name: "assistant-data"})
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"task": {flaggedRow("assistant-data", "24 Tasks/Flagged Work.md", true)},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.HaveLen(1))
		gomega.Expect(issues[0].Vault).To(gomega.Equal("assistant-data"))
		gomega.Expect(issues[0].Family).To(gomega.Equal("assistant"))
		gomega.Expect(issues[0].Page).To(gomega.Equal("24 Tasks/Flagged Work.md"))
	})

	ginkgo.It("reports an unserved vault holding a flagged goal, not only a task", func() {
		vaults := append(servedFixtures(), Vault{Name: "assistant-data"})
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"goal": {flaggedRow("assistant-data", "24 Goals/Flagged Goal.md", true)},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.HaveLen(1))
		gomega.Expect(issues[0].Page).To(gomega.Equal("24 Goals/Flagged Goal.md"))
	})

	ginkgo.It("ignores an unserved vault with no flagged page", func() {
		vaults := append(servedFixtures(), Vault{Name: "assistant-data"})
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"task": {flaggedRow("assistant-data", "24 Tasks/Unflagged Work.md", false)},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a served family even when it holds flagged rows", func() {
		vaults := append(servedFixtures(), Vault{Name: "seibert-agent"})
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"task": {flaggedRow("seibert-agent", "25 Tasks/Flagged Work.md", true)},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeEmpty())
	})

	ginkgo.It("reports only the unserved vault when a served one also holds flagged rows", func() {
		vaults := append(servedFixtures(),
			Vault{Name: "seibert-agent"},
			Vault{Name: "assistant-data"},
		)
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"task": {
				flaggedRow("seibert-agent", "25 Tasks/Served Work.md", true),
				flaggedRow("assistant-data", "24 Tasks/Unserved Work.md", true),
			},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.HaveLen(1))
		gomega.Expect(issues[0].Vault).To(gomega.Equal("assistant-data"))
	})

	ginkgo.It("ignores an unserved vault whose index holds no row at all", func() {
		vaults := append(servedFixtures(), Vault{Name: "assistant-data"})

		issues, err := CheckVaultCoverage(ctx, emptyClient, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a pathless vault whose index holds a flagged row", func() {
		// The check no longer needs the vault directory on this host: the row's
		// evidence comes from the index, so an empty Path is not a reason to skip
		// the vault — skipping it is how a dark row stays dark.
		vaults := append(servedFixtures(), Vault{Name: "assistant-data", Path: ""})
		client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
			"task": {flaggedRow("assistant-data", "24 Tasks/Flagged Work.md", true)},
		}}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(issues).To(gomega.HaveLen(1))
	})

	ginkgo.It("refuses an empty served set rather than passing on every vault", func() {
		vaults := []Vault{{Name: "assistant-data"}}

		issues, err := CheckVaultCoverage(ctx, emptyClient, vaults, nil)
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeNil())
	})

	ginkgo.It("refuses a served family that matches no configured vault", func() {
		vaults := []Vault{{Name: "assistant-data"}}

		issues, err := CheckVaultCoverage(ctx, emptyClient, vaults, []string{"privte"})
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeNil())
	})

	ginkgo.It("treats an index outage as an error, never as no flagged row", func() {
		vaults := append(servedFixtures(), Vault{Name: "assistant-data"})
		client := fakeCoverageClient{err: ErrVaultAPIUnavailable}

		issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(issues).To(gomega.BeNil())
	})

	// The client's answer wins over the disk, in both directions. A conversion
	// that silently kept reading the directory passes neither half.
	ginkgo.Describe("when the index and the disk disagree", func() {
		// writePage puts a page with the given `flag:` value on disk.
		writePage := func(dir, folder, name, flagValue string) {
			target := filepath.Join(dir, folder)
			gomega.Expect(os.MkdirAll(target, 0o755)).To(gomega.Succeed())
			body := "---\nstatus: in_progress\nflag: " + flagValue + "---\n\n# Impact\n"
			gomega.Expect(os.WriteFile(filepath.Join(target, name+".md"), []byte(body), 0o644)).
				To(gomega.Succeed())
		}

		ginkgo.It("reports a row the disk does not carry", func() {
			root := ginkgo.GinkgoT().TempDir()
			writePage(root, "24 Tasks", "Quiet Work", "false")
			vaults := append(servedFixtures(),
				Vault{Name: "assistant-data", Path: root, TasksDir: "24 Tasks"})
			client := fakeCoverageClient{rows: map[string][]VaultAPIRow{
				"task": {flaggedRow("assistant-data", "24 Tasks/Quiet Work.md", true)},
			}}

			issues, err := CheckVaultCoverage(ctx, client, vaults, []string{"private", "seibert"})
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(issues).To(gomega.HaveLen(1))
		})

		ginkgo.It("ignores a flagged page the index does not carry", func() {
			root := ginkgo.GinkgoT().TempDir()
			writePage(root, "24 Tasks", "Loud Work", "true")
			vaults := append(servedFixtures(),
				Vault{Name: "assistant-data", Path: root, TasksDir: "24 Tasks"})

			issues, err := CheckVaultCoverage(ctx, emptyClient, vaults, []string{"private", "seibert"})
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(issues).To(gomega.BeEmpty())
		})
	})
})
