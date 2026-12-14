// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/exitrecord"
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
		// The transcript root is the FIXTURE, never the developer's real
		// ~/.claude/projects: Fresh walks it, and an unpinned root makes every
		// board spec read (and stat) thousands of live files — measured 2026-12-14,
		// 85 s for one spec.
		t.Setenv("PROJECTS_DIR", filepath.Join(dir, "projects"))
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

	// The exit-record action lines belong to every render, not only to a failed pane
	// read. They were once nested inside the panes-unreadable branch, which hid the
	// unrecorded/unknown lines on every healthy board and dropped the keeper line
	// entirely (chunked review, 2026-12-13, chunk 10).
	ginkgo.It("prints the exit-record lines even when the panes were read", func() {
		dir, err := filepath.Abs("../../testdata/fleet-board/buckets")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", filepath.Join(dir, "sessions"))
		// The transcript root is the FIXTURE, never the developer's real
		// ~/.claude/projects: Fresh walks it, and an unpinned root makes every
		// board spec read (and stat) thousands of live files — measured 2026-12-14,
		// 85 s for one spec.
		t.Setenv("PROJECTS_DIR", filepath.Join(dir, "projects"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
		t.Setenv("ATTENTION_STATE_DIR", filepath.Join(dir, "attention"))
		t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(dir, "sweep"))
		t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(dir, "hb"))

		ctx := context.Background()
		src := fleetboard.DefaultSources(ctx, 20)
		src.Signals = func() fleetboard.Signals {
			s := fleetboard.Signals{}
			// A readable pane list, so the R3 branch is NOT taken.
			s.Panes = map[string]bool{"1": true}
			return s
		}
		src.ExitRecord = func(map[string]string, map[string]string, bool) any {
			return exitrecord.Coverage{
				Unrecorded: []exitrecord.Row{{SessionID: "m1", Name: "A Goal Manager", Pane: "9", Line: "⚠️ UNRECORDED: A Goal Manager — pane 9"}},
			}
		}

		var out, errBuf bytes.Buffer
		gomega.Expect(fleetboard.Run(
			ctx,
			fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: 20},
			src,
			&out, &errBuf,
		)).To(gomega.Succeed())

		gomega.Expect(errBuf.String()).To(gomega.ContainSubstring("⚠️ UNRECORDED: A Goal Manager"))
		gomega.Expect(errBuf.String()).NotTo(gomega.ContainSubstring("wezterm"))
	})

	// The Python calls `wnm.reclassify_idle` / `wnm.task_status_from_closer` /
	// `closer_from_transcript` directly. The port injected them as callbacks and then
	// never wired them, so the production binary rendered `closer not readable` on
	// every row and never promoted an idle record to a question (chunked review,
	// 2026-12-13, chunks 1/2/3 — blocking).
	ginkgo.It("reads a closer from the session's own transcript", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("PROJECTS_DIR", dir)

		sid := "11111111-2222-4333-8444-555555555555"
		proj := filepath.Join(dir, "-Users-b-proj")
		gomega.Expect(os.MkdirAll(proj, 0o750)).To(gomega.Succeed())
		line := `{"type":"assistant","message":{"content":[{"type":"text","text":"done\n\n👤 You: nothing"}]}}`
		gomega.Expect(os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(line+"\n"), 0o600)).To(gomega.Succeed())

		src := fleetboard.DefaultSources(context.Background(), 20)

		gomega.Expect(src.FromTranscript).NotTo(gomega.BeNil(), "DefaultSources must wire the transcript reader")
		gomega.Expect(src.FromTranscript(fleetboard.FeedRecord{SessionID: sid})).To(gomega.Equal("nothing"))
	})
})
