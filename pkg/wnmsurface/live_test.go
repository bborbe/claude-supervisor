// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

const goldenRoot = "../../testdata/wnmsurface"

// caseDirs lists the subdirectories of one function's golden tree.
func caseDirs(function string) []string {
	entries, err := os.ReadDir(filepath.Join(goldenRoot, function))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

func readJSON(path string, into any) {
	raw, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(json.Unmarshal(raw, into)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("IsLive", func() {
	// Every case replays an input captured by testdata/wnmsurface/capture.py and
	// compares against the golden the Python reference produced. A case that
	// disagrees here is the port's bug, never the golden's.
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("is_live")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Rec   wnmsurface.Record           `json:"rec"`
				Pmap  map[string]wnmsurface.Pane  `json:"pmap"`
				Quiet []string                    `json:"quiet"`
			}
			readJSON(filepath.Join(goldenRoot, "is_live", name, "input.json"), &input)
			var want bool
			readJSON(filepath.Join(goldenRoot, "is_live", name, "golden.json"), &want)

			quiet := make(map[string]struct{}, len(input.Quiet))
			for _, id := range input.Quiet {
				quiet[id] = struct{}{}
			}

			gomega.Expect(wnmsurface.IsLive(input.Rec, input.Pmap, quiet)).
				To(gomega.Equal(want), "case %s", name)
		}
	})

	ginkgo.It("keeps a row when the pane map is unreadable but drops it when empty", func() {
		rec := wnmsurface.Record{SessionID: "s", Pane: "134"}
		gomega.Expect(wnmsurface.IsLive(rec, nil, nil)).To(gomega.BeTrue())
		gomega.Expect(wnmsurface.IsLive(rec, map[string]wnmsurface.Pane{}, nil)).To(gomega.BeFalse())
	})
})
