// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("VaultForPath", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("resolves a page under a vault root", func() {
		root := ginkgo.GinkgoT().TempDir()
		lister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}
		vault, err := VaultForPath(ctx, lister, filepath.Join(root, "25 Tasks", "x.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(vault.Name).To(gomega.Equal("v"))
	})

	ginkgo.It("resolves the vault root itself", func() {
		root := ginkgo.GinkgoT().TempDir()
		lister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}
		vault, err := VaultForPath(ctx, lister, root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(vault.Name).To(gomega.Equal("v"))
	})

	ginkgo.It("refuses a path under no configured vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		lister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}
		_, err := VaultForPath(ctx, lister, "/definitely/not/a/vault/page.md")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses an empty path", func() {
		lister := &countingVaultLister{}
		_, err := VaultForPath(ctx, lister, "  ")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("prefers the longest root when a vault is nested", func() {
		outer := ginkgo.GinkgoT().TempDir()
		inner := filepath.Join(outer, "inner")
		gomega.Expect(os.MkdirAll(inner, 0o755)).To(gomega.Succeed())
		lister := &countingVaultLister{vaults: []Vault{
			{Name: "outer", Path: outer},
			{Name: "inner", Path: inner},
		}}
		vault, err := VaultForPath(ctx, lister, filepath.Join(inner, "25 Tasks", "x.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(vault.Name).To(gomega.Equal("inner"))
	})

	ginkgo.It("surfaces a lister error", func() {
		lister := &countingVaultLister{err: stderrors.New("boom")}
		_, err := VaultForPath(ctx, lister, "/x")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
