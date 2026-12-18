// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("resolvedWrapperURL", func() {
	ginkgo.It("prefers the per-spawn env override", func() {
		got := resolvedWrapperURL(
			SpawnOptions{Env: map[string]string{WrapperURLEnv: "http://127.0.0.1:18091"}},
			[]string{WrapperURLEnv + "=http://127.0.0.1:18090"},
			"http://localhost:18090",
		)
		gomega.Expect(got).To(gomega.Equal("http://127.0.0.1:18091"))
	})

	ginkgo.It("falls back to the daemon's SUPERVISOR_WRAPPER_URL when no override is given", func() {
		got := resolvedWrapperURL(
			SpawnOptions{},
			[]string{"PATH=/usr/bin", WrapperURLEnv + "=http://127.0.0.1:18092"},
			"http://localhost:18090",
		)
		gomega.Expect(got).To(gomega.Equal("http://127.0.0.1:18092"))
	})

	ginkgo.It("falls back to the daemon's own base URL when neither is set", func() {
		got := resolvedWrapperURL(
			SpawnOptions{},
			[]string{"PATH=/usr/bin"},
			"http://localhost:18090",
		)
		gomega.Expect(got).To(gomega.Equal("http://localhost:18090"))
	})

	ginkgo.It("treats a blank override as absent", func() {
		got := resolvedWrapperURL(
			SpawnOptions{Env: map[string]string{WrapperURLEnv: "  "}},
			[]string{WrapperURLEnv + "=http://127.0.0.1:18090"},
			"http://localhost:18090",
		)
		gomega.Expect(got).To(gomega.Equal("http://127.0.0.1:18090"))
	})
})
