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

var _ = ginkgo.Describe("ManagerLauncherResolveOwn", func() {
	var dir string
	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
	})
	write := func(name string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("prefers the subject row's manager_launcher and reports source subject", func() {
		write("cc-own")
		launcher := write("cc-mgr")

		name, source := ManagerLauncherResolveOwn(launcher, "cc-own", "manager-default")

		gomega.Expect(name).To(gomega.Equal(filepath.Join(dir, "cc-own")))
		gomega.Expect(source).To(gomega.Equal("subject"))
	})

	ginkgo.It("uses the handed-in launcher with source manager-default", func() {
		launcher := write("cc-mgr")

		name, source := ManagerLauncherResolveOwn(launcher, "", "manager-default")

		gomega.Expect(name).To(gomega.Equal(launcher))
		gomega.Expect(source).To(gomega.Equal("manager-default"))
	})

	ginkgo.It("prefers the -claude sibling on the vault compatibility rung", func() {
		launcher := write("cc-private")
		sibling := write("cc-private-claude")

		name, source := ManagerLauncherResolveOwn(launcher, "", "vault")

		gomega.Expect(name).To(gomega.Equal(sibling))
		gomega.Expect(source).To(gomega.Equal("claude-sibling"))
	})

	ginkgo.It("falls back to the vault launcher when no sibling exists", func() {
		launcher := write("cc-private")

		name, source := ManagerLauncherResolveOwn(launcher, "", "vault")

		gomega.Expect(name).To(gomega.Equal(launcher))
		gomega.Expect(source).To(gomega.Equal("vault"))
	})

	ginkgo.It("refuses a missing launcher with its source", func() {
		name, reason := ManagerLauncherResolveOwn("/nonexistent/missing", "", "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("launcher /nonexistent/missing (manager-default) does not exist"))
	})

	ginkgo.It("refuses an unsafe launcher", func() {
		name, reason := ManagerLauncherResolveOwn("../cc-mgr", "", "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("manager launcher '../cc-mgr' is not a plain script name or path"))
	})

	ginkgo.It("refuses an unsafe subject manager_launcher", func() {
		launcher := write("cc-mgr")

		name, reason := ManagerLauncherResolveOwn(launcher, "../cc-own", "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("manager_launcher '../cc-own' is not a plain script name or path"))
	})
})

// fakeManagerRows serves one vault's rows for the manager-launcher row read.
type fakeManagerRows struct {
	rows []VaultAPIRow
	err  error
}

func (f fakeManagerRows) ListVault(
	_ context.Context, _ string, _ string,
) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

var _ = ginkgo.Describe("managerLauncherOwn", func() {
	ginkgo.It("reads the subject row's manager_launcher from the client", func() {
		opener := &openTabOpener{vaultAPI: fakeManagerRows{rows: []VaultAPIRow{{
			Title: "A Goal", Vault: "v", ManagerLauncher: "cc-own",
		}}}}
		own, err := opener.managerLauncherOwn(context.Background(), OpenTabRequest{
			Kind: OpenKindGoal, Subject: "A Goal", Vault: Vault{Name: "v"},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(own).To(gomega.Equal("cc-own"))
	})

	ginkgo.It("fails closed on a vault-api outage", func() {
		opener := &openTabOpener{vaultAPI: fakeManagerRows{err: ErrVaultAPIUnavailable}}
		own, err := opener.managerLauncherOwn(context.Background(), OpenTabRequest{
			Kind: OpenKindGoal, Subject: "A Goal", Vault: Vault{Name: "v"},
		})
		gomega.Expect(err).To(gomega.MatchError(ErrVaultAPIUnavailable))
		gomega.Expect(own).To(gomega.BeEmpty())
	})
})
