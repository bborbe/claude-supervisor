// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_files`.
var _ = ginkgo.Describe("FilesForm", func() {
	ginkgo.It("lets an rm inside /tmp through", func() {
		gomega.Expect(FilesForm([]string{"rm", "-rf", "/tmp/x"})).To(gomega.BeEmpty())
		gomega.Expect(FilesForm([]string{"rm", "-rf", "/private/tmp/y"})).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an rm outside /tmp, or with no target", func() {
		gomega.Expect(FilesForm([]string{"rm", "-rf", "/"})).To(gomega.Equal("irreversible-delete"))
		gomega.Expect(FilesForm([]string{"rm", "-rf"})).To(gomega.Equal("irreversible-delete"))
	})

	ginkgo.It("refuses an rm whose /tmp target can escape", func() {
		// `rm -r /tmp/$X` expands to anything; `..` walks out.
		gomega.Expect(FilesForm([]string{"rm", "-rf", "/tmp/$X"})).
			To(gomega.Equal("irreversible-delete"))
		gomega.Expect(FilesForm([]string{"rm", "-rf", "/tmp/../etc"})).
			To(gomega.Equal("irreversible-delete"))
	})

	ginkgo.It("refuses a destructive command outright", func() {
		gomega.Expect(FilesForm([]string{"shred", "x"})).To(gomega.Equal("irreversible-delete"))
	})

	ginkgo.It("refuses find -delete", func() {
		gomega.Expect(FilesForm([]string{"find", ".", "-delete"})).
			To(gomega.Equal("irreversible-delete"))
	})

	ginkgo.It("refuses a whole-tree read as secret", func() {
		gomega.Expect(FilesForm([]string{"grep", "-rh", "token", "~"})).To(gomega.Equal("secret"))
	})

	ginkgo.It("refuses a bare ~/.claude operand, but not a cd into it", func() {
		// `cd` changes directory rather than reading one.
		gomega.Expect(FilesForm([]string{"cd", "~/.claude"})).To(gomega.BeEmpty())
	})

	ginkgo.It("does not read a git -C operand as a read of that directory", func() {
		gomega.Expect(FilesForm([]string{"git", "-C", "~/.claude", "branch", "-r"})).
			To(gomega.BeEmpty())
	})

	ginkgo.It("leaves an ordinary read alone", func() {
		gomega.Expect(FilesForm([]string{"cat", "README.md"})).To(gomega.BeEmpty())
	})
})
