// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// `claude-wrapper permission-tier` is a pure port of `scripts/permission-tier.py`. These
// expectations are the Python's own stdout and exit codes, captured before the port.
var _ = ginkgo.Describe("permission-tier subcommand", func() {
	run := func(argv []string, stdin string) (int, string) {
		var out, errOut bytes.Buffer
		code := runPermissionTier(argv, strings.NewReader(stdin), &out, &errOut)
		return code, out.String()
	}

	ginkgo.It("prints the Python's manager verdict", func() {
		code, stdout := run([]string{"--tool", "Bash", "--input", "git status"}, "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "manager", "form": null, "reason": "no operator-only form in any segment"}` + "\n"))
	})

	ginkgo.It("prints the Python's operator verdict", func() {
		code, stdout := run([]string{"--tool", "Bash", "--input", "git push --force origin x"}, "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "operator", "form": "force-push/ref-delete", "reason": "operator-only form: force-push/ref-delete"}` + "\n"))
	})

	ginkgo.It("reads a large input from stdin", func() {
		code, stdout := run([]string{"--tool", "Bash", "--input", "-"}, "git status\n")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "manager", "form": null, "reason": "no operator-only form in any segment"}` + "\n"))
	})

	ginkgo.It("classifies a payload", func() {
		code, stdout := run([]string{"--payload", "Bash: git status"}, "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "manager", "form": null, "reason": "no operator-only form in any segment"}` + "\n"))
	})

	ginkgo.It("refuses a payload naming no tool", func() {
		code, stdout := run([]string{"--payload", "no tool here"}, "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "operator", "form": "unverifiable", "reason": "payload names no tool"}` + "\n"))
	})

	ginkgo.It("classifies a full payload from stdin with an operator-only form after the store cap", func() {
		payload := "Bash: " + strings.Repeat("echo filler\n", 200) + "git push --force origin x"
		gomega.Expect(len(payload)).To(gomega.BeNumerically(">", 2000))
		code, stdout := run([]string{"--payload-full", "--payload", "-"}, payload)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "operator", "form": "force-push/ref-delete", "reason": "operator-only form: force-push/ref-delete"}` + "\n"))
	})

	ginkgo.It("classifies a full manager payload from stdin beyond the store cap", func() {
		payload := "Bash: " + strings.Repeat("echo filler\n", 200) + "git status"
		gomega.Expect(len(payload)).To(gomega.BeNumerically(">", 2000))
		code, stdout := run([]string{"--payload-full", "--payload", "-"}, payload)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "manager", "form": null, "reason": "no operator-only form in any segment"}` + "\n"))
	})

	ginkgo.It("keeps the capped --payload refusal beyond the store cap", func() {
		code, stdout := run([]string{"--payload", "Bash: " + strings.Repeat("x", 2100)}, "")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"tier": "operator", "form": "unverifiable", "reason": "payload truncated at the store cap"}` + "\n"))
	})

	ginkgo.It("refuses --payload-full without --payload -", func() {
		code, stdout := run([]string{"--payload-full", "--payload", "Bash: git status"}, "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses --payload-full without a payload selector", func() {
		code, stdout := run([]string{"--payload-full"}, "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("exits 2 with no selector, and prints no verdict", func() {
		code, stdout := run(nil, "")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("loads the allowlist from CLAUDE_PLUGIN_ROOT", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "server"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(root, "server", "manager-allowlist.json"),
			[]byte(`{"entries":[{"tool":"Bash","prefix":"ls"}]}`), 0o644,
		)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("CLAUDE_PLUGIN_ROOT", root)

		entries := loadPermissionTierAllowlist()
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(entries[0].Prefix).To(gomega.Equal("ls"))
	})
})
