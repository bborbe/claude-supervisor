// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ManagerLauncherResolve", func() {
	var dir string
	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
	})
	write := func(name string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755)).To(gomega.Succeed())
		return path
	}
	writePage := func(body string) string {
		path := filepath.Join(dir, "goal.md")
		gomega.Expect(os.WriteFile(path, []byte("---\n"+body+"\n---\n"), 0o644)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("prefers the subject page's manager_launcher and reports source subject", func() {
		write("cc-own")
		page := writePage("manager_launcher: cc-own")
		launcher := write("cc-mgr")

		name, source := ManagerLauncherResolve(launcher, page, "manager-default")

		gomega.Expect(name).To(gomega.Equal(filepath.Join(dir, "cc-own")))
		gomega.Expect(source).To(gomega.Equal("subject"))
	})

	ginkgo.It("uses the handed-in launcher with source manager-default", func() {
		launcher := write("cc-mgr")
		page := writePage("title: G")

		name, source := ManagerLauncherResolve(launcher, page, "manager-default")

		gomega.Expect(name).To(gomega.Equal(launcher))
		gomega.Expect(source).To(gomega.Equal("manager-default"))
	})

	ginkgo.It("prefers the -claude sibling on the vault compatibility rung", func() {
		launcher := write("cc-private")
		sibling := write("cc-private-claude")

		name, source := ManagerLauncherResolve(launcher, "", "vault")

		gomega.Expect(name).To(gomega.Equal(sibling))
		gomega.Expect(source).To(gomega.Equal("claude-sibling"))
	})

	ginkgo.It("falls back to the vault launcher when no sibling exists", func() {
		launcher := write("cc-private")

		name, source := ManagerLauncherResolve(launcher, "", "vault")

		gomega.Expect(name).To(gomega.Equal(launcher))
		gomega.Expect(source).To(gomega.Equal("vault"))
	})

	ginkgo.It("refuses a missing launcher with its source", func() {
		name, reason := ManagerLauncherResolve("/nonexistent/missing", "", "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("launcher /nonexistent/missing (manager-default) does not exist"))
	})

	ginkgo.It("refuses an unsafe launcher", func() {
		name, reason := ManagerLauncherResolve("../cc-mgr", "", "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("manager launcher '../cc-mgr' is not a plain script name or path"))
	})

	ginkgo.It("refuses an unsafe page manager_launcher", func() {
		page := writePage("manager_launcher: ../cc-own")
		launcher := write("cc-mgr")

		name, reason := ManagerLauncherResolve(launcher, page, "manager-default")

		gomega.Expect(name).To(gomega.Equal(""))
		gomega.Expect(reason).To(gomega.Equal("manager_launcher '../cc-own' is not a plain script name or path"))
	})
})
