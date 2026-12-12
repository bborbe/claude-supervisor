// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	stderrors "errors"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestPermissionTier(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "permission-tier suite")
}

// The expectations below were captured from `scripts/permission-tier.py`'s `_read_balanced`
// at `i = 1`, before this port:
//
//	'(a(b)c)'   -> ('a(b)c', 7)
//	'("x)y")'   -> ('"x)y"', 7)      a double quote protects the closer
//	'(`a)b`)'   -> ('`a', 4)         a backtick protects it too
//	"(a'b)c'"   -> Unverifiable: unterminated () group
//	'(a'        -> Unverifiable: unterminated () group
//	'(\\()'     -> ('\\(', 4)
var _ = ginkgo.Describe("readBalanced", func() {
	read := func(s string) (string, int, error) { return readBalanced(s, 1, '(', ')') }

	ginkgo.It("takes a nested group whole", func() {
		inner, next, err := read("(a(b)c)")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(inner).To(gomega.Equal("a(b)c"))
		gomega.Expect(next).To(gomega.Equal(7))
	})

	ginkgo.It("lets a double quote protect the closer", func() {
		inner, next, err := read(`("x)y")`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(inner).To(gomega.Equal(`"x)y"`))
		gomega.Expect(next).To(gomega.Equal(7))
	})

	ginkgo.It("lets a backtick protect the closer", func() {
		inner, next, err := read("(`a)b`)")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(inner).To(gomega.Equal("`a"))
		gomega.Expect(next).To(gomega.Equal(4))
	})

	ginkgo.It("treats an escaped opener as text", func() {
		inner, next, err := read(`(\()`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(inner).To(gomega.Equal(`\(`))
		gomega.Expect(next).To(gomega.Equal(4))
	})

	ginkgo.It("refuses a quote that swallows the closer, rather than guessing", func() {
		_, _, err := read("(a'b)c'")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
		gomega.Expect(err.Error()).To(gomega.Equal(
			"command cannot be fully taken apart: unterminated () group"))
	})

	ginkgo.It("refuses an unterminated group", func() {
		_, _, err := read("(a")
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("nestedInDouble", func() {
	ginkgo.It("collects substitutions, backticks and arithmetic embeddings in order", func() {
		src := "$(a) `b` $((1+$(c)))"
		nested, err := nestedInDouble(src, 0, len(src))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(nested).To(gomega.Equal([]string{"a", "b", "c"}))
	})

	ginkgo.It("refuses an unterminated substitution inside quotes", func() {
		_, err := nestedInDouble("$(a", 0, 3)
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})
})
