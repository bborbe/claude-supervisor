// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingSubjectSource is a SubjectSource the page-memo specs count calls on.
type countingSubjectSource struct {
	pages     map[string]PageDocument
	missing   map[string]bool
	err       error
	pageCalls int
	listCalls int
}

func (s *countingSubjectSource) ListSubjects(
	_ context.Context,
	_, _ string,
) ([]string, error) {
	s.listCalls++
	return []string{"a"}, nil
}

func (s *countingSubjectSource) Page(
	_ context.Context,
	_, relPath string,
) (PageDocument, bool, error) {
	s.pageCalls++
	if s.err != nil {
		return PageDocument{}, false, s.err
	}
	if s.missing[relPath] {
		return PageDocument{}, false, nil
	}
	doc, ok := s.pages[relPath]
	return doc, ok, nil
}

var _ = ginkgo.Describe("pageMemo", func() {
	ctx := context.Background()
	const relPath = "24 Goals/A Goal.md"

	newSource := func() *countingSubjectSource {
		return &countingSubjectSource{pages: map[string]PageDocument{
			relPath: {Status: "in_progress", Body: "## Success Criteria\n- [ ] x\n"},
		}}
	}

	ginkgo.It("reads a page once per pass and serves the memo afterwards", func() {
		source := newSource()
		memo := newPageMemo(source)

		first, found, err := memo.Page(ctx, "/vault", relPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())

		second, found, err := memo.Page(ctx, "/vault", relPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())

		gomega.Expect(source.pageCalls).To(gomega.Equal(1))
		gomega.Expect(second).To(gomega.Equal(first))
	})

	ginkgo.It("memoizes a missing page without asking again", func() {
		source := newSource()
		source.missing = map[string]bool{"24 Goals/Missing.md": true}
		memo := newPageMemo(source)

		for range 2 {
			_, found, err := memo.Page(ctx, "/vault", "24 Goals/Missing.md")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(found).To(gomega.BeFalse())
		}
		gomega.Expect(source.pageCalls).To(gomega.Equal(1))
	})

	ginkgo.It("never memoizes an error", func() {
		source := newSource()
		source.err = stderrors.New("index down")
		memo := newPageMemo(source)

		_, _, err := memo.Page(ctx, "/vault", relPath)
		gomega.Expect(err).To(gomega.HaveOccurred())

		source.err = nil
		doc, found, err := memo.Page(ctx, "/vault", relPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(doc.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(source.pageCalls).To(gomega.Equal(2))
	})

	ginkgo.It("memoizes ListSubjects per vault and kind", func() {
		source := newSource()
		memo := newPageMemo(source)

		for range 2 {
			names, err := memo.ListSubjects(ctx, "/vault", SubjectKindGoal)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.Equal([]string{"a"}))
		}
		_, err := memo.ListSubjects(ctx, "/vault", SubjectKindTopic)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(source.listCalls).To(gomega.Equal(2), "one call per kind, not per subject")
	})

	ginkgo.It("returns nil for a nil source, leaving the read disabled", func() {
		gomega.Expect(newPageMemo(nil)).To(gomega.BeNil())
	})
})
