// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("inProcessRestarter", func() {
	ginkgo.It("returns an error, not a panic, for a trailing value flag", func() {
		restart := inProcessRestarter("http://127.0.0.1:1")
		for _, flag := range []string{
			"--restart-session", "--restart-mode", "--restart-prompt", "--restart-reason",
		} {
			_, err := restart(context.Background(), flag)
			gomega.Expect(err).To(gomega.HaveOccurred(), flag)
		}
	})

	ginkgo.It("surfaces a cancelled context with the result", func() {
		restart := inProcessRestarter("http://127.0.0.1:1")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := restart(ctx, "--restart-session", "abc")
		gomega.Expect(errors.Is(err, context.Canceled)).To(gomega.BeTrue())
	})
})
