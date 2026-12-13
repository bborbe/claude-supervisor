// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("prepares many subjects over one set of shared reads", func() {
	ctx := context.Background()

	ginkgo.It("answers a subject exactly as the unshared Prepare does", func() {
		// The shared path is an optimisation, never a second classification: the
		// rows, the digest and the snapshot must be the ones Prepare returns.
		cfg := prepareConfig()
		plain, err := Prepare(ctx, cfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		shared, err := PrepareShared(ctx, cfg, NewSharedReads(diskTaskSource{}))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(shared.Tasks).To(gomega.Equal(plain.Tasks))
		gomega.Expect(shared.Digest).To(gomega.Equal(plain.Digest))
		gomega.Expect(shared.Snapshot.Branch).To(gomega.Equal(plain.Snapshot.Branch))
		gomega.Expect(shared.Snapshot.Members).To(gomega.Equal(plain.Snapshot.Members))
		gomega.Expect(shared.Holds).To(gomega.Equal(plain.Holds))
	})

	ginkgo.It("scans the vault's tasks once for every subject of the pass", func() {
		reads := NewSharedReads(diskTaskSource{})
		topic := prepareConfig()
		goal := prepareConfig()
		goal.Subject = "Parity Goal"

		_, err := PrepareShared(ctx, topic, reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		prepared, err := PrepareShared(ctx, goal, reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(prepared.Snapshot.Branch).To(gomega.Equal("goal"))
		gomega.Expect(prepared.Tasks).NotTo(gomega.BeEmpty())
		gomega.Expect(reads.TaskScans()).To(gomega.Equal(1))
	})

	ginkgo.It("hands every subject its own rows", func() {
		// Enrichment writes flags onto the rows it is given. A subject that got the
		// scan's own rows would leak its flags into the next subject's.
		reads := NewSharedReads(diskTaskSource{})
		first, err := PrepareShared(ctx, prepareConfig(), reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for i := range first.Tasks {
			first.Tasks[i].Liveness = "tampered"
			first.Tasks[i].Stuck = true
		}

		second, err := PrepareShared(ctx, prepareConfig(), reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		plain, err := Prepare(ctx, prepareConfig())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second.Tasks).To(gomega.Equal(plain.Tasks))
	})

	ginkgo.It("shares no slice between two subjects' rows", func() {
		// The topic and its goal track the same pages. Writing INTO a slice of one
		// subject's row must not reach the other subject's row for the same page.
		reads := NewSharedReads(diskTaskSource{})
		topic, err := PrepareShared(ctx, prepareConfig(), reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		tampered := 0
		for i := range topic.Tasks {
			for j := range topic.Tasks[i].Goals {
				topic.Tasks[i].Goals[j] = "tampered"
				tampered++
			}
			for j := range topic.Tasks[i].BlockedBy {
				topic.Tasks[i].BlockedBy[j] = "tampered"
				tampered++
			}
		}
		gomega.Expect(tampered).To(gomega.BeNumerically(">", 0))

		goalCfg := prepareConfig()
		goalCfg.Subject = "Parity Goal"
		goal, err := PrepareShared(ctx, goalCfg, reads)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		plain, err := Prepare(ctx, goalCfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(goal.Tasks).NotTo(gomega.BeEmpty())
		gomega.Expect(goal.Tasks).To(gomega.Equal(plain.Tasks))
	})

	ginkgo.It("still errors when the subject cannot resolve", func() {
		cfg := prepareConfig()
		cfg.Subject = "Missing Subject"
		_, err := PrepareShared(ctx, cfg, NewSharedReads(diskTaskSource{}))
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no subject page"))
	})

	ginkgo.It("names an unlistable tasks directory instead of reading it as empty", func() {
		// ResolveTracked answers this with an empty set and no error. A caller for
		// whom "no tasks" and "could not read the tasks" differ asks CheckTasks.
		vault := ginkgo.GinkgoT().TempDir()
		reads := NewSharedReads(diskTaskSource{})

		gomega.Expect(reads.CheckTasks(ctx, vault)).To(gomega.HaveOccurred())
		gomega.Expect(reads.CheckTasks(ctx, fixtureVault())).To(gomega.Succeed())
		// Asking again does not scan again.
		gomega.Expect(reads.CheckTasks(ctx, fixtureVault())).To(gomega.Succeed())
		gomega.Expect(reads.TaskScans()).To(gomega.Equal(2))
	})
})

var _ = ginkgo.Describe("answers the in-flight probe from one transcript listing", func() {
	ctx := context.Background()

	// indexed is the config a shared pass hands the probe.
	indexed := func(dir string) Config {
		cfg := Config{TranscriptDir: dir}
		cfg.transcripts = NewSharedReads(diskTaskSource{}).transcriptIndex(dir)
		return cfg
	}

	ginkgo.It("agrees with the per-session glob on every transcript shape", func() {
		dir := ginkgo.GinkgoT().TempDir()
		project := filepath.Join(dir, "-Users-someone-project")
		gomega.Expect(os.MkdirAll(project, 0o700)).To(gomega.Succeed())
		// A nested transcript, a flat one, and a plain file beside the folders.
		gomega.Expect(os.WriteFile(filepath.Join(project, "nested.jsonl"), nil, 0o600)).
			To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "flat.jsonl"), nil, 0o600)).
			To(gomega.Succeed())
		now := fixedNow
		for _, name := range []string{
			filepath.Join(project, "nested.jsonl"), filepath.Join(dir, "flat.jsonl"),
		} {
			gomega.Expect(os.Chtimes(name, now, now)).To(gomega.Succeed())
		}

		for _, session := range []string{"nested", "flat", "absent"} {
			globbed := SessionInFlight(ctx, Config{TranscriptDir: dir}, session, nil, now)
			listed := SessionInFlight(ctx, indexed(dir), session, nil, now)
			gomega.Expect(listed).To(gomega.Equal(globbed), "session %q", session)
		}
		gomega.Expect(SessionInFlight(ctx, indexed(dir), "nested", nil, now)).To(gomega.BeTrue())
		gomega.Expect(SessionInFlight(ctx, indexed(dir), "flat", nil, now)).To(gomega.BeTrue())
		gomega.Expect(SessionInFlight(ctx, indexed(dir), "absent", nil, now)).To(gomega.BeFalse())
	})

	ginkgo.It("reads an unreadable transcript directory as nothing in flight", func() {
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "absent")
		cfg := indexed(missing)
		gomega.Expect(cfg.transcripts).NotTo(gomega.BeNil())
		gomega.Expect(SessionInFlight(ctx, cfg, "s1", nil, fixedNow)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("reads one manager registration", func() {
	ctx := context.Background()

	ginkgo.It("returns the record with its subject and branch normalised", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.json"),
			[]byte(`{"subject":" Parity Goal ","branch":" Goal ","vault":"Personal"}`), 0o600)).
			To(gomega.Succeed())

		record, found, err := ReadRegistration(ctx, dir, "s1")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(record.Subject).To(gomega.Equal("Parity Goal"))
		gomega.Expect(record.Branch).To(gomega.Equal("goal"))
		// The vault is kept as recorded; VaultName is the fold.
		gomega.Expect(record.Vault).To(gomega.Equal("Personal"))
		gomega.Expect(VaultName(record.Vault)).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("answers a session with no record as not found, not as an error", func() {
		_, found, err := ReadRegistration(ctx, ginkgo.GinkgoT().TempDir(), "nobody")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("answers a record it cannot parse as an error, never as empty", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.json"), []byte(`{"subject":`), 0o600)).
			To(gomega.Succeed())

		_, found, err := ReadRegistration(ctx, dir, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("reports the deferred overlay as a fact", func() {
	ginkgo.It("applies wherever Bucket renders a row deferred, and nowhere else", func() {
		deferred := Task{Status: "next", DeferDate: "2099-01-01"}
		label, key := Bucket(fixedNow, nil, deferred)
		gomega.Expect(label).To(gomega.Equal("⏸️ deferred"))
		gomega.Expect(DeferredOverlay(fixedNow, deferred, key)).To(gomega.BeTrue())

		// A raised gate is never hidden by a defer date.
		review := Task{Status: "in_progress", Phase: "human_review", DeferDate: "2099-01-01"}
		_, key = Bucket(fixedNow, nil, review)
		gomega.Expect(DeferredOverlay(fixedNow, review, key)).To(gomega.BeFalse())

		gomega.Expect(DeferredOverlay(fixedNow, Task{Status: "next"}, "ready")).To(gomega.BeFalse())
	})
})
