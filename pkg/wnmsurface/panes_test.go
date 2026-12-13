// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// stubWezterm puts a `wezterm` binary on PATH that emits the captured listing, or
// fails. This exercises the real exec + parse path rather than a monkeypatched
// call, which is the only way the golden proves anything about production.
func stubWezterm(script string) {
	dir := ginkgo.GinkgoT().TempDir()
	path := filepath.Join(dir, "wezterm")
	gomega.Expect(os.WriteFile(path, []byte(script), 0o755)).To(gomega.Succeed())
	ginkgo.GinkgoT().Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

var _ = ginkgo.Describe("WeztermPanes", func() {
	ginkgo.It("matches the captured listing", func() {
		listing, err := filepath.Abs(filepath.Join(goldenRoot, "wezterm_panes", "live-listing.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stubWezterm("#!/bin/sh\ncat " + listing + "\n")

		got, err := wnmsurface.WeztermPanes(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var want map[string]int
		readJSON(filepath.Join(goldenRoot, "wezterm_panes", "live-listing", "golden.json"), &want)
		gomega.Expect(got).To(gomega.HaveLen(len(want)))
		for id, wantID := range want {
			pane, ok := got[id]
			gomega.Expect(ok).To(gomega.BeTrue(), "pane %q missing", id)
			gomega.Expect(pane.PaneID).To(gomega.Equal(wantID), "pane %q", id)
		}
	})

	ginkgo.It("returns nil, not an empty map, when the read fails", func() {
		stubWezterm("#!/bin/sh\necho 'mux not running' >&2\nexit 1\n")

		got, err := wnmsurface.WeztermPanes(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		// nil, not an empty map: a failed read cannot prove a pane is gone.
		gomega.Expect(got).To(gomega.BeNil())
	})
})
