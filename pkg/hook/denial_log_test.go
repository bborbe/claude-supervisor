// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/hook"
)

var _ = Describe("AppendDenial", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.Setenv("HOOK_DENIALS_DIR", dir)).To(Succeed())
		DeferCleanup(func() { _ = os.Unsetenv("HOOK_DENIALS_DIR") })
	})

	It("writes one line naming the reason's first line and the shape class", func() {
		hook.AppendDenial(
			bashInput("while true; do ls; done"),
			hook.DenyDecision("Blocked: no.\nsecond line is dropped"),
		)

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1))

		data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring(`"reason":"Blocked: no."`))
		Expect(string(data)).To(ContainSubstring(`"cls":["loop","chain"]`))
		Expect(string(data)).NotTo(ContainSubstring("second line is dropped"))
	})

	It("never stores the command text", func() {
		hook.AppendDenial(bashInput("while true; do ls; done"), hook.DenyDecision("Blocked"))

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).NotTo(ContainSubstring("while true"))
	})

	It("writes nothing when the call was not denied", func() {
		hook.AppendDenial(bashInput("ls"), hook.AllowDecision("allowed"))
		hook.AppendDenial(bashInput("ls"), hook.Decision{})

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})
})
