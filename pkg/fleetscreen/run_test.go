// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen_test

import (
	"fmt"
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
		oldState, hadState := os.LookupEnv("XDG_STATE_HOME")
		gomega.Expect(os.Setenv("XDG_STATE_HOME", root)).To(gomega.Succeed())
		defer func() {
			if hadState {
				_ = os.Setenv("XDG_STATE_HOME", oldState)
			} else {
				_ = os.Unsetenv("XDG_STATE_HOME")
			}
		}()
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
		oldHome, hadHome := os.LookupEnv("HOME")
		gomega.Expect(os.Setenv("HOME", home)).To(gomega.Succeed())
		tildeState := "~" + string(filepath.Separator) + "xdgstate"
		gomega.Expect(os.Setenv("XDG_STATE_HOME", tildeState)).To(gomega.Succeed())
		defer func() {
			_ = os.Unsetenv("XDG_STATE_HOME")
			if hadHome {
				_ = os.Setenv("HOME", oldHome)
			} else {
				_ = os.Unsetenv("HOME")
			}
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

	ginkgo.It("creates the screen on --append-tail when the render is absent too", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("ROUND OVER BUDGET — ran 900s\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		screen, err := os.ReadFile(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("ROUND OVER BUDGET — ran 900s"))
		_, err = os.Stat(filepath.Join(dir, "r.render"))
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses when an existing screen or render is unreadable instead of clobbering it", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		screenPath := filepath.Join(dir, "r.screen")
		renderPath := filepath.Join(dir, "r.render")
		gomega.Expect(os.WriteFile(screenPath, []byte("old screen\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(renderPath, []byte("FLEET ROUND r — render (row 20)\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(screenPath, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(screenPath, 0o600) }()
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("INCOMPLETE ROUND — skipped: digest — why\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot read"))

		gomega.Expect(os.Chmod(screenPath, 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(renderPath, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(renderPath, 0o600) }()
		out.Reset()
		errOut.Reset()
		code = fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot read"))
	})

	ginkgo.It("rebuilds a missing screen from the render instead of a minimal header", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte(fixtureRender(false)), 0o600)).To(gomega.Succeed())
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("INCOMPLETE ROUND — skipped: digest — why\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath, "--ledger", filepath.Join(root, "missing.json"), "--board", "http://127.0.0.1:1"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		screen, err := os.ReadFile(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("12 classified"))
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("INCOMPLETE ROUND — skipped: digest — why"))
	})

	ginkgo.It("exits non-zero on overflow and writes the screen naming the render", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		var b strings.Builder
		b.WriteString("FLEET ROUND r — render (row 20)\n")
		b.WriteString("3. Classification\n")
		b.WriteString("CLASSIFICATION  9 classified · progressing=1\n")
		for i := 0; i < 45; i++ {
			b.WriteString("INCOMPLETE ROUND — skipped: step — why\n")
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte(b.String()), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--board", "http://127.0.0.1:1"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitOverflow))
		screen, err := os.ReadFile(filepath.Join(dir, "r.screen"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fleetscreen.ScreenOverflow(string(screen))).To(gomega.BeTrue())
		gomega.Expect(string(screen)).To(gomega.ContainSubstring("r.render"))
	})

	ginkgo.It("exits non-zero when the screen cannot be written", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte(fixtureRender(false)), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(dir, 0o500)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(dir, 0o755) }()

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--board", "http://127.0.0.1:1"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot write"))
	})

	ginkgo.It("appends every line to both files on --append-lines and prints each line with the files", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		gomega.Expect(os.WriteFile(renderPath, []byte(fixtureRender(false)), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(screenPath, []byte("Fleet round r · render: "+renderPath+"\nchanged: 1\n"), 0o600)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte(
			"flagged drive: opened Row A (force: true)\n\nflagged drive: opened Row B\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		for _, path := range []string{renderPath, screenPath} {
			data, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(data)).To(gomega.ContainSubstring("flagged drive: opened Row A (force: true)"))
			gomega.Expect(string(data)).To(gomega.ContainSubstring("flagged drive: opened Row B"))
		}
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"appended: flagged drive: opened Row A (force: true) — " + renderPath + ", " + screenPath))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"appended: flagged drive: opened Row B — " + renderPath + ", " + screenPath))
	})

	ginkgo.It("is idempotent on --append-lines and reports a line already present", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		line := "flagged drive: opened Row A (force: true)"
		gomega.Expect(os.WriteFile(renderPath, []byte("FLEET ROUND r — render\n"+line+"\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(screenPath, []byte("Fleet round r · render: "+renderPath+"\n"+line+"\n"), 0o600)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte(line+"\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"already present: " + line + " — " + renderPath + ", " + screenPath))
		for _, path := range []string{renderPath, screenPath} {
			data, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(strings.Count(string(data), line)).To(gomega.Equal(1))
		}
	})

	ginkgo.It("does not write a line twice when a repeat follows a partial write (render written, screen missing the line)", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		line := "flagged drive: opened Row A (force: true)"
		gomega.Expect(os.WriteFile(renderPath, []byte("FLEET ROUND r — render\n"+line+"\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(screenPath, []byte("Fleet round r · render: "+renderPath+"\nchanged: 1\n"), 0o600)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte(line+"\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		render, err := os.ReadFile(renderPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Count(string(render), line)).To(gomega.Equal(1))
		screen, err := os.ReadFile(screenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(strings.Count(string(screen), line)).To(gomega.Equal(1))
	})

	ginkgo.It("refuses --append-lines for a round that does not exist and for an empty file", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte("flagged drive: opened Row A\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "missing", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("does not exist"))

		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte("FLEET ROUND r — render\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.screen"), []byte("Fleet round r · render: x\n"), 0o600)).To(gomega.Succeed())
		emptyPath := filepath.Join(root, "empty.txt")
		gomega.Expect(os.WriteFile(emptyPath, []byte("\n  \n"), 0o600)).To(gomega.Succeed())
		out.Reset()
		errOut.Reset()
		code = fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", emptyPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("no lines to append"))
	})

	ginkgo.It("refuses --append-lines when a file cannot be written and when both append modes are given", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.render"), []byte("FLEET ROUND r — render\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "r.screen"), []byte("Fleet round r · render: x\n"), 0o600)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte("flagged drive: opened Row A\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", linesPath, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot be combined"))

		gomega.Expect(os.Chmod(dir, 0o500)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(dir, 0o755) }()
		out.Reset()
		errOut.Reset()
		code = fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(fleetscreen.ExitFailed))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("cannot write"))
	})

	ginkgo.It("prints both paths with line and byte counts as the confirmation on --append-tail", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		gomega.Expect(os.WriteFile(renderPath, []byte("FLEET ROUND r — render\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(screenPath, []byte("Fleet round r · render: "+renderPath+"\nchanged: 1\n"), 0o600)).To(gomega.Succeed())
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("ROUND OVER BUDGET — ran 10s\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		render, err := os.ReadFile(renderPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		screen, err := os.ReadFile(screenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out.String()).To(gomega.ContainSubstring(fmt.Sprintf(
			"appended: 1 verdict line(s) — %s (%d lines, %d bytes), %s (%d lines, %d bytes)",
			renderPath, strings.Count(string(render), "\n"), len(render),
			screenPath, strings.Count(string(screen), "\n"), len(screen))))
	})

	ginkgo.It("confirms only the screen on --append-tail when the round has no render", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		tailPath := filepath.Join(root, "tail.txt")
		gomega.Expect(os.WriteFile(tailPath, []byte("ROUND OVER BUDGET — ran 10s\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-tail", tailPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		gomega.Expect(renderPath).NotTo(gomega.BeAnExistingFile())
		screen, err := os.ReadFile(screenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out.String()).To(gomega.Equal(fmt.Sprintf(
			"appended: 1 verdict line(s) — %s (%d lines, %d bytes); no render for this round, %s not written\n",
			screenPath, strings.Count(string(screen), "\n"), len(screen), renderPath)))
	})

	ginkgo.It("prints both paths with line and byte counts as the confirmation on --append-lines", func() {
		root := ginkgo.GinkgoT().TempDir()
		dir := filepath.Join(root, "fleet-handback")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		renderPath := filepath.Join(dir, "r.render")
		screenPath := filepath.Join(dir, "r.screen")
		gomega.Expect(os.WriteFile(renderPath, []byte("FLEET ROUND r — render\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(screenPath, []byte("Fleet round r · render: "+renderPath+"\nchanged: 1\n"), 0o600)).To(gomega.Succeed())
		linesPath := filepath.Join(root, "lines.txt")
		gomega.Expect(os.WriteFile(linesPath, []byte("flagged drive: opened Row A\n"), 0o600)).To(gomega.Succeed())

		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--append-lines", linesPath}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		render, err := os.ReadFile(renderPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		screen, err := os.ReadFile(screenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(out.String()).To(gomega.ContainSubstring(fmt.Sprintf(
			"appended: 1 line(s) — %s (%d lines, %d bytes), %s (%d lines, %d bytes)",
			renderPath, strings.Count(string(render), "\n"), len(render),
			screenPath, strings.Count(string(screen), "\n"), len(screen))))
	})
})
