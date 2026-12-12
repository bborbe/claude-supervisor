// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("rejects a traversal subject", func() {
	ctx := context.Background()

	ginkgo.DescribeTable("refuses a subject that cannot be a safe file name",
		func(subject string) {
			slug, err := Slug(ctx, subject)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(slug).To(gomega.BeEmpty())

			path, err := StatePath(ctx, Config{StateDir: "/state"}, subject)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(path).To(gomega.BeEmpty())
		},
		ginkgo.Entry("parent traversal", "../../etc/x"),
		ginkgo.Entry("dot dot", ".."),
		ginkgo.Entry("dot", "."),
		ginkgo.Entry("empty", ""),
		ginkgo.Entry("slugs to empty", "!!!"),
	)

	ginkgo.It("never yields a path that escapes the state directory", func() {
		path, err := StatePath(ctx, Config{StateDir: "/state"}, "../../etc/x")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(path).To(gomega.BeEmpty())
	})

	ginkgo.It("slugs a benign subject the way the reference does", func() {
		slug, err := Slug(ctx, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(slug).To(gomega.Equal("parity-topic"))
	})

	ginkgo.It("builds the five state paths", func() {
		cfg := Config{StateDir: "/state", SettledDir: "/settled"}
		statePath, err := StatePath(ctx, cfg, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(statePath).To(gomega.Equal(filepath.Join("/state", "parity-topic.json")))

		tickPath, err := TickPath(ctx, cfg, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(tickPath).To(gomega.Equal(filepath.Join("/state", "parity-topic.tick.txt")))

		cardPath, err := CardPath(ctx, cfg, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cardPath).To(gomega.Equal(filepath.Join("/state", "parity-topic.card.json")))

		settledPath, err := SettledPath(ctx, cfg, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(settledPath).To(gomega.Equal(filepath.Join("/settled", "parity-topic.json")))

		cadencePath, err := CadencePath(ctx, cfg, "topic", "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(cadencePath).
			To(gomega.Equal(filepath.Join("/state", "topic--parity-topic.cadence")))
	})

	ginkgo.It("writes per-subject files under OutputDir when one is set", func() {
		// Two gates ticking the same subject slug from different vaults must not
		// share a digest: a flipped digest is a verdict change, which fires the
		// manager wake on every pass. The arm markers stay in the shared StateDir.
		first := Config{StateDir: "/state", OutputDir: "/state/vaults/a"}
		second := Config{StateDir: "/state", OutputDir: "/state/vaults/b"}

		firstState, err := StatePath(ctx, first, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		secondState, err := StatePath(ctx, second, "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(firstState).NotTo(gomega.Equal(secondState))
		gomega.Expect(firstState).To(gomega.Equal(filepath.Join("/state/vaults/a", "parity-topic.json")))

		// The cadence record belongs to the arm, not the gate: it stays shared.
		firstCadence, err := CadencePath(ctx, first, "goal", "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		secondCadence, err := CadencePath(ctx, second, "goal", "Parity Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(firstCadence).To(gomega.Equal(secondCadence))
	})

	ginkgo.It("finds a per-vault rows file when the reader holds no OutputDir", func() {
		// /api/1.0/sweep is built from the flags alone, so it knows no family while
		// each gate writes under <StateDir>/vaults/<vault>. Reading only the flat
		// path answered 503 for every subject on a consolidated daemon, and a 503
		// makes the consumer re-derive the classification this cache exists to
		// replace.
		stateDir := ginkgo.GinkgoT().TempDir()
		perVault := filepath.Join(stateDir, "vaults", "seibert-brogrammers")
		gomega.Expect(os.MkdirAll(perVault, 0o700)).To(gomega.Succeed())
		written := filepath.Join(perVault, "parity-topic.rows.json")
		gomega.Expect(os.WriteFile(written, []byte("[]"), 0o600)).To(gomega.Succeed())

		reader := Config{StateDir: stateDir}
		found, err := RowsPathForRead(ctx, reader, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(written))
	})

	// The verdict route has the same reader/writer split as the rows route, and
	// without this fallback it answered 503 for every subject on a consolidated
	// daemon — caught in review before it shipped, which is why the test exists.
	ginkgo.It("finds a per-vault state file when the reader holds no OutputDir", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		perVault := filepath.Join(stateDir, "vaults", "private-personal")
		gomega.Expect(os.MkdirAll(perVault, 0o700)).To(gomega.Succeed())
		written := filepath.Join(perVault, "parity-topic.json")
		gomega.Expect(os.WriteFile(written, []byte(`{"digest":"d1"}`), 0o600)).To(gomega.Succeed())

		found, err := StatePathForRead(ctx, Config{StateDir: stateDir}, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(written))
	})

	ginkgo.It("prefers its own rows file when the reader does hold an OutputDir", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		own := filepath.Join(stateDir, "vaults", "a")
		gomega.Expect(os.MkdirAll(own, 0o700)).To(gomega.Succeed())
		ownFile := filepath.Join(own, "parity-topic.rows.json")
		gomega.Expect(os.WriteFile(ownFile, []byte("[]"), 0o600)).To(gomega.Succeed())
		other := filepath.Join(stateDir, "vaults", "b")
		gomega.Expect(os.MkdirAll(other, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(other, "parity-topic.rows.json"), []byte("[]"), 0o600)).
			To(gomega.Succeed())

		found, err := RowsPathForRead(ctx, Config{StateDir: stateDir, OutputDir: own}, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(ownFile))
	})

	// The live defect of 2026-12-11: the flat directory stopped being written when
	// the per-family split landed, but its stale files shadowed every fresh
	// per-family file, so the route answered 503 with a four-day-old age while a
	// fresh copy sat one directory away.
	ginkgo.It("prefers a fresh per-vault rows file over an older flat one", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		flat := filepath.Join(stateDir, "parity-topic.rows.json")
		gomega.Expect(os.WriteFile(flat, []byte("[]"), 0o600)).To(gomega.Succeed())
		perVault := filepath.Join(stateDir, "vaults", "private-personal")
		gomega.Expect(os.MkdirAll(perVault, 0o700)).To(gomega.Succeed())
		fresh := filepath.Join(perVault, "parity-topic.rows.json")
		gomega.Expect(os.WriteFile(fresh, []byte("[]"), 0o600)).To(gomega.Succeed())
		// The flat file is made OLDER than the per-vault one, which is the shape
		// every legacy slug has on disk.
		old := time.Now().Add(-96 * time.Hour)
		gomega.Expect(os.Chtimes(flat, old, old)).To(gomega.Succeed())

		found, err := RowsPathForRead(ctx, Config{StateDir: stateDir}, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(fresh))
	})

	ginkgo.It("prefers a fresh per-vault state file over an older flat one", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		flat := filepath.Join(stateDir, "parity-topic.json")
		gomega.Expect(os.WriteFile(flat, []byte(`{"digest":"old"}`), 0o600)).To(gomega.Succeed())
		perVault := filepath.Join(stateDir, "vaults", "private-personal")
		gomega.Expect(os.MkdirAll(perVault, 0o700)).To(gomega.Succeed())
		fresh := filepath.Join(perVault, "parity-topic.json")
		gomega.Expect(os.WriteFile(fresh, []byte(`{"digest":"new"}`), 0o600)).To(gomega.Succeed())
		old := time.Now().Add(-96 * time.Hour)
		gomega.Expect(os.Chtimes(flat, old, old)).To(gomega.Succeed())

		found, err := StatePathForRead(ctx, Config{StateDir: stateDir}, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(fresh))
	})

	// SC3: a slug two families both track must not cross-serve once the caller
	// names its family.
	ginkgo.It("serves only the named family when the reader is scoped", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		for _, family := range []string{"private-personal", "seibert-brogrammers"} {
			dir := filepath.Join(stateDir, "vaults", family)
			gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(dir, "parity-topic.rows.json"), []byte("[]"), 0o600)).
				To(gomega.Succeed())
		}

		scoped, err := WithFamilyOutput(ctx, Config{StateDir: stateDir}, "seibert-brogrammers")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		found, err := RowsPathForRead(ctx, scoped, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(
			filepath.Join(stateDir, "vaults", "seibert-brogrammers", "parity-topic.rows.json")))
		gomega.Expect(FamilyFromPath(scoped, found)).To(gomega.Equal("seibert-brogrammers"))
	})

	ginkgo.DescribeTable("refuses a family name that would escape the vaults root",
		func(family string) {
			_, err := WithFamilyOutput(ctx, Config{StateDir: "/state"}, family)
			gomega.Expect(err).To(gomega.HaveOccurred())
		},
		ginkgo.Entry("parent reference", "../private-personal"),
		ginkgo.Entry("separator", "a/b"),
		ginkgo.Entry("empty", ""),
	)

	// The flat primary's directory is the PARENT of <StateDir>/vaults, so a naive
	// Rel answers "..". Reporting that as a family name would name a family that
	// does not exist — and scoping a second read by it resolves the flat directory
	// again, which is how the verdict route paired one vault's rows with another's
	// digest.
	ginkgo.It("names no family for a flat primary path", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		flat := filepath.Join(stateDir, "parity-topic.rows.json")

		gomega.Expect(FamilyFromPath(Config{StateDir: stateDir}, flat)).To(gomega.BeEmpty())
	})

	ginkgo.It("names the family of a per-vault path", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		perVault := filepath.Join(stateDir, "vaults", "private-personal", "parity-topic.rows.json")

		gomega.Expect(FamilyFromPath(Config{StateDir: stateDir}, perVault)).
			To(gomega.Equal("private-personal"))
	})

	// The flat primary is returned when nothing exists, so the caller's own stat
	// fails and its "nothing has written this" reason survives.
	ginkgo.It("returns the flat primary when no candidate exists", func() {
		stateDir := ginkgo.GinkgoT().TempDir()

		found, err := RowsPathForRead(ctx, Config{StateDir: stateDir}, "Parity Topic")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.Equal(filepath.Join(stateDir, "parity-topic.rows.json")))
	})
})
