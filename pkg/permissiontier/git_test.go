// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_git_sub` and
// `_tag_read_only`.
var _ = ginkgo.Describe("GitSub", func() {
	ginkgo.It("returns the subcommand", func() {
		sub, args, ok := GitSub([]string{"git", "status"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(sub).To(gomega.Equal("status"))
		gomega.Expect(args).To(gomega.BeEmpty())
	})

	ginkgo.It("skips a global option and its value", func() {
		for _, argv := range [][]string{
			{"git", "-C", "/tmp", "status"},
			{"git", "-c", "x=y", "log"},
		} {
			sub, _, ok := GitSub(argv)
			gomega.Expect(ok).To(gomega.BeTrue(), argv)
			gomega.Expect(sub).To(gomega.BeElementOf([]string{"status", "log"}), argv)
		}
	})

	ginkgo.It("keeps a subcommand's own arguments", func() {
		sub, args, _ := GitSub([]string{"git", "tag", "--contains", "abc"})
		gomega.Expect(sub).To(gomega.Equal("tag"))
		gomega.Expect(args).To(gomega.Equal([]string{"--contains", "abc"}))
	})

	ginkgo.It("is not a git call when it is not git, or has no subcommand", func() {
		for _, argv := range [][]string{{"ls"}, {"git"}} {
			_, _, ok := GitSub(argv)
			gomega.Expect(ok).To(gomega.BeFalse(), argv)
		}
	})
})

var _ = ginkgo.Describe("TagReadOnly", func() {
	ginkgo.It("reads a listing or verify as read-only", func() {
		for _, args := range [][]string{{"--contains", "abc"}, {"-l", "v*"}, {}} {
			gomega.Expect(TagReadOnly(args)).To(gomega.BeTrue(), args)
		}
	})

	ginkgo.It("does not let a decorating modifier make a create read-only", func() {
		// `git tag --sort=-creatordate v8` and `--ignore-case v9` each CREATE the tag.
		for _, args := range [][]string{{"v9"}, {"--sort=-creatordate", "v8"}, {"--ignore-case", "v9"}} {
			gomega.Expect(TagReadOnly(args)).To(gomega.BeFalse(), args)
		}
	})
})
