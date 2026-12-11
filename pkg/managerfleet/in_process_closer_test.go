// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("the in-process closer", func() {
	// The contract SessionCloser sets: a refusal is a token plus a sentence and a
	// nil error; only a closer that could not RUN returns an error.
	ginkgo.It("reports an unwired close as a refusal, not an error", func() {
		closer := managerfleet.NewInProcessCloser(managerfleet.CloseDeps{})

		refusal, detail, err := closer.Close(context.Background(), "sid")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(refusal).To(gomega.Equal(managerfleet.TokenNotWired))
		gomega.Expect(detail).NotTo(gomega.BeEmpty())
	})
})
