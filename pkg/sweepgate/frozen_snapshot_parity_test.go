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

// frozenSnapshotVault is the checked-in frozen snapshot the parity fixture runs on.
//
// It is the fixture the parent task's SC1 names: one frozen vault carrying the
// eight task shapes, each asserted to reach its own bucket, and the row set the
// file scan produces diffed against the vault-api read of the SAME pages.
func frozenSnapshotVault() string {
	return filepath.Join("..", "..", "testdata", "sweepgate", "frozen-snapshot")
}

// frozenSnapshotConfig builds a config over the frozen snapshot with fresh
// state/heartbeat/feed roots the test controls.
func frozenSnapshotConfig(root, subject string) Config {
	return withDiskSources(Config{
		Vault:            frozenSnapshotVault(),
		Subject:          subject,
		StateDir:         filepath.Join(root, "state"),
		SettledDir:       filepath.Join(root, "settled"),
		FeedDir:          filepath.Join(root, "feed"),
		HoldsPath:        filepath.Join(root, "holds.json"),
		PredispatchDir:   filepath.Join(root, "predispatch"),
		WorkerManagerDir: filepath.Join(root, "worker-manager"),
		RegistryDir:      filepath.Join(root, "registry"),
		HeartbeatDir:     filepath.Join(root, "heartbeat"),
		ToolMarkerDir:    filepath.Join(root, "tool-marker"),
		TranscriptDir:    filepath.Join(root, "transcript"),
		StoreURL:         "http://127.0.0.1:1",
		Now:              fixedClock(),
		Interval:         DefaultInterval,
		ReadTimeout:      DefaultReadTimeout,
	})
}

