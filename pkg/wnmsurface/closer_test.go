// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// writeTranscript turns captured assistant blocks into a transcript file, one
// JSONL line per block — the shape Claude Code writes.
func writeTranscript(blocks []string) string {
	file, err := os.CreateTemp("", "wnm-closer-*.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { _ = file.Close() }()
	for _, block := range blocks {
		line, err := json.Marshal(map[string]any{
			"type":    "assistant",
			"message": map[string]any{"content": []map[string]string{{"type": "text", "text": block}}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = file.WriteString(string(line) + "\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	}
	return file.Name()
}

var _ = ginkgo.Describe("CloserFromTranscript", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("closer_from_transcript")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Blocks []string `json:"blocks"`
			}
			readJSON(filepath.Join(goldenRoot, "closer_from_transcript", name, "input.json"), &input)
			var want string
			readJSON(filepath.Join(goldenRoot, "closer_from_transcript", name, "golden.json"), &want)

			got, err := wnmsurface.CloserFromTranscriptFile(
				context.Background(), writeTranscript(input.Blocks))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(got).To(gomega.Equal(want), "case %s", name)
		}
	})

	// The Python returns "" for a block carrying only an ⏰ Next: line, while
	// pkg.CloserFromTranscript returns that line for pkg/managerfleet. This pins the
	// difference so a later "simplification" cannot quietly make them one function.
	ginkgo.It("does not return a lone ⏰ Next: line", func() {
		got, err := wnmsurface.CloserFromTranscriptFile(
			context.Background(), writeTranscript([]string{"⏰ Next: run `make precommit`"}))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.BeEmpty())
	})
})
