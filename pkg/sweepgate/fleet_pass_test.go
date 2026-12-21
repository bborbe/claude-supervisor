// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetsnapshot"
)

var _ = ginkgo.Describe("fleetSnapshotPass", func() {
	ctx := context.Background()

	// The store path is the env override, so each spec drives a temp file rather
	// than the live snapshot.
	var store string
	var stderr *bytes.Buffer

	ginkgo.BeforeEach(func() {
		store = filepath.Join(ginkgo.GinkgoT().TempDir(), "fleet-snapshot.json")
		ginkgo.GinkgoT().Setenv("FLEET_SNAPSHOT_PATH", store)
		stderr = &bytes.Buffer{}
	})

	cfgWith := func() Config { return Config{Now: fixedClock()} }

	preparedFor := func(sessionID, status string) Prepared {
		return Prepared{
			Tasks: []Task{{
				Name:       "A Task",
				SessionIDs: []string{sessionID},
				Mtime:      fixedNow,
			}},
			Registry: map[string]RegistryRecord{sessionID: {Status: status}},
		}
	}

	writeStore := func(snap fleetsnapshot.Snapshot) {
		raw, err := json.Marshal(snap)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(store, raw, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("merges every subject in the pass and writes the store once", func() {
		// The fleet-wide store is one document: persisting it per subject re-read
		// and re-encoded the whole 1.2 MB file once per subject (212 MB of a 150 s
		// profile on pid 20119, 2026-12-21).
		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		pass.add(ctx, cfgWith(), preparedFor("s2", "idle"), stderr)

		_, err := os.Stat(store)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(), "nothing is written until persist")

		pass.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions).To(gomega.HaveKey("s1"))
		gomega.Expect(snap.Sessions).To(gomega.HaveKey("s2"))
	})

	ginkgo.It("accumulates the counter across passes as the per-tick path did", func() {
		first := newFleetSnapshotPass()
		first.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		first.persist(ctx, cfgWith(), stderr)

		second := newFleetSnapshotPass()
		second.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		second.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions["s1"].StallCount).To(gomega.Equal(1))
	})

	ginkgo.It("keeps another writer's update written while the pass ran", func() {
		// The store is shared with every other vault family's gate (one TickRunner
		// per family), and a pass runs for minutes. Persisting the pass-start
		// snapshot would overwrite the other family's rows.
		writeStore(fleetsnapshot.Snapshot{
			SweptAt: "2026-12-21T16:00:00Z",
			Sessions: map[string]fleetsnapshot.Entry{
				"other": {Name: "Other Task", Status: "busy", TaskFile: "Other Task", TaskMtime: "t0", StallCount: 3},
			},
		})
		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)

		// Another family persists during this pass: its entry advances and a new
		// session appears.
		writeStore(fleetsnapshot.Snapshot{
			SweptAt: "2026-12-21T16:05:00Z",
			Sessions: map[string]fleetsnapshot.Entry{
				"other": {Name: "Other Task", Status: "busy", TaskFile: "Other Task", TaskMtime: "t0", StallCount: 4},
				"b2":    {Name: "B Task", Status: "busy", TaskFile: "B Task", TaskMtime: "t0", StallCount: 1},
			},
		})

		pass.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions["s1"].Name).To(gomega.Equal("A Task"), "this pass's entry is written")
		gomega.Expect(snap.Sessions["other"].StallCount).To(gomega.Equal(4),
			"the concurrent writer's update must survive")
		gomega.Expect(snap.Sessions).To(gomega.HaveKey("b2"),
			"the concurrent writer's new session must survive")
	})

	ginkgo.It("keeps an entry another writer added while the pass ran", func() {
		// base lacks the id; another family adds a roster-only entry for it during
		// the pass; this pass also has it (task-owned). Their write is the later
		// one, so theirs survives.
		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)

		writeStore(fleetsnapshot.Snapshot{
			SweptAt: "2026-12-21T16:05:00Z",
			Sessions: map[string]fleetsnapshot.Entry{
				"s1": {Status: "busy", StallCount: 0},
			},
		})

		pass.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions["s1"].TaskFile).To(gomega.BeEmpty(),
			"the later roster-only entry must survive")
	})

	ginkgo.It("quarantines a store corrupted while the pass ran", func() {
		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		const corrupt = `{"swept_at":"x","sessions":{}}}`
		gomega.Expect(os.WriteFile(store, []byte(corrupt), 0o600)).To(gomega.Succeed())

		pass.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions).To(gomega.HaveKey("s1"))
		quarantined, err := filepath.Glob(store + ".corrupt-*")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(quarantined).To(gomega.HaveLen(1))
	})

	ginkgo.It("writes nothing when no subject ticked", func() {
		newFleetSnapshotPass().persist(ctx, cfgWith(), stderr)
		_, err := os.Stat(store)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("quarantines a corrupt store once at the first subject", func() {
		const corrupt = `{"swept_at":"x","sessions":{}}}`
		gomega.Expect(os.WriteFile(store, []byte(corrupt), 0o600)).To(gomega.Succeed())

		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		pass.add(ctx, cfgWith(), preparedFor("s2", "idle"), stderr)
		pass.persist(ctx, cfgWith(), stderr)

		snap, err := fleetsnapshot.Load(ctx, store)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(snap.Sessions).To(gomega.HaveKey("s1"))
		quarantined, err := filepath.Glob(store + ".corrupt-*")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(quarantined).To(gomega.HaveLen(1))
	})

	ginkgo.It("logs a failed persist on stderr", func() {
		// A directory at the store path makes Load fail, which Persist refuses.
		gomega.Expect(os.Mkdir(store, 0o750)).To(gomega.Succeed())

		pass := newFleetSnapshotPass()
		pass.add(ctx, cfgWith(), preparedFor("s1", "busy"), stderr)
		pass.persist(ctx, cfgWith(), stderr)

		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("could not persist fleet snapshot"))
	})
})
