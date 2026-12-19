// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type rowFileVaultLister struct {
	vaults []Vault
	err    error
}

func (l rowFileVaultLister) List(context.Context) ([]Vault, error) {
	return l.vaults, l.err
}

type fakeVaultRowFileLister struct {
	rows   []VaultAPIRow
	err    error
	fields []string
}

func (l *fakeVaultRowFileLister) ListVaultFields(
	_ context.Context, _, _ string, fields []string,
) ([]VaultAPIRow, error) {
	l.fields = fields
	return l.rows, l.err
}

var _ = ginkgo.Describe("VaultRowByFile", func() {
	ctx := context.Background()

	ginkgo.It("resolves the row whose vault-relative path matches the file", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		rows := &fakeVaultRowFileLister{rows: []VaultAPIRow{
			{Title: "Other", Path: "25 Tasks/Other.md", Flag: true},
			{Title: "My Task", Path: "25 Tasks/My Task.md", Flag: true, FlagSetBy: "operator"},
		}}

		row, found, err := VaultRowByFile(
			ctx, rows, lister, "task", filepath.Join(vault, "25 Tasks", "My Task.md"),
		)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Title).To(gomega.Equal("My Task"))
		gomega.Expect(FlagAdmitsRow(row)).To(gomega.BeTrue())
		gomega.Expect(rows.fields).To(gomega.Equal(vaultRowFileFields),
			"the task projection asks for the predicate fields, not the whole 14 MB list")
		gomega.Expect(rows.fields).To(gomega.ContainElements("stopped", "stop_date", "flag_set_at"))
	})

	ginkgo.It("falls back to the title when the row carries no path", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		rows := &fakeVaultRowFileLister{rows: []VaultAPIRow{{Title: "My Task", Flag: true}}}

		row, found, err := VaultRowByFile(
			ctx, rows, lister, "task", filepath.Join(vault, "25 Tasks", "My Task.md"),
		)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Title).To(gomega.Equal("My Task"))
	})

	ginkgo.It("keeps the first matching row on duplicate titles", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		rows := &fakeVaultRowFileLister{rows: []VaultAPIRow{
			{Title: "My Task", Flag: true, FlagSetBy: "operator"},
			{Title: "My Task", Flag: false},
		}}

		row, found, err := VaultRowByFile(
			ctx, rows, lister, "task", filepath.Join(vault, "25 Tasks", "My Task.md"),
		)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Flag).To(gomega.BeTrue(), "the first match wins")
	})

	ginkgo.It("cleans a dot-segment or trailing-slash path before matching", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		rows := &fakeVaultRowFileLister{rows: []VaultAPIRow{
			{Title: "My Task", Path: "25 Tasks/My Task.md", Flag: true},
		}}
		// Built as a literal string: filepath.Join would clean the `..` away and make
		// this test exercise nothing.
		sep := string(filepath.Separator)
		literal := vault + sep + "25 Tasks" + sep + ".." + sep + "25 Tasks" + sep + "My Task.md" + sep

		row, found, err := VaultRowByFile(ctx, rows, lister, "task", literal)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Path).To(gomega.Equal("25 Tasks/My Task.md"))
	})

	ginkgo.It("matches the path and the title case-insensitively", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		byPath := &fakeVaultRowFileLister{rows: []VaultAPIRow{
			{Title: "My Task", Path: "25 Tasks/My Task.md", Flag: true},
		}}
		row, found, err := VaultRowByFile(
			ctx, byPath, lister, "task", filepath.Join(vault, "25 Tasks", "my task.md"),
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Path).To(gomega.Equal("25 Tasks/My Task.md"))

		byTitle := &fakeVaultRowFileLister{rows: []VaultAPIRow{{Title: "My Task", Flag: true}}}
		row, found, err = VaultRowByFile(
			ctx, byTitle, lister, "task", filepath.Join(vault, "25 Tasks", "MY TASK.md"),
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.Title).To(gomega.Equal("My Task"))
	})

	ginkgo.It("reports zero rows as not found, never an error", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}

		_, found, err := VaultRowByFile(
			ctx, &fakeVaultRowFileLister{}, lister, "task",
			filepath.Join(vault, "25 Tasks", "Missing.md"),
		)

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("fails closed on a vault-api outage", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}

		_, found, err := VaultRowByFile(
			ctx, &fakeVaultRowFileLister{err: ErrVaultAPIUnavailable}, lister, "task",
			filepath.Join(vault, "25 Tasks", "My Task.md"),
		)

		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("vault-api unavailable")))
	})

	ginkgo.It("refuses a nil client or a nil lister", func() {
		vault := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}
		path := filepath.Join(vault, "25 Tasks", "My Task.md")

		_, _, nilClientErr := VaultRowByFile(ctx, nil, lister, "task", path)
		gomega.Expect(nilClientErr).To(gomega.HaveOccurred())

		_, _, nilListerErr := VaultRowByFile(ctx, &fakeVaultRowFileLister{}, nil, "task", path)
		gomega.Expect(nilListerErr).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a path no configured vault owns", func() {
		vault := ginkgo.GinkgoT().TempDir()
		other := ginkgo.GinkgoT().TempDir()
		lister := rowFileVaultLister{vaults: []Vault{{Name: "vault", Path: vault}}}

		_, _, err := VaultRowByFile(
			ctx, &fakeVaultRowFileLister{}, lister, "task",
			filepath.Join(other, "25 Tasks", "My Task.md"),
		)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
