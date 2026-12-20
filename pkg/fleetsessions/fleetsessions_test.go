// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetsessions_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

func TestFleetSessions(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Fleet Sessions Suite")
}

// writePage writes one vault page.
func writePage(dir, name, body string) {
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("BuildTaskIndex", func() {
	ginkgo.It("indexes a stamped task and reads its state", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "private-personal")
		writePage(filepath.Join(vault, "25 Tasks"), "Ship the Thing.md", `---
status: in_progress
phase: execution
claude_session_id: 589ae29d-8ae3-4007-9c0b-65f11ff3355d
defer_date: "2026-12-11"
---

# Tasks
- [ ] one
- [/] two
- [x] three
`)

		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{filepath.Join(root, "private-personal"): {"25 Tasks"}},
		})

		sid := "589ae29d-8ae3-4007-9c0b-65f11ff3355d"
		gomega.Expect(index.Titles[sid]).To(gomega.Equal([]string{"Ship the Thing"}))
		meta := index.Meta[sid]
		gomega.Expect(meta.Title).To(gomega.Equal("Ship the Thing"))
		gomega.Expect(meta.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(meta.Phase).To(gomega.Equal("execution"))
		gomega.Expect(meta.DeferDate).To(gomega.Equal("2026-12-11"))
		gomega.Expect(meta.OpenBoxes).To(gomega.Equal(2))
	})

	ginkgo.It("keeps the first stamped page's meta and lists every title", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "v")
		sid := "589ae29d-8ae3-4007-9c0b-65f11ff3355d"
		// The task folder is walked before the goals folder, so the task anchors.
		writePage(filepath.Join(vault, "25 Tasks"), "A Task.md", "status: in_progress\nclaude_session_id: "+sid+"\n")
		writePage(filepath.Join(vault, "24 Goals"), "A Goal.md", "status: in_progress\nclaude_session_id: "+sid+"\n")

		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{filepath.Join(root, "v"): {"25 Tasks", "24 Goals"}},
		})

		gomega.Expect(index.Titles[sid]).To(gomega.Equal([]string{"A Task", "A Goal"}))
		gomega.Expect(index.Meta[sid].Title).To(gomega.Equal("A Task"))
	})

	ginkgo.It("ignores an unstamped page", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "v")
		writePage(filepath.Join(vault, "25 Tasks"), "No Stamp.md", "---\nstatus: next\n---\n")
		writePage(filepath.Join(vault, "25 Tasks"), "Stamped.md", "claude_session_id: 11111111-2222-3333-4444-555555555555\n")

		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{filepath.Join(root, "v"): {"25 Tasks"}},
		})

		gomega.Expect(index.Titles).To(gomega.HaveLen(1))
		gomega.Expect(index.Meta).To(gomega.HaveKey("11111111-2222-3333-4444-555555555555"))
	})

	ginkgo.It("finds a stamp past the head window only by reading the whole page", func() {
		// The stamp sits at the head, but the state fields are far down: the walk must
		// have the full text, not just the head, for them to be read.
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "v")
		body := "claude_session_id: 11111111-2222-3333-4444-555555555555\n" +
			strings.Repeat("\n", 2000) + "status: completed\n"
		writePage(filepath.Join(vault, "25 Tasks"), "Long.md", body)

		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{filepath.Join(root, "v"): {"25 Tasks"}},
		})

		gomega.Expect(index.Meta["11111111-2222-3333-4444-555555555555"].Status).To(gomega.Equal("completed"))
	})

	ginkgo.It("degrades to an empty index when the vault root is absent", func() {
		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: filepath.Join(ginkgo.GinkgoT().TempDir(), "absent"),
		})
		gomega.Expect(index.Titles).To(gomega.BeEmpty())
		gomega.Expect(index.Meta).To(gomega.BeEmpty())
	})

	// The bulk directory scan reports a symlink without its target's size, so the
	// walk must follow the link with os.Stat exactly as the per-entry path does:
	// a symlinked page is indexed under its target's stamp, and a directory named
	// like a page is skipped rather than read.
	ginkgo.It("follows a symlinked page and skips a directory named like a page", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "v")
		tasks := filepath.Join(vault, "25 Tasks")
		writePage(filepath.Join(root, "elsewhere"), "Real.md",
			"claude_session_id: 11111111-2222-3333-4444-555555555555\nstatus: in_progress\n")
		gomega.Expect(os.MkdirAll(tasks, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.Symlink(
			filepath.Join(root, "elsewhere", "Real.md"),
			filepath.Join(tasks, "Linked.md"),
		)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(tasks, "Dir.md"), 0o750)).To(gomega.Succeed())

		index := fleetsessions.BuildTaskIndex(context.Background(), fleetsessions.Config{
			ObsidianDir: root,
			VaultDirs:   map[string][]string{vault: {"25 Tasks"}},
		})

		sid := "11111111-2222-3333-4444-555555555555"
		gomega.Expect(index.Titles[sid]).To(gomega.Equal([]string{"Linked"}))
		gomega.Expect(index.Meta[sid].Status).To(gomega.Equal("in_progress"))
	})
})

var _ = ginkgo.Describe("HumanAge", func() {
	ginkgo.It("formats each band", func() {
		gomega.Expect(fleetsessions.HumanAge(30)).To(gomega.Equal("30s ago"))
		gomega.Expect(fleetsessions.HumanAge(120)).To(gomega.Equal("2m ago"))
		gomega.Expect(fleetsessions.HumanAge(7200)).To(gomega.Equal("2h ago"))
		gomega.Expect(fleetsessions.HumanAge(259200)).To(gomega.Equal("3d ago"))
	})
})
