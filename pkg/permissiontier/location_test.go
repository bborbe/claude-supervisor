// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s
// `_non_location_operands`.
var _ = ginkgo.Describe("NonLocationOperands", func() {
	ginkgo.It("strips git's global location option and the directory it names", func() {
		gomega.Expect(NonLocationOperands([]string{"git", "-C", "~/.claude", "branch", "-r"})).
			To(gomega.Equal([]string{"branch", "-r"}))
	})

	ginkgo.It("strips the glued --git-dir form", func() {
		gomega.Expect(NonLocationOperands([]string{"git", "--git-dir=~/.claude", "log"})).
			To(gomega.Equal([]string{"log"}))
	})

	ginkgo.It("keeps a -C that appears AFTER the subcommand", func() {
		// `git diff -C ~/.claude` names a path; stripping it there would swallow a real operand.
		gomega.Expect(NonLocationOperands([]string{"git", "diff", "-C", "~/.claude"})).
			To(gomega.Equal([]string{"diff", "-C", "~/.claude"}))
	})

	ginkgo.It("does not read past the end on a trailing value option", func() {
		gomega.Expect(NonLocationOperands([]string{"git", "-c"})).
			To(gomega.Equal([]string{"-c"}))
	})

	ginkgo.It("passes a non-git command's operands through unchanged", func() {
		gomega.Expect(NonLocationOperands([]string{"ls", "-la"})).
			To(gomega.Equal([]string{"-la"}))
	})
})
