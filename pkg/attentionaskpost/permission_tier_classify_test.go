// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ClassifyTool", func() {
	ginkgo.DescribeTable("classifies non-Bash tool calls",
		func(tool string, input map[string]any, want string) {
			gomega.Expect(attentionaskpost.ClassifyTool(tool, input)).To(gomega.Equal(want))
		},
		ginkgo.Entry("secret path", "Write", map[string]any{"file_path": "/x/.ssh/id_rsa"}, "secret"),
		ginkgo.Entry("pem file", "Read", map[string]any{"file_path": "/x/server.pem"}, "secret"),
		ginkgo.Entry("settings write", "Write", map[string]any{"file_path": "/x/.claude/settings.json"}, "permission-grant"),
		ginkgo.Entry("settings read is allowed", "Read", map[string]any{"file_path": "/x/.claude/settings.json"}, ""),
		ginkgo.Entry("prod path", "Write", map[string]any{"file_path": "/x/foo-prod/y"}, "prod"),
		ginkgo.Entry("github-release skill", "Skill", map[string]any{"skill": "x:github-release"}, "publish"),
		ginkgo.Entry("plain edit", "Edit", map[string]any{"file_path": "/x/notes.md"}, ""),
	)
})

var _ = ginkgo.Describe("CommandTokens", func() {
	ginkgo.It("splits a plain command", func() {
		gomega.Expect(attentionaskpost.CommandTokens("git status")).To(gomega.Equal([]string{"git", "status"}))
	})

	ginkgo.It("returns nil when shell metacharacters are present", func() {
		gomega.Expect(attentionaskpost.CommandTokens("git status; rm -rf /")).To(gomega.BeNil())
	})

	ginkgo.It("returns nil for an env-assignment first token", func() {
		gomega.Expect(attentionaskpost.CommandTokens("FOO=1 git status")).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("MatchAllowlist", func() {
	entries := []attentionaskpost.AllowlistEntry{
		{Tool: "Bash", Prefix: "git status"},
		{Tool: "*", Prefix: "git"},
	}

	ginkgo.It("prefers the longer prefix", func() {
		got := attentionaskpost.MatchAllowlist(entries, "Bash", "git status", nil)
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(got.Prefix).To(gomega.Equal("git status"))
	})

	ginkgo.It("returns nil when no entry matches", func() {
		gomega.Expect(attentionaskpost.MatchAllowlist(entries, "Bash", "rm -rf /tmp/x", nil)).To(gomega.BeNil())
	})

	ginkgo.It("refuses a confined entry when the context is not clean", func() {
		confined := []attentionaskpost.AllowlistEntry{
			{Tool: "Bash", Prefix: "git status", Confine: "clean-runner-config"},
		}
		gomega.Expect(attentionaskpost.MatchAllowlist(confined, "Bash", "git status", nil)).To(gomega.BeNil())
		gomega.Expect(attentionaskpost.MatchAllowlist(confined, "Bash", "git status",
			map[string]any{"runnerConfigClean": true})).NotTo(gomega.BeNil())
	})
})
