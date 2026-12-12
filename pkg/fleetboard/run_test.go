// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"bytes"
	"context"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("Run reads its sources once", func() {
	// The heartbeat store is live and its TTL is measured against `now`, so two reads
	// seconds apart can disagree: a stamp the first read kept can age out of the
	// second. When the row set is built from one read and the coverage assertion from
	// another, the dropped session becomes `rows from neither the registry nor the
	// heartbeat store` and the board exits 1 on a healthy fleet.
	//
	// Measured 2026-12-12: two consecutive live runs failed this way, with a different
	// id each time, while the Python — which reads `read_live()` once into `beat_ids` —
	// rendered normally. The second read here returns nothing, which is that failure
	// made deterministic.
	ginkgo.It("builds the rows and the coverage assertion from one heartbeat read", func() {
		dir, err := filepath.Abs("../../testdata/fleet-board/buckets")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", filepath.Join(dir, "sessions"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
		t.Setenv("ATTENTION_STATE_DIR", filepath.Join(dir, "attention"))
		t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(dir, "sweep"))
		t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(dir, "hb"))

		ctx := context.Background()
		src := fleetboard.DefaultSources(ctx, 20)
		calls := 0
		src.Heartbeat = func() map[string]bool {
			calls++
			if calls == 1 {
				// A worker the registry does not carry: a headless or cluster one.
				return map[string]bool{"99999999-0000-0000-0000-000000000000": true}
			}
			return map[string]bool{}
		}

		var out, errBuf bytes.Buffer
		gomega.Expect(fleetboard.Run(
			ctx,
			fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: 20},
			src,
			&out, &errBuf,
		)).To(gomega.Succeed())
		gomega.Expect(calls).To(gomega.Equal(1), "the heartbeat store is read exactly once")
		gomega.Expect(errBuf.String()).NotTo(gomega.ContainSubstring("COVERAGE FAILURE"))
	})
})
