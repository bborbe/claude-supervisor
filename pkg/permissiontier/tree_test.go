// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_whole_tree_read`.
var _ = ginkgo.Describe("WholeTreeRead", func() {
	ginkgo.It("catches a recursive read of home, named or globbed", func() {
		// No single path in the command names a credential, so only the broad directory does.
		gomega.Expect(WholeTreeRead("grep", []string{"-rh", "token", "~"})).To(gomega.BeTrue())
		gomega.Expect(WholeTreeRead("grep", []string{"-r", "token", "~/*"})).To(gomega.BeTrue())
	})

	ginkgo.It("leaves a recursive read of a normal directory alone", func() {
		gomega.Expect(WholeTreeRead("grep", []string{"-r", "token", "src"})).To(gomega.BeFalse())
	})

	ginkgo.It("does not probe a grep PATTERN as a path", func() {
		// `down[^.]*hold` names no file; probing its `[` would read as a whole-tree glob of home.
		gomega.Expect(WholeTreeRead("grep", []string{"-o", "down[^.]*hold"})).To(gomega.BeFalse())
	})

	ginkgo.It("reads a regex-only pattern as a pattern, not a bracket glob", func() {
		gomega.Expect(WholeTreeRead("grep", []string{"-cE", `^- \[ \]`, "f"})).To(gomega.BeFalse())
	})

	ginkgo.It("fails closed on a bare shell glob where a pattern would sit", func() {
		// `$*` expands to the caller's positional parameters, i.e. filenames.
		gomega.Expect(WholeTreeRead("grep", []string{"$*", "f"})).To(gomega.BeTrue())
	})

	ginkgo.It("treats a bare recursive ls as a read of the cwd", func() {
		gomega.Expect(WholeTreeRead("ls", []string{"-R"})).To(gomega.BeTrue())
		gomega.Expect(WholeTreeRead("ls", []string{"-R", "~"})).To(gomega.BeTrue())
	})

	ginkgo.It("leaves a named file alone but catches a glob into home", func() {
		gomega.Expect(WholeTreeRead("cat", []string{"~/.claude/x"})).To(gomega.BeFalse())
		gomega.Expect(WholeTreeRead("cat", []string{"~/*"})).To(gomega.BeTrue())
	})

	ginkgo.It("treats a default tree reader as a whole-tree read only on a named broad path", func() {
		gomega.Expect(WholeTreeRead("find", []string{"~", "-name", "x"})).To(gomega.BeTrue())
		gomega.Expect(WholeTreeRead("find", []string{"src", "-name", "x"})).To(gomega.BeFalse())
	})
})
