// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("scanVaultTasks", func() {
	// A pass keeps its snapshot for its whole duration, so a body retained here
	// is retained for the pass. At ~1,900 pages a full parse held 225 MB live and
	// drove gcBgMarkWorker to 75 % of the daemon's CPU (measured 2026-12-11), so
	// the scan reads the frontmatter and tracked reads a body only for the pages
	// one subject admits.
	It("keeps the frontmatter only, and reads a body only for a tracked page", func() {
		vault := GinkgoT().TempDir()
		tasksDir := filepath.Join(vault, "25 Tasks")
		Expect(os.MkdirAll(tasksDir, 0o755)).To(Succeed())
		page := filepath.Join(tasksDir, "A Task.md")
		Expect(os.WriteFile(page, []byte(
			"---\nstatus: next\nphase: todo\n---\n\n# Progress\n\n- did a thing\n",
		), 0o644)).To(Succeed())

		reads := NewSharedReads(diskTaskSource{})
		scan, err := reads.scanVaultTasks(context.Background(), vault)
		Expect(err).To(BeNil())
		Expect(scan.pages).To(HaveLen(1))
		Expect(scan.pages[0].task.Name).To(Equal("A Task"))
		Expect(scan.pages[0].task.ProgressHash).To(BeEmpty(),
			"the snapshot must not retain a body")
		Expect(scan.pages[0].task.Met).To(BeEmpty(),
			"the snapshot must not retain a body")

		tracked, err := reads.tracked(context.Background(), vault, scan, []string{"A Task"})
		Expect(err).To(BeNil())
		Expect(tracked).To(HaveLen(1))
		Expect(tracked[0].ProgressHash).ToNot(BeEmpty(),
			"a tracked page is still read in full")
	})

	It("drops a page that is not admitted without reading its body", func() {
		vault := GinkgoT().TempDir()
		tasksDir := filepath.Join(vault, "25 Tasks")
		Expect(os.MkdirAll(tasksDir, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(tasksDir, "Other.md"), []byte(
			"---\nstatus: next\nphase: todo\n---\n\n# Progress\n\n- not mine\n",
		), 0o644)).To(Succeed())

		reads := NewSharedReads(diskTaskSource{})
		scan, err := reads.scanVaultTasks(context.Background(), vault)
		Expect(err).To(BeNil())

		tracked, err := reads.tracked(context.Background(), vault, scan, []string{"A Task"})
		Expect(err).To(BeNil())
		Expect(tracked).To(BeEmpty())
	})
})
