// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured by running `scripts/permission-tier.py`'s `lex`,
// before this port.
var _ = ginkgo.Describe("Lex", func() {
	ginkgo.It("leaves a single command whole", func() {
		got, err := Lex("ls -la")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"ls -la"}))
	})

	ginkgo.It("splits on every separator and drops the separators themselves", func() {
		got, err := Lex("a && b; c | d")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"a", "b", "c", "d"}))
	})

	ginkgo.It("marks substitutions in the segment stream and collects their bodies", func() {
		got, err := Lex("echo $(x) `y`")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"echo $__SUBST__ $__SUBST__"}))
		gomega.Expect(got.Nested).To(gomega.Equal([]string{"x", "y"}))
	})

	ginkgo.It("reads a heredoc body and the segment it feeds", func() {
		got, err := Lex("cat <<EOF\nhi\nEOF")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"cat"}))
		gomega.Expect(got.Heredocs).To(gomega.Equal([]Heredoc{{Body: "hi", Segment: 0}}))
	})

	ginkgo.It("keeps a redirection's ampersand inside its segment", func() {
		got, err := Lex("echo 2>&1 | cat")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"echo 2>&1", "cat"}))
	})

	ginkgo.It("drops a word-start comment", func() {
		got, err := Lex("x # comment\ny")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"x", "y"}))
	})

	ginkgo.It("refuses ANSI-C quoting, which would hide a subcommand", func() {
		_, err := Lex("git $'push'")
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})

	ginkgo.It("treats arithmetic as a substitution with no nested command", func() {
		got, err := Lex("echo $((1+2))")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"echo $__SUBST__"}))
		gomega.Expect(got.Nested).To(gomega.BeEmpty())
	})

	ginkgo.It("marks a here-string so the classifier reads it off the parse", func() {
		got, err := Lex("grep x <<< 'y'")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got.Segments).To(gomega.Equal([]string{"grep x __HERESTRING__  'y'"}))
	})

	ginkgo.It("never splits inside quotes", func() {
		for _, cmd := range []string{"echo 'a|b'", `echo "a|b"`} {
			got, err := Lex(cmd)
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), cmd)
			gomega.Expect(got.Segments).To(gomega.Equal([]string{cmd}), cmd)
		}
	})

	ginkgo.It("refuses an unterminated heredoc rather than guessing where it ends", func() {
		_, err := Lex("cat <<EOF\nhi")
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})
})
