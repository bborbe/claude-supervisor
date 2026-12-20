// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadcheck_test

import (
	"bytes"
	"context"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/transportreadcheck"
)

var _ = ginkgo.Describe("transport-read-check", func() {
	ginkgo.It("passes on this tree", func() {
		checked, failures := transportreadcheck.Check(context.Background())
		gomega.Expect(failures).To(gomega.BeEmpty())
		gomega.Expect(checked).To(gomega.BeNumerically(">", 0))
	})

	ginkgo.It("prints the pass line through Main", func() {
		var out bytes.Buffer
		code := transportreadcheck.Main(context.Background(), &out, nil)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.HavePrefix("✅ "))
		gomega.Expect(out.String()).To(gomega.HaveSuffix(" checks passed\n"))
	})

	ginkgo.It("prints the capture output shape", func() {
		var out bytes.Buffer
		code := transportreadcheck.Main(context.Background(), &out, []string{"--capture"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.HavePrefix(
			"== three-state captures\n" +
				"  wnmsurface.WeztermPanes\n" +
				"    broken        -> None\n" +
				"    healthy-empty -> {}\n",
		))
	})

	ginkgo.It("prints help and rejects unknown flags and a tree argument", func() {
		var out bytes.Buffer
		gomega.Expect(transportreadcheck.Main(context.Background(), &out, []string{"--help"})).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("usage: transport-read-check"))
		gomega.Expect(transportreadcheck.Main(context.Background(), &out, []string{"--bogus"})).To(gomega.Equal(2))
		// The check drives compiled-in Go accessors, so it takes no tree argument.
		gomega.Expect(transportreadcheck.Main(context.Background(), &out, []string{"/tmp/tree"})).To(gomega.Equal(2))
	})

	ginkgo.It("treats a cancelled context as a failure, never a green run", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, failures := transportreadcheck.Check(ctx)
		gomega.Expect(failures).ToNot(gomega.BeEmpty())
		var out bytes.Buffer
		gomega.Expect(transportreadcheck.Main(ctx, &out, nil)).To(gomega.Equal(1))
		gomega.Expect(out.String()).ToNot(gomega.ContainSubstring("✅"))
		gomega.Expect(transportreadcheck.Main(ctx, &out, []string{"--capture"})).To(gomega.Equal(1))
	})

	// TestParityWithPythonCapture replays the Python check's --capture output
	// (captured before the Python script was deleted) against the Go check's site
	// table and three-state rendering.
	ginkgo.It("replays the Python capture parity", func() {
		captured, err := os.ReadFile("testdata/python_capture.txt")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		passLine, err := os.ReadFile("testdata/python_pass.txt")
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		pythonText := string(captured)
		passText := strings.TrimSpace(string(passLine))

		// The captured Python artifacts keep the Python's own output shape.
		gomega.Expect(passText).To(gomega.HavePrefix("✅ "))
		gomega.Expect(passText).To(gomega.ContainSubstring(" checks passed"))

		// Every Python site with a Go accessor must be covered by a Go site, and
		// the shared sites render the same three-state shape.
		coverage := map[string]string{
			"wnm.wezterm_panes": "wnmsurface.WeztermPanes",
			"ng.panes":          "notifygate.ReadPanes",
		}
		rows := map[string]transportreadcheck.CaptureRow{}
		for _, row := range transportreadcheck.Capture(context.Background()) {
			rows[row.Name] = row
		}
		for pythonName, goName := range coverage {
			gomega.Expect(pythonText).To(gomega.ContainSubstring("\n  " + pythonName + "\n"))
			row, ok := rows[goName]
			gomega.Expect(ok).To(gomega.BeTrue(), "Go check does not drive site "+goName)
			gomega.Expect(row.Broken).To(gomega.Equal("None"))
			gomega.Expect(row.Empty == "{}" || row.Empty == "[]").To(gomega.BeTrue())
		}

		// Every Go site must render broken as None and healthy-empty as an empty
		// container — the same three-state shape the Python capture shows.
		for _, row := range rows {
			gomega.Expect(row.Broken).To(gomega.Equal("None"))
			gomega.Expect(row.Empty == "{}" || row.Empty == "[]").To(gomega.BeTrue())
		}
	})
})
