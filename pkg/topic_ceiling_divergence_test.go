// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The topic ceiling's page test moved from a directory scan to the vault index,
// so what used to be asserted against a temp directory is now asserted against
// rows. The three cases that mattered are kept, restated against the new source:
// the answer is the index's, the comparison is case-insensitive, and an
// unreadable index is an ERROR rather than "no page".
var _ = ginkgo.Describe("topic ceiling page test", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("answers from the index, not from a page on disk", func() {
		found, err := topicPageExists(ctx, topicRows("v", "T"), "v", "T")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
	})

	ginkgo.It("matches the title case-insensitively, as the script did", func() {
		found, err := topicPageExists(ctx, topicRows("v", "My Topic"), "v", "my topic")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeTrue())
	})

	ginkgo.It("reports an unlisted subject as no page, never as an error", func() {
		found, err := topicPageExists(ctx, &fakeVaultTaskRows{}, "v", "T")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("reports an unreadable index as an error, never as no page", func() {
		found, err := topicPageExists(
			ctx, &fakeVaultTaskRows{err: ErrVaultAPIUnavailable}, "v", "T",
		)
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
