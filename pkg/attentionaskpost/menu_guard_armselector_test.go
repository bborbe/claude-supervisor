// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("NormSessionName", func() {
	ginkgo.It("strips a leading decoration and lowercases", func() {
		gomega.Expect(attentionaskpost.NormSessionName("⚙ Some Topic Manager")).
			To(gomega.Equal("some topic manager"))
	})

	ginkgo.It("collapses Unicode whitespace and strips a Unicode-spaced suffix", func() {
		gomega.Expect(attentionaskpost.NormSessionName("Some\u00a0Topic\u00a0Manager")).
			To(gomega.Equal("some topic manager"))
		gomega.Expect(attentionaskpost.ManagerNameForms("Some\u00a0Topic\u00a0Manager")).
			To(gomega.ContainElement("Some"))
	})

	ginkgo.It("keeps a leading non-ASCII letter and casefolds", func() {
		gomega.Expect(attentionaskpost.NormSessionName("Über Topic Manager")).
			To(gomega.Equal("über topic manager"))
		gomega.Expect(attentionaskpost.NormSessionName("Straße Manager")).
			To(gomega.Equal("strasse manager"))
	})
})

var _ = ginkgo.Describe("ManagerNameForms", func() {
	ginkgo.It("strips the manager and tier suffixes", func() {
		forms := attentionaskpost.ManagerNameForms("Some Topic Manager")
		gomega.Expect(forms).To(gomega.ContainElement("Some Topic Manager"))
		gomega.Expect(forms).To(gomega.ContainElement("Some Topic"))
		gomega.Expect(forms).To(gomega.ContainElement("Some"))
	})
})

var _ = ginkgo.Describe("ManagerSubject", func() {
	topics := map[string]string{"some topic": "Some Topic"}
	goals := map[string]string{"my goal": "My Goal"}

	ginkgo.It("matches a topic by suffix-stripped name", func() {
		kind, title := attentionaskpost.ManagerSubject("Some Topic Manager", topics, goals)
		gomega.Expect(kind).To(gomega.Equal("topic"))
		gomega.Expect(title).To(gomega.Equal("Some Topic"))
	})

	ginkgo.It("matches a goal through the leading-decoration strip", func() {
		kind, title := attentionaskpost.ManagerSubject("⚙ My Goal Manager", topics, goals)
		gomega.Expect(kind).To(gomega.Equal("goal"))
		gomega.Expect(title).To(gomega.Equal("My Goal"))
	})

	ginkgo.It("returns empty when nothing matches", func() {
		kind, _ := attentionaskpost.ManagerSubject("Nobody", topics, goals)
		gomega.Expect(kind).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ManagerArm", func() {
	topics := map[string]string{"some topic": "Some Topic"}

	ginkgo.It("returns root for the root name", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Fleet Manager"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmRoot))
	})

	ginkgo.It("returns name when the name resolves to a page", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Some Topic Manager"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmName))
	})

	ginkgo.It("returns empty when no arm matches", func() {
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Nobody", "sessionId": "s1"}, topics, nil,
		)).To(gomega.BeEmpty())
	})

	ginkgo.It("returns colour when the transcript's last agent-color is orange", func() {
		projects := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(projects, "-x")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.jsonl"),
			[]byte("{\"type\":\"agent-color\",\"agentColor\":\"orange\"}\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("CLAUDE_PROJECTS_DIR", projects)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_PROJECTS_DIR") }()
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Nobody", "sessionId": "s1", "cwd": "/x"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmColour))
	})

	ginkgo.It("returns colour when the transcript's last agent-color is pink (topic manager)", func() {
		projects := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(projects, "-x")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s3.jsonl"),
			[]byte("{\"type\":\"agent-color\",\"agentColor\":\"pink\"}\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("CLAUDE_PROJECTS_DIR", projects)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_PROJECTS_DIR") }()
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Nobody", "sessionId": "s3", "cwd": "/x"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmColour))
	})

	ginkgo.It("finds an agent-color record straddling the read-window boundary", func() {
		projects := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(projects, "-x")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		record := `{"type":"agent-color","agentColor":"orange"}`
		prefix := strings.Repeat("y\n", (262144-10)/2) // 262134 bytes, ends with newline
		tailLen := 524288 - (len(prefix) + len(record) + 1)
		body := prefix + record + "\n" + strings.Repeat("z", tailLen-1) + "\n"
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s2.jsonl"), []byte(body), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("CLAUDE_PROJECTS_DIR", projects)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("CLAUDE_PROJECTS_DIR") }()
		gomega.Expect(attentionaskpost.ManagerArm(
			map[string]any{"name": "Nobody", "sessionId": "s2", "cwd": "/x"}, topics, nil,
		)).To(gomega.Equal(attentionaskpost.ArmColour))
	})
})
