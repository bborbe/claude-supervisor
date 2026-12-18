// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("NamesManagerOwnedAction", func() {
	ginkgo.DescribeTable("contract cases from the Python docstrings",
		func(label string, want string) {
			gomega.Expect(attentionaskpost.NamesManagerOwnedAction(label, nil)).To(gomega.Equal(want))
		},
		ginkgo.Entry("verb + owned object", "Open the approved row", "open"),
		ginkgo.Entry("numbered decoration", "1. Open the approved row", "open"),
		ginkgo.Entry("quoted named target", `Resume "Sentry Agent - Retire the Legacy Gate"`, "resume"),
		ginkgo.Entry("late verb is not a lead", "keep the session open", ""),
		ginkgo.Entry("verb into a time word", "Resume tomorrow", ""),
		ginkgo.Entry("verb into a question word", "Open questions about Attention Board Polish", ""),
		ginkgo.Entry("hyphenated verb maps to canonical", "Re-scope the row", "re-scope"),
		ginkgo.Entry("plain label is not an action", "leave it unchanged", ""),
		ginkgo.Entry("nbsp decoration is stripped", "\u00a0Open the approved row", "open"),
		ginkgo.Entry("late quote is not a quoted head", `Resume the session — "keep going"`, ""),
		ginkgo.Entry("capitalised word later in the head is not a proper-noun head", "Resume the session for Vault", ""),
	)

	ginkgo.It("accepts a page title at the head", func() {
		gomega.Expect(attentionaskpost.NamesManagerOwnedAction(
			"Open My Topic", []string{"My Topic"},
		)).To(gomega.Equal("open"))
	})

	ginkgo.It("accepts a proper-noun head", func() {
		gomega.Expect(attentionaskpost.NamesManagerOwnedAction(
			"Repair Re-measure Gates", nil,
		)).To(gomega.Equal("repair"))
	})

	ginkgo.It("excludes a preposition head", func() {
		gomega.Expect(attentionaskpost.NamesManagerOwnedAction("File for later", nil)).To(gomega.BeEmpty())
	})

	ginkgo.It("excludes a pronoun head", func() {
		gomega.Expect(attentionaskpost.NamesManagerOwnedAction("Resume it", nil)).To(gomega.BeEmpty())
	})

	ginkgo.It("accepts a lowercase task title at the head from the vault", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "v", "25 Tasks")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "fix the widget.md"), []byte("x"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("OBSIDIAN_DIR", root)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("OBSIDIAN_DIR") }()
		gomega.Expect(attentionaskpost.NamesManagerOwnedAction("Repair fix the widget", nil)).
			To(gomega.Equal("repair"))
	})

	ginkgo.It("uses CLAUDE_SESSIONS_DIR when no directory is given", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("CLAUDE_SESSIONS_DIR", dir)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_SESSIONS_DIR") }()
		gomega.Expect(attentionaskpost.RegistryEntry("sess-1", "")).To(gomega.BeNil())
	})
})
