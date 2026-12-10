// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("in-process manager-liveness invoker", func() {
	ginkgo.It("passes the run's output and code through", func() {
		invoke := newManagerLivenessInvoker(func(context.Context, []string) (string, string, int) {
			return "out", "err", 10
		})
		out, errOut, code, err := invoke(context.Background(), "--check")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out).To(gomega.Equal("out"))
		gomega.Expect(errOut).To(gomega.Equal("err"))
		gomega.Expect(code).To(gomega.Equal(10))
	})

	ginkgo.It("converts a panic into an error", func() {
		invoke := newManagerLivenessInvoker(func(context.Context, []string) (string, string, int) {
			panic("boom")
		})
		_, _, _, err := invoke(context.Background(), "--check")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("manager-liveness panic: boom"))
	})

	ginkgo.It("runs nothing when the context is already done", func() {
		ran := false
		invoke := newManagerLivenessInvoker(func(context.Context, []string) (string, string, int) {
			ran = true
			return "", "", 0
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, _, err := invoke(ctx, "--check")
		gomega.Expect(err).To(gomega.MatchError(context.Canceled))
		gomega.Expect(ran).To(gomega.BeFalse())
	})

	ginkgo.It("returns the context error when the context ends during the run", func() {
		ctx, cancel := context.WithCancel(context.Background())
		invoke := newManagerLivenessInvoker(func(context.Context, []string) (string, string, int) {
			cancel()
			return "verdict", "", 10
		})
		out, _, code, err := invoke(ctx, "--check")
		gomega.Expect(err).To(gomega.MatchError(context.Canceled))
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(code).To(gomega.Equal(0))
	})
})