// seedParkedSession writes the two state inputs that make parked-session-0001
// resolve to `parked`: a fresh heartbeat (TTL measured against the injected
// clock, so its mtime is pinned to the same instant) and an open permission gate
// in the per-session event log.
func seedParkedSession(root string) {
	const sid = "parked-session-0001"
	heartbeat := filepath.Join(root, "heartbeat")
	feed := filepath.Join(root, "feed")
	gomega.Expect(os.MkdirAll(heartbeat, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(feed, 0o755)).To(gomega.Succeed())

	hb := filepath.Join(heartbeat, sid+".json")
	gomega.Expect(os.WriteFile(hb, []byte("{}"), 0o644)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(hb, fixedNow, fixedNow)).To(gomega.Succeed())

	line := `{"type":"open","item_id":"item-1","session_id":"` + sid +
		`","kind":"permission","event":"PermissionRequest","detail":"seeded park"}` + "\n"
	gomega.Expect(os.WriteFile(
		filepath.Join(feed, sid+".events.jsonl"), []byte(line), 0o644,
	)).To(gomega.Succeed())
}

// reportRowDiff writes every differing row to stdout before the assertion fires,
// so a parity failure names the field rather than a truncated slice.
func reportRowDiff(subject string, want, got []string) {
	if len(want) == len(got) {
		same := true
		for i := range want {
			if want[i] != got[i] {
				same = false
			}
		}
		if same {
			return
		}
	}
	ginkgo.GinkgoWriter.Printf("subject=%q disk_rows=%d api_rows=%d", subject, len(want), len(got))
	for i := 0; i < len(want) || i < len(got); i++ {
		var w, g string
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if w != g {
			ginkgo.GinkgoWriter.Printf("diff subject=%q row=%d\n  disk=%q\n  api =%q", subject, i, w, g)
		}
	}
}

var _ = ginkgo.Describe("the frozen-snapshot parity fixture", func() {
	ctx := context.Background()

	ginkgo.It("carries the eight task shapes and each reaches its own bucket", func() {
		root := ginkgo.GinkgoT().TempDir()
		seedParkedSession(root)
		cfg := frozenSnapshotConfig(root, "Snapshot Topic")
		prepared, err := Prepare(ctx, cfg)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(prepared.Snapshot.Branch).To(gomega.Equal("topic"))
		gomega.Expect(prepared.Snapshot.Members).To(gomega.Equal([]string{"Snapshot Goal"}))
		gomega.Expect(prepared.Tasks).NotTo(gomega.BeEmpty(),
			"an empty fixture would make the row diff vacuously empty")

		byName := map[string]Task{}
		for _, task := range prepared.Tasks {
			byName[task.Name] = task
		}

		// 1. terminal task
		gomega.Expect(byName["Terminal Task"].Status).To(gomega.Equal("completed"))
		// 2. blocked task — blocker outside the tracked set stays unmet
		gomega.Expect(byName["Blocked Task"].BlockedByUnmet).To(gomega.ContainElement("Outside Blocker Task"))
		gomega.Expect(byName["Blocked Task"].BlockedUpstream).To(gomega.BeTrue())
		// 3. parked task — seeded heartbeat + open gate -> parked liveness
		gomega.Expect(byName["Parked Task"].Liveness).To(gomega.Equal(LivenessParked))
		// 4. flagged task — operator approval
		gomega.Expect(byName["Flagged Task"].OperatorFlagged).To(gomega.BeTrue())
		// 7. progress-fingerprint task
		gomega.Expect(byName["Progress Task"].ProgressHash).NotTo(gomega.Equal(ProgressHash("")))
		// 8. checkbox task — ticked, unticked and struck
		gomega.Expect(byName["Checkbox Task"].Met).To(gomega.Equal("1/2"))
		// the scalar-goals shape — the vault writes `goals: '[[Name]]'` as a
		// quoted scalar on some pages, and the map-side reader must reduce it too
		gomega.Expect(byName["Scalar Goals Task"].Goals).To(gomega.Equal([]string{"Snapshot Goal"}))

		buckets := map[string]string{}
		for _, task := range prepared.Tasks {
			_, key := Bucket(fixedNow, prepared.Holds, task)
			buckets[task.Name] = key
		}
		gomega.Expect(buckets["Terminal Task"]).To(gomega.Equal("done"))
		gomega.Expect(buckets["Blocked Task"]).To(gomega.Equal("upstream"))
		gomega.Expect(buckets["Parked Task"]).To(gomega.Equal("waiting"))
		gomega.Expect(buckets["Flagged Task"]).To(gomega.Equal("ready"))
		// Progress Task records `claude_session_id: progress-session-0001` with no
		// live session seeded — ownerless with a recorded id — so it is orphaned.
		gomega.Expect(buckets["Progress Task"]).To(gomega.Equal("orphaned"))
		// Checkbox Task records `claude_session_id: checkbox-session-0001` with no
		// live session seeded: an ownerless in_progress row with a recorded id is
		// orphaned (the reader's rule; before the orphaned arm the gate fell to
		// progressing).
		gomega.Expect(buckets["Checkbox Task"]).To(gomega.Equal("orphaned"))

		// 5. a goal with members and 6. a topic each resolve to their own branch.
		branch, members, err := ResolveSubject(
			ctx, diskSubjectSource{}, frozenSnapshotVault(), "Snapshot Goal")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(branch).To(gomega.Equal("goal"))
		gomega.Expect(members).To(gomega.Equal([]string{"Snapshot Goal"}))

		goalTasks, err := ResolveTracked(ctx, diskTaskSource{}, frozenSnapshotVault(), members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(goalTasks).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("changes a task's # Progress fingerprint when its Progress section changes", func() {
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		copyTree(vault, frozenSnapshotVault())
		path := filepath.Join(vault, "25 Tasks", "Progress Task.md")

		before, ok, err := ReadTask(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())

		raw, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		updated := string(raw) + "- 2026-12-15: one more progress step.\n"
		gomega.Expect(os.WriteFile(path, []byte(updated), 0o644)).To(gomega.Succeed())

		after, ok, err := ReadTask(ctx, path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(after.ProgressHash).NotTo(gomega.Equal(before.ProgressHash),
			"a # Progress append must move the fingerprint")
	})

	ginkgo.It("diffs the file-scan and vault-api row sets to empty on the frozen snapshot", func() {
		vault := frozenSnapshotVault()
		_, members, err := ResolveSubject(ctx, diskSubjectSource{}, vault, "Snapshot Topic")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		fromDisk, err := ResolveTracked(ctx, diskTaskSource{}, vault, members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(fromDisk).NotTo(gomega.BeEmpty(),
			"an empty row set would make the diff vacuously empty")
		gomega.Expect(fromIndex).To(gomega.HaveLen(len(fromDisk)))
		gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromDisk)),
			"a field the index reader loses shows up here as a diff, not as agreement")
	})

	ginkgo.It("diffs the same row sets over an external snapshot when SWEEPGATE_FROZEN_SNAPSHOT is set", func() {
		vault := os.Getenv("SWEEPGATE_FROZEN_SNAPSHOT")
		if vault == "" {
			ginkgo.Skip("SWEEPGATE_FROZEN_SNAPSHOT not set — the checked-in fixture is the CI oracle")
		}
		for _, subject := range []string{
			"Echo Sky Run",
			"The Strategy Factory Decides What a Rule Can Decide",
		} {
			_, members, err := ResolveSubject(ctx, diskSubjectSource{}, vault, subject)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			fromDisk, err := ResolveTracked(ctx, diskTaskSource{}, vault, members)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, members)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(fromDisk).NotTo(gomega.BeEmpty())
			reportRowDiff(subject, rowKeys(fromDisk), rowKeys(fromIndex))
			gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromDisk)),
				"subject %q must diff to empty on the frozen snapshot", subject)
			ginkgo.GinkgoWriter.Printf("subject=%q rows=%d diff=empty\n", subject, len(fromDisk))
		}
	})
})
