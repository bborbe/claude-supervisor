// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("in-process fleet check", func() {
	ginkgo.It("passes the tick's verdict and code through", func() {
		check := newFleetCheck(func(context.Context) (string, int) { return "ok\n", 0 })
		out, code, err := check(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out).To(gomega.Equal("ok\n"))
		gomega.Expect(code).To(gomega.Equal(0))
	})

	ginkgo.It("converts a panic into an error", func() {
		check := newFleetCheck(func(context.Context) (string, int) { panic("boom") })
		_, _, err := check(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("fleet-keeper panic: boom"))
	})

	ginkgo.It("runs nothing when the context is already done", func() {
		ran := false
		check := newFleetCheck(func(context.Context) (string, int) { ran = true; return "", 0 })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err := check(ctx)
		gomega.Expect(err).To(gomega.MatchError(context.Canceled))
		gomega.Expect(ran).To(gomega.BeFalse())
	})
})
