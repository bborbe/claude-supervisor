// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// stripAges drops the Inactive column (index 4) from each row: it is derived from a
// live transcript age, so it moves between runs. The other four columns are frozen.
func stripAges(rows any) [][]any {
	list, ok := rows.([]any)
	if !ok {
		return nil
	}
	out := make([][]any, 0, len(list))
	for _, r := range list {
		cells, ok := r.([]any)
		if !ok {
			continue
		}
		if len(cells) > 4 {
			cells = cells[:4]
		}
		out = append(out, cells)
	}
	return out
}

var _ = ginkgo.Describe("Parity with the Python board", func() {
	ginkgo.It("renders the frozen fixture exactly as scripts/fleet-board.py does", func() {
		fix, err := filepath.Abs("../../testdata/fleet-board/fixture")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", filepath.Join(fix, "sessions"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(fix, "obsidian"))
		t.Setenv("ATTENTION_STATE_DIR", filepath.Join(fix, "attention"))
		t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(fix, "sweep"))
		t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(fix, "hb"))

		var out bytes.Buffer
		ctx := context.Background()
		err = fleetboard.Run(
			ctx,
			fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: 20},
			fleetboard.DefaultSources(ctx, 20),
			&out, &out,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var got map[string]any
		gomega.Expect(json.Unmarshal(out.Bytes(), &got)).To(gomega.Succeed())

		raw, err := os.ReadFile("../../testdata/fleet-board/expected.json")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var want map[string]any
		gomega.Expect(json.Unmarshal(raw, &want)).To(gomega.Succeed())

		gomega.Expect(got["header"]).To(gomega.Equal(want["header"]))
		gomega.Expect(got["widths"]).To(gomega.Equal(want["widths"]))
		gomega.Expect(stripAges(got["rows"])).To(gomega.Equal(stripAges(want["rows"])))
	})
})
