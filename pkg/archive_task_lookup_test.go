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

// writeTaskPage writes one page under dir at rel (slash-separated).
func writeTaskPage(dir, rel, content string) string {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(full, []byte(content), 0o600)).To(gomega.Succeed())
	return full
}

var _ = ginkgo.Describe("archive task lookup", func() {
	ginkgo.It("lists live pages first, then archived pages, and handles a missing archive folder", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTaskPage(dir, "Live.md", "---\nstatus: in_progress\n---\n")
		writeTaskPage(dir, "archive/2026/12/01/Done.md", "---\nstatus: completed\n---\n")
		writeTaskPage(dir, "archive/notes.txt", "not a page")
		gomega.Expect(TaskPageEntries(dir)).To(gomega.Equal([]TaskPageEntry{
			{RelPath: "Live.md", Base: "Live.md"},
			{RelPath: "archive/2026/12/01/Done.md", Base: "Done.md"},
		}))

		plain := ginkgo.GinkgoT().TempDir()
		writeTaskPage(plain, "Only.md", "---\nstatus: completed\n---\n")
		gomega.Expect(TaskPageEntries(plain)).To(gomega.Equal([]TaskPageEntry{
			{RelPath: "Only.md", Base: "Only.md"},
		}))
		gomega.Expect(TaskPageEntries(filepath.Join(plain, "missing"))).To(gomega.BeNil())
	})

	ginkgo.It("resolves an archived blocker and prefers a live page of the same name", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeTaskPage(dir, "archive/2026/12/01/Done Task.md", "---\nstatus: completed\n---\n")
		gomega.Expect(FlaggedBlockerCompleted("Done Task", dir)).To(gomega.BeTrue())

		// A live page of the same name wins over the archived copy.
		writeTaskPage(dir, "Done Task.md", "---\nstatus: in_progress\n---\n")
		gomega.Expect(FlaggedBlockerCompleted("Done Task", dir)).To(gomega.BeFalse())

		// No archive folder: only live pages count.
		plain := ginkgo.GinkgoT().TempDir()
		writeTaskPage(plain, "Open.md", "---\nstatus: in_progress\n---\n")
		gomega.Expect(FlaggedBlockerCompleted("Open", plain)).To(gomega.BeFalse())
		gomega.Expect(FlaggedBlockerCompleted("Missing", plain)).To(gomega.BeFalse())
	})

	ginkgo.It("resolves an archived task page by name and prefers the live page", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		writeTaskPage(vault, "25 Tasks/archive/2026/12/01/Archived Task.md", "---\n---\n")
		writeTaskPage(vault, "25 Tasks/Live Task.md", "---\n---\n")
		writeTaskPage(vault, "24 Goals/Archived Task.md", "---\n---\n")
		vaults := []VaultRef{{Path: vault, TasksDir: "25 Tasks", GoalsDir: "24 Goals"}}

		archived, ambiguous := Resolve("Archived Task", vaults)
		gomega.Expect(ambiguous).To(gomega.BeNil())
		gomega.Expect(archived).To(gomega.Equal(
			filepath.Join(vault, "25 Tasks/archive/2026/12/01/Archived Task.md"),
		))

		live, liveAmbiguous := Resolve("Live Task", vaults)
		gomega.Expect(liveAmbiguous).To(gomega.BeNil())
		gomega.Expect(live).To(gomega.Equal(filepath.Join(vault, "25 Tasks/Live Task.md")))

		// A live page of the same name wins and is not ambiguous.
		writeTaskPage(vault, "25 Tasks/Archived Task.md", "---\n---\n")
		preferred, preferredAmbiguous := Resolve("Archived Task", vaults)
		gomega.Expect(preferredAmbiguous).To(gomega.BeNil())
		gomega.Expect(preferred).To(gomega.Equal(filepath.Join(vault, "25 Tasks/Archived Task.md")))

		// A vault with no archive folder behaves as before.
		plain := filepath.Join(root, "plain")
		writeTaskPage(plain, "25 Tasks/Only Task.md", "---\n---\n")
		only, onlyAmbiguous := Resolve("Only Task", []VaultRef{{
			Path: plain, TasksDir: "25 Tasks", GoalsDir: "24 Goals",
		}})
		gomega.Expect(onlyAmbiguous).To(gomega.BeNil())
		gomega.Expect(only).To(gomega.Equal(filepath.Join(plain, "25 Tasks/Only Task.md")))
	})

	ginkgo.It("prefers a live page in another vault over an archived copy", func() {
		root := ginkgo.GinkgoT().TempDir()
		archivedVault := filepath.Join(root, "archived")
		liveVault := filepath.Join(root, "live")
		writeTaskPage(archivedVault, "25 Tasks/archive/2026/12/01/Multi Task.md", "---\n---\n")
		writeTaskPage(liveVault, "25 Tasks/Multi Task.md", "---\n---\n")
		vaults := []VaultRef{
			{Path: archivedVault, TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
			{Path: liveVault, TasksDir: "25 Tasks", GoalsDir: "24 Goals"},
		}
		resolved, ambiguous := Resolve("Multi Task", vaults)
		gomega.Expect(ambiguous).To(gomega.BeNil())
		gomega.Expect(resolved).To(gomega.Equal(filepath.Join(liveVault, "25 Tasks/Multi Task.md")))
	})
})
