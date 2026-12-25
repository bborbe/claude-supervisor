// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("archive task rows", func() {
	ginkgo.It("reads archived task pages after the live pages and handles a missing archive folder", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writePage := func(root, rel, content string) {
			full := filepath.Join(root, filepath.FromSlash(rel))
			gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(full, []byte(content), 0o600)).To(gomega.Succeed())
		}
		writePage(dir, "Live.md", "---\nstatus: in_progress\n---\nbody")
		writePage(dir, "archive/2026/12/01/Done.md", "---\nstatus: completed\n---\nbody")

		rows, err := readTaskRows(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].entry).To(gomega.Equal("Live.md"))
		gomega.Expect(rows[1].entry).To(gomega.Equal("Done.md"))
		gomega.Expect(rows[1].fm).NotTo(gomega.BeNil())

		// No archive folder: the live rows only, as before.
		plain := ginkgo.GinkgoT().TempDir()
		writePage(plain, "Only.md", "---\nstatus: completed\n---\nbody")
		plainRows, plainErr := readTaskRows(plain)
		gomega.Expect(plainErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(plainRows).To(gomega.HaveLen(1))
		gomega.Expect(plainRows[0].entry).To(gomega.Equal("Only.md"))

		// An unreadable tasks dir keeps the Python OSError shape.
		_, missingErr := readTaskRows(filepath.Join(plain, "missing"))
		gomega.Expect(missingErr).To(gomega.HaveOccurred())
	})
})
