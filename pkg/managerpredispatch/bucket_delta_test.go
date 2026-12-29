// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

func writeClassifierRows(f *bucketFixture, rows []sweepgate.Row) {
	artifact := map[string]any{
		"subject":       "Goal One",
		"vault":         f.vault,
		"classified_at": "2026-12-29T10:00:00+01:00",
		"rows":          rows,
	}
	raw, err := json.MarshalIndent(artifact, "", "  ")
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(f.classifierRowsPath(), raw, 0o644)).To(Succeed())
}

func writePriorSnapshot(f *bucketFixture, tasks map[string]managerpredispatch.SnapshotTask) string {
	snapshot := map[string]any{
		"recorded_at": "2026-12-29T09:45:00+01:00",
		"writer":      "claude-wrapper manager-predispatch",
		"tasks":       tasks,
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	Expect(err).NotTo(HaveOccurred())
	path := filepath.Join(f.root, "prior.snapshot.json")
	Expect(os.WriteFile(path, raw, 0o644)).To(Succeed())
	return path
}

var _ = Describe("manager-predispatch --bucket-delta", func() {
	It("names a row whose bucket moved on a liveness change with no task-file change", func() {
		f := newBucketFixture()
		priorPath := writePriorSnapshot(f, map[string]managerpredispatch.SnapshotTask{
			"Gamma Task": {Bucket: "orphaned", Liveness: "none"},
			"Alpha Task": {Bucket: "ready", Liveness: "none"},
		})
		// This tick's classifier rows: Gamma Task's session resumed (live), so
		// its bucket moved orphaned -> progressing with no task file written.
		writeClassifierRows(f, []sweepgate.Row{
			{Name: "Gamma Task", Bucket: "progressing", Label: "🔄 progressing", Status: "in_progress", Phase: "execution"},
			{Name: "Alpha Task", Bucket: "ready", Label: "🚀 ready-to-start", Status: "next", Phase: "planning"},
		})

		exit, stdout, stderr := f.run("--bucket-delta", "--snapshot", priorPath)
		Expect(exit).To(Equal(0), stderr)
		Expect(stdout).To(Equal("bucket-delta: Gamma Task: orphaned → progressing\n"))
	})

	It("renders no change when no bucket moved", func() {
		f := newBucketFixture()
		priorPath := writePriorSnapshot(f, map[string]managerpredispatch.SnapshotTask{
			"Alpha Task": {Bucket: "ready", Liveness: "none"},
		})
		writeClassifierRows(f, []sweepgate.Row{
			{Name: "Alpha Task", Bucket: "ready", Label: "🚀 ready-to-start", Status: "next", Phase: "planning"},
		})

		exit, stdout, stderr := f.run("--bucket-delta", "--snapshot", priorPath)
		Expect(exit).To(Equal(0), stderr)
		Expect(stdout).To(Equal("bucket-delta: no change\n"))
	})

	It("renders uncomputable when the prior snapshot carries no bucket field", func() {
		f := newBucketFixture()
		priorPath := writePriorSnapshot(f, map[string]managerpredispatch.SnapshotTask{
			"Alpha Task": {Bucket: "", Liveness: "none"},
		})
		writeClassifierRows(f, []sweepgate.Row{
			{Name: "Alpha Task", Bucket: "ready", Label: "🚀 ready-to-start", Status: "next", Phase: "planning"},
		})

		exit, stdout, stderr := f.run("--bucket-delta", "--snapshot", priorPath)
		Expect(exit).To(Equal(0), stderr)
		Expect(stdout).To(ContainSubstring("bucket-delta: uncomputable"))
		Expect(stdout).NotTo(ContainSubstring("no change"))
	})

	It("refuses when no snapshot path is given", func() {
		f := newBucketFixture()
		exit, _, stderr := f.run("--bucket-delta")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("--snapshot"))
	})
})

var _ = Describe("BucketMoves agrees with the model-free gate's Bucket / Classify", func() {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	It("names the same bucket key the gate's Bucket returns for the liveness-only move", func() {
		// SC3: the same liveness-only change fed to the gate. The prior row is
		// orphaned (no live owner); the current row is live, so Bucket says
		// progressing.
		priorTask := sweepgate.Task{
			Name: "Gamma Task", Status: "in_progress", Phase: "execution",
			Session: "dead-session-0001", Liveness: sweepgate.LivenessNone,
		}
		currentTask := priorTask
		currentTask.Liveness = sweepgate.LivenessLive

		_, priorKey := sweepgate.Bucket(now, map[string]sweepgate.Hold{}, priorTask)
		_, currentKey := sweepgate.Bucket(now, map[string]sweepgate.Hold{}, currentTask)
		Expect(priorKey).To(Equal("orphaned"))
		Expect(currentKey).To(Equal("progressing"))

		rows := []sweepgate.Row{{
			Name: "Gamma Task", Bucket: currentKey, Label: "🔄 progressing",
			Status: "in_progress", Phase: "execution",
		}}
		prior := map[string]managerpredispatch.SnapshotTask{
			"Gamma Task": {Bucket: priorKey, Liveness: sweepgate.LivenessNone},
		}
		moves, comparable := managerpredispatch.BucketMoves(prior, rows)
		Expect(comparable).To(BeTrue())
		Expect(moves).To(HaveLen(1))
		Expect(moves[0]).To(Equal(managerpredispatch.BucketMove{
			Name: "Gamma Task", From: priorKey, To: currentKey,
		}))
		Expect(moves[0].To).To(Equal(currentKey))
		Expect(managerpredispatch.RenderBucketDelta(moves, comparable)).NotTo(Equal("no change"))
	})

	It("renders no change only when no shared row moved and the snapshot is comparable", func() {
		rows := []sweepgate.Row{{Name: "Alpha Task", Bucket: "ready"}}
		prior := map[string]managerpredispatch.SnapshotTask{
			"Alpha Task": {Bucket: "ready"},
		}
		moves, comparable := managerpredispatch.BucketMoves(prior, rows)
		Expect(comparable).To(BeTrue())
		Expect(moves).To(BeEmpty())
		Expect(managerpredispatch.RenderBucketDelta(moves, comparable)).To(Equal("no change"))
	})

	It("treats a row arriving only in the current rows as an arrival, not a move", func() {
		rows := []sweepgate.Row{
			{Name: "Alpha Task", Bucket: "ready"},
			{Name: "New Task", Bucket: "progressing"},
		}
		prior := map[string]managerpredispatch.SnapshotTask{
			"Alpha Task": {Bucket: "ready"},
		}
		moves, comparable := managerpredispatch.BucketMoves(prior, rows)
		Expect(comparable).To(BeTrue())
		Expect(moves).To(BeEmpty())
	})

	It("reads an old snapshot with no bucket field as uncomputable, never no change", func() {
		rows := []sweepgate.Row{{Name: "Alpha Task", Bucket: "ready"}}
		prior := map[string]managerpredispatch.SnapshotTask{
			"Alpha Task": {Bucket: "", Liveness: "none"},
		}
		moves, comparable := managerpredispatch.BucketMoves(prior, rows)
		Expect(comparable).To(BeFalse())
		Expect(moves).To(BeEmpty())
		rendered := managerpredispatch.RenderBucketDelta(moves, comparable)
		Expect(rendered).To(ContainSubstring("uncomputable"))
		Expect(rendered).NotTo(Equal("no change"))
	})
})
