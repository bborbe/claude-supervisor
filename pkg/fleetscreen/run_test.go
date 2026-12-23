// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen_test

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetscreen"
)

func fixedNow() string { return "2026-12-23T00:00:00Z" }

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("writes <round>.screen under XDG_STATE_HOME/claude-supervisor/fleet-handback", func() {
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("XDG_STATE_HOME", root)).To(gomega.Succeed())
		defer func() { _ = os.Unsetenv("XDG_STATE_HOME") }()
		dir := filepath.Join(root, "claude-supervisor", "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte(fixtureRender(false)), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{
			"--round", "r",
			"--ledger", filepath.Join(root, "missing.json"),
			"--board", "http://127.0.0.1:1",
		}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		data, err := os.ReadFile(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(data)).To(gomega.ContainSubstring("Fleet round r · render: " + filepath.Join(dir, "r.render")))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("attention board unreadable"))
	})

	ginkgo.It("expands a ~ in XDG_STATE_HOME", func() {
		home := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Setenv("HOME", home)).To(gomega.Succeed())
		tildeState := "~" + string(filepath.Separator) + "xdgstate"
		gomega.Expect(os.Setenv("XDG_STATE_HOME", tildeState)).To(gomega.Succeed())
		defer func() {
			_ = os.Unsetenv("XDG_STATE_HOME")
		}()
		dir := filepath.Join(home, "xdgstate", "claude-supervisor", "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte(fixtureRender(false)), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--board", "http://127.0.0.1:1"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		_, err := os.Stat(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("creates the screen on --append-tail when the round has none (exit-14 round)", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte("FLEET ROUND r — render (row 20)\n"), 0o600)).To(gomega.Succeed())
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("NO-ARTIFACT ROUND — nothing to render\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		screen, err := os.ReadFile(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("NO-ARTIFACT ROUND — nothing to render"))
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("operator: (none)"))
		render, err := os.ReadFile(filepath.Join(dir, "r.render"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(render)).To(gomega.ContainSubstring("NO-ARTIFACT ROUND — nothing to render"))
	})

	ginkgo.It("refuses an unsafe --round or --session", func() {
		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "../etc"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		code = fleetscreen.Run([]string{"--round", "r", "--session", "../x"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
	})
})
