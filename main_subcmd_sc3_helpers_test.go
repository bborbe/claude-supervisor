// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("SC3 cleanup Go helpers", func() {
	ginkgo.Describe("live-workers --json", func() {
		ginkgo.It("emits ok true with the store path", func() {
			dir := ginkgo.GinkgoT().TempDir()
			var out, errOut bytes.Buffer
			code := runLiveWorkers([]string{"--dir", dir, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload map[string]any
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload["ok"]).To(gomega.BeTrue())
			gomega.Expect(payload["dir"]).To(gomega.Equal(dir))
		})
	})

	ginkgo.Describe("goals-declaration --batch", func() {
		ginkgo.It("answers each request in order", func() {
			in := strings.NewReader(
				`{"frontmatter":"goals:\n    - Some Goal\n"}` + "\n" +
					`{"frontmatter":"status: next\n"}` + "\n")
			var out, errOut bytes.Buffer
			code := runGoalsDeclaration([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			gomega.Expect(lines).To(gomega.HaveLen(2))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring(`"Some Goal"`))
			gomega.Expect(lines[1]).To(gomega.Equal(`{"goals":[]}`))
		})
	})

	ginkgo.Describe("manager-launcher", func() {
		ginkgo.It("refuses a missing launcher with exit 1", func() {
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "vault", filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")},
				&out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("does not exist"))
		})
		ginkgo.It("prints path and source for an existing launcher", func() {
			dir := ginkgo.GinkgoT().TempDir()
			launcher := filepath.Join(dir, "cc-x")
			gomega.Expect(os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o700)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "manager-default", launcher}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(launcher + "\tmanager-default\n"))
		})
		ginkgo.It("reads a trailing --default-source after the positional launcher", func() {
			dir := ginkgo.GinkgoT().TempDir()
			launcher := filepath.Join(dir, "cc-x")
			gomega.Expect(os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o700)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{launcher, "--default-source", "manager-default"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(launcher + "\tmanager-default\n"))
		})
	})

	ginkgo.Describe("fleet-sessions helper modes", func() {
		ginkgo.It("formats the human age", func() {
			var out, errOut bytes.Buffer
			code := runFleetSessions([]string{"--human-age", "30"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("30s ago\n"))
		})
		ginkgo.It("formats a negative age instead of falling through to the roster", func() {
			var out, errOut bytes.Buffer
			code := runFleetSessions([]string{"--human-age", "-5"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("-5s ago\n"))
		})
	})
})
