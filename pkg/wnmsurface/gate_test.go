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

func setOf(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

var _ = ginkgo.Describe("IsOpenGate", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("is_open_gate")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Rec           wnmsurface.Record `json:"rec"`
				OpenPanes     []string          `json:"open_panes"`
				IncludePanels bool              `json:"include_panels"`
			}
			readJSON(filepath.Join(goldenRoot, "is_open_gate", name, "input.json"), &input)
			var want bool
			readJSON(filepath.Join(goldenRoot, "is_open_gate", name, "golden.json"), &want)

			got := wnmsurface.IsOpenGate(
				context.Background(), wnmsurface.Config{}, input.Rec, setOf(input.OpenPanes), nil, input.IncludePanels)
			gomega.Expect(got).To(gomega.Equal(want), "case %s", name)
		}
	})
})

var _ = ginkgo.Describe("RenderedPanels", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("rendered_panels")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Records    []wnmsurface.Record `json:"records"`
				BusyIDs    []string            `json:"busy_ids"`
				ResumedIDs []string            `json:"resumed_ids"`
			}
			readJSON(filepath.Join(goldenRoot, "rendered_panels", name, "input.json"), &input)
			var want []string
			readJSON(filepath.Join(goldenRoot, "rendered_panels", name, "golden.json"), &want)

			got := wnmsurface.RenderedPanels(
				context.Background(), wnmsurface.Config{}, input.Records, nil, nil,
				setOf(input.BusyIDs), setOf(input.ResumedIDs))

			ids := make([]string, 0, len(got))
			for _, rec := range got {
				ids = append(ids, rec.SessionID)
			}
			gomega.Expect(ids).To(gomega.Equal(want), "case %s", name)
		}
	})
})

var _ = ginkgo.Describe("ReclassifyIdle", func() {
	ginkgo.It("matches every captured case", func() {
		names := caseDirs("reclassify_idle")
		gomega.Expect(names).NotTo(gomega.BeEmpty())
		for _, name := range names {
			var input struct {
				Rec    wnmsurface.Record `json:"rec"`
				Blocks []string          `json:"blocks"`
			}
			readJSON(filepath.Join(goldenRoot, "reclassify_idle", name, "input.json"), &input)
			var want wnmsurface.Record
			readJSON(filepath.Join(goldenRoot, "reclassify_idle", name, "golden.json"), &want)

			// The closer is read from the session's transcript, so each case gets
			// its own PROJECTS_DIR tree holding exactly that transcript.
			projects := ginkgo.GinkgoT().TempDir()
			dir := filepath.Join(projects, "proj")
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, input.Rec.SessionID+".jsonl"),
				[]byte(transcriptJSONL(input.Blocks)), 0o600)).To(gomega.Succeed())
			got := wnmsurface.ReclassifyIdle(
				context.Background(), wnmsurface.Config{ProjectsDir: projects}, input.Rec, "")
			gomega.Expect(got.Kind).To(gomega.Equal(want.Kind), "case %s kind", name)
			gomega.Expect(got.Detail).To(gomega.Equal(want.Detail), "case %s detail", name)
			gomega.Expect(got.SessionID).To(gomega.Equal(want.SessionID), "case %s session", name)
		}
	})
})

func transcriptJSONL(blocks []string) string {
	out := ""
	for _, block := range blocks {
		line, err := json.Marshal(map[string]any{
			"type":    "assistant",
			"message": map[string]any{"content": []map[string]string{{"type": "text", "text": block}}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out += string(line) + "\n"
	}
	return out
}
