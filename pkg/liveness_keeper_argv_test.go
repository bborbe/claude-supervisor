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

// This file pins the keeper's two spawn routes' ARGV.
//
// ⚠️ SC3 requires both routes carried and card-gated, and the argv IS the contract:
// `--restart-absent` resumes a dead session and kills nothing, while
// `--restart-reason lapse --restart-allow-busy` is the ONLY kill path the keeper
// holds and the only place that flag is legal. The literals below are copied from
// `scripts/fleet-keeper.py:544` and `:639-641`, not written from the Go.
var _ = ginkgo.Describe("the keeper's restart argv", func() {
	ctx := context.Background()

	// newWrapper writes a script that records its own argv and exits 0.
	newWrapper := func() (string, string) {
		dir := ginkgo.GinkgoT().TempDir()
		argsFile := filepath.Join(dir, "argv")
		script := filepath.Join(dir, "claude-wrapper")
		body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\n"
		gomega.Expect(os.WriteFile(script, []byte(body), 0o755)).To(gomega.Succeed())
		return script, argsFile
	}

	readArgv := func(path string) []string {
		raw, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out := []string{}
		for _, line := range splitNonEmpty(string(raw)) {
			out = append(out, line)
		}
		return out
	}

	ginkgo.It("resumes with --restart-absent and KILLS nothing", func() {
		script, argsFile := newWrapper()
		// ⚠️ Drive the WIRING's effect, not `restartSession` directly: calling the
		// helper with the argv the test expects is a tautology and passes whatever the
		// wiring chooses. A mutation dropping --restart-allow-busy proved that.
		fx := FleetKeeperWiring{WrapperBin: script}.answerEffects()
		ok, _ := fx.ResumeAbsent(ctx, "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(readArgv(argsFile)).To(gomega.Equal([]string{
			"--restart-session", "sid-1",
			"--restart-absent",
			"--restart-prompt", "/supervisor:fleet-loop",
		}))
	})

	ginkgo.It("restarts fresh with the lapse reason and the busy allowance", func() {
		// ⚠️ The only kill path the keeper holds, and the only place
		// `--restart-allow-busy` is legal.
		script, argsFile := newWrapper()
		fx := FleetKeeperWiring{WrapperBin: script}.answerEffects()
		ok, _ := fx.RestartFresh(ctx, "sid-2")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(readArgv(argsFile)).To(gomega.Equal([]string{
			"--restart-session", "sid-2",
			"--restart-prompt", "/supervisor:fleet-loop",
			"--restart-reason", "lapse",
			"--restart-allow-busy",
		}))
	})

	ginkgo.It("reports a non-zero exit as not-done, never as success", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "claude-wrapper")
		gomega.Expect(os.WriteFile(script, []byte("#!/bin/sh\necho busy-target >&2\nexit 3\n"),
			0o755)).To(gomega.Succeed())
		ok, detail := restartSession(ctx, script, "sid-3", "--restart-absent")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(detail).To(gomega.ContainSubstring("busy-target"))
	})
})
