// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("worker topic map", func() {
	ctx := context.Background()

	writeTopic := func(root, dir, name, body string) {
		directory := filepath.Join(root, dir)
		gomega.Expect(os.MkdirAll(directory, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(directory, name+".md"), []byte(body), 0o600,
		)).To(gomega.Succeed())
	}

	ginkgo.It("declares a goal named by a bullet in ## Goals", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "My Topic", "---\n---\n\n## Goals\n\n- [[Goal A]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "Goal A")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("My Topic"))
	})

	ginkgo.It("ignores a prose mention of a goal inside ## Goals", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "My Topic",
			"---\n---\n\n## Goals\n\nWe removed [[Goal B]] last week.\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		_, ok := topicOfLookup(got, "Goal B")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("declares goals under a ### lever subsection inside ## Goals", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "My Topic",
			"---\n---\n\n## Goals\n\n### Lever one\n\n- [[Goal C]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "Goal C")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("My Topic"))
	})

	ginkgo.It("ends the section at a # Progress heading", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "My Topic",
			"---\n---\n\n## Goals\n\n- [[Goal D]]\n\n# Progress\n\n- [[Goal E]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "Goal D")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("My Topic"))
		_, eOk := topicOfLookup(got, "Goal E")
		gomega.Expect(eOk).To(gomega.BeFalse())
	})

	ginkgo.It("scans the lowercase topics folder as well as 23 Topics", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "topics", "Legacy Topic", "---\n---\n\n## Goals\n\n- [[Goal F]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "Goal F")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("Legacy Topic"))
	})

	ginkgo.It("keeps the first declaring topic when a later one differs in case", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "A Topic", "---\n---\n\n## Goals\n\n- [[my goal]]\n")
		writeTopic(vault, "23 Topics", "B Topic", "---\n---\n\n## Goals\n\n- [[My Goal]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "My Goal")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("A Topic"))
	})

	ginkgo.It("resolves a subject case-insensitively, as declares() does", func() {
		vault := ginkgo.GinkgoT().TempDir()
		writeTopic(vault, "23 Topics", "My Topic", "---\n---\n\n## Goals\n\n- [[my goal]]\n")

		got, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		topic, ok := topicOfLookup(got, "My Goal")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(topic).To(gomega.Equal("My Topic"))
	})

	ginkgo.It("returns an empty map for a vault with no topics folder", func() {
		got, err := WorkerTopicOf(ctx, ginkgo.GinkgoT().TempDir())
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("fails closed when a *.md entry cannot be read", func() {
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(
			filepath.Join(vault, "23 Topics", "Broken.md"), 0o750,
		)).To(gomega.Succeed())

		_, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("fails closed when a topic page is not valid UTF-8", func() {
		vault := ginkgo.GinkgoT().TempDir()
		directory := filepath.Join(vault, "23 Topics")
		gomega.Expect(os.MkdirAll(directory, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(directory, "Bad Topic.md"), []byte{0xff, 0xfe, 0xfd}, 0o600,
		)).To(gomega.Succeed())

		_, err := WorkerTopicOf(ctx, vault)
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
