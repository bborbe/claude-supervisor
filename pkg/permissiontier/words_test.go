// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from Python's `shlex.split(c, comments=False,
// posix=True)` — the exact call `segment_words` makes.
var _ = ginkgo.Describe("splitWords", func() {
	ginkgo.It("splits on whitespace", func() {
		got, err := splitWords("ls -la")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal([]string{"ls", "-la"}))
	})

	ginkgo.It("collapses a run of spaces", func() {
		got, err := splitWords("echo a  b")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal([]string{"echo", "a", "b"}))
	})

	ginkgo.It("keeps a quoted span whole in either quote style", func() {
		for _, cmd := range []string{"echo 'a b'", `echo "a b"`} {
			got, err := splitWords(cmd)
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), cmd)
			gomega.Expect(got).To(gomega.Equal([]string{"echo", "a b"}), cmd)
		}
	})

	ginkgo.It("lets a backslash escape a space outside quotes", func() {
		got, err := splitWords(`echo a\ b`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal([]string{"echo", "a b"}))
	})

	ginkgo.It("joins adjacent quoted spans into one word", func() {
		got, err := splitWords("echo 'it''s'")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal([]string{"echo", "its"}))
	})

	ginkgo.It("lets a backslash escape a double quote inside double quotes", func() {
		got, err := splitWords(`echo "a\"b"`)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal([]string{"echo", `a"b`}))
	})

	ginkgo.It("keeps an empty quoted word rather than dropping it", func() {
		for _, cmd := range []string{"echo ''", `echo ""`} {
			got, err := splitWords(cmd)
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), cmd)
			gomega.Expect(got).To(gomega.Equal([]string{"echo", ""}), cmd)
		}
	})

	ginkgo.It("refuses an unterminated quote rather than guessing", func() {
		for _, cmd := range []string{"echo 'a", `echo "a`} {
			_, err := splitWords(cmd)
			gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue(), cmd)
		}
	})

	ginkgo.It("refuses a trailing backslash", func() {
		_, err := splitWords(`echo a\`)
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})
})
