// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("resume churn cap", func() {
	base := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)

	ginkgo.Describe("resumeChurnTracker", func() {
		ginkgo.It("does not withhold on first sight", func() {
			tracker := newResumeChurnTracker(ginkgo.GinkgoT().TempDir())
			count, held := tracker.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(count).To(gomega.Equal(0))
		})

		ginkgo.It("counts consecutive resumes and withholds the fourth", func() {
			tracker := newResumeChurnTracker(ginkgo.GinkgoT().TempDir())
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(1))
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(2))
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(3))

			count, held := tracker.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(count).To(gomega.Equal(resumeChurnLimit))
		})

		ginkgo.It("does not withhold the third resume", func() {
			tracker := newResumeChurnTracker(ginkgo.GinkgoT().TempDir())
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(1))
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(2))

			_, held := tracker.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("restarts the count at 1 when the fingerprint moves", func() {
			tracker := newResumeChurnTracker(ginkgo.GinkgoT().TempDir())
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(1))
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(2))
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(3))

			// The row wrote its `# Progress` section: the next resume is not a
			// churn resume, so it restarts the count instead of being withheld.
			_, held := tracker.Withheld("row", "h2|1/3")
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(tracker.Record("row", "h2|1/3", base)).To(gomega.Equal(1))
		})

		ginkgo.It("withholds a row whose fingerprint has not moved", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, "row", "h1|1/3", resumeChurnLimit, base)

			tracker := newResumeChurnTracker(dir)
			count, held := tracker.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(count).To(gomega.Equal(resumeChurnLimit))
		})

		ginkgo.It("does not withhold a seeded row whose fingerprint has moved", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, "row", "h1|1/3", resumeChurnLimit, base)

			tracker := newResumeChurnTracker(dir)
			_, held := tracker.Withheld("row", "h2|1/3")
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("Withheld never writes the state file", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, "row", "h1|1/3", resumeChurnLimit, base)
			path := filepath.Join(dir, resumeChurnFileName)
			before, err := os.ReadFile(path)
			gomega.Expect(err).To(gomega.BeNil())

			tracker := newResumeChurnTracker(dir)
			_, _ = tracker.Withheld("row", "h1|1/3")
			_, _ = tracker.Withheld("new", "h9|0/3")

			after, err := os.ReadFile(path)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(after).To(gomega.Equal(before))
		})

		ginkgo.It("resumes the count across a restart", func() {
			dir := ginkgo.GinkgoT().TempDir()
			first := newResumeChurnTracker(dir)
			gomega.Expect(first.Record("row", "h1|1/3", base)).To(gomega.Equal(1))
			gomega.Expect(first.Record("row", "h1|1/3", base)).To(gomega.Equal(2))
			gomega.Expect(first.Record("row", "h1|1/3", base)).To(gomega.Equal(3))

			second := newResumeChurnTracker(dir)
			_, held := second.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeTrue())
		})

		ginkgo.It("survives a null state file without panicking", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.WriteFile(
				filepath.Join(dir, resumeChurnFileName), []byte("null"), 0o600,
			)).To(gomega.Succeed())

			tracker := newResumeChurnTracker(dir)
			_, held := tracker.Withheld("row", "h1|1/3")
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(tracker.Record("row", "h1|1/3", base)).To(gomega.Equal(1))
		})
	})

	ginkgo.Describe("resumeChurnHold", func() {
		churnRow := FlaggedRow{
			Kind:         "task",
			Vault:        "private-personal",
			Name:         "A churning task",
			Phase:        "execution",
			Met:          "1/3",
			ProgressHash: "h1",
		}

		ginkgo.It("skips a row resumed to the cap with no progress", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, churnRow.Key(), progressReading(churnRow), resumeChurnLimit, base)

			tick := &FlaggedTick{CacheDir: dir}
			reason, held := tick.resumeChurnHold(context.Background(), churnRow)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonResumeChurn))
		})

		ginkgo.It("does not skip a row under the cap", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, churnRow.Key(), progressReading(churnRow), resumeChurnLimit-1, base)

			tick := &FlaggedTick{CacheDir: dir}
			_, held := tick.resumeChurnHold(context.Background(), churnRow)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("does not skip a row whose progress moved", func() {
			dir := ginkgo.GinkgoT().TempDir()
			seedResumeChurn(dir, churnRow.Key(), "h0|1/3", resumeChurnLimit, base)

			tick := &FlaggedTick{CacheDir: dir}
			_, held := tick.resumeChurnHold(context.Background(), churnRow)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("does not skip a row the tick has never resumed", func() {
			tick := &FlaggedTick{CacheDir: ginkgo.GinkgoT().TempDir()}
			_, held := tick.resumeChurnHold(context.Background(), churnRow)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		// A row whose session directory is gone has no session left to churn: the
		// counter describes a conversation that no longer exists, so resuming it is
		// a fresh start, not a repeat. Holding it would be permanent — the
		// fingerprint reads the row's own page, and no session exists to move it.
		// The counter is seeded at the cap for the row's exact signal, so a row that
		// reached the tracker would hold; without the seed the first sighting fails
		// open and the spec would pass on the pre-change code.
		ginkgo.It("does not hold a row whose session store is gone", func() {
			dir := ginkgo.GinkgoT().TempDir()
			root := filepath.Join(dir, "sessions")
			gomega.Expect(os.MkdirAll(root, 0o700)).To(gomega.Succeed())

			row := churnRow
			row.SessionID = "gone-session-1"
			seedResumeChurn(dir, row.Key(), progressReading(row), resumeChurnLimit, base)

			tick := &FlaggedTick{CacheDir: dir, Sessions: NewSessionStore(root)}
			reason, held := tick.resumeChurnHold(context.Background(), row)
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(reason).To(gomega.Equal(""))
		})

		// The control: a row whose session directory EXISTS is still held at the cap.
		// Without this the spec above would pass on a guard that never held anything.
		ginkgo.It("still holds a row whose session directory exists", func() {
			dir := ginkgo.GinkgoT().TempDir()
			root := filepath.Join(dir, "sessions")
			gomega.Expect(os.MkdirAll(root, 0o700)).To(gomega.Succeed())

			row := churnRow
			row.SessionID = "live-session-1"
			tick := &FlaggedTick{CacheDir: dir, Sessions: NewSessionStore(root)}
			gomega.Expect(os.MkdirAll(tick.Sessions.Dir(row.SessionID), 0o700)).To(gomega.Succeed())
			seedResumeChurn(dir, row.Key(), progressReading(row), resumeChurnLimit, base)

			reason, held := tick.resumeChurnHold(context.Background(), row)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonResumeChurn))
		})

		// A manager row (goal/topic) has no task page, so its progressReading is
		// the constant "|" and can never move. The churn guard must never hold it —
		// the same rule liveRowChanged applies to the stall clock.
		ginkgo.It("never holds a manager row (goal/topic) whose fingerprint is the constant \"|\"", func() {
			for _, kind := range []string{"goal", "topic"} {
				dir := ginkgo.GinkgoT().TempDir()
				managerRow := FlaggedRow{Kind: kind, Vault: "private-personal", Name: "A manager row"}
				gomega.Expect(progressReading(managerRow)).To(gomega.Equal("|"))
				seedResumeChurn(dir, managerRow.Key(), progressReading(managerRow), resumeChurnLimit, base)

				tick := &FlaggedTick{CacheDir: dir}
				_, held := tick.resumeChurnHold(context.Background(), managerRow)
				gomega.Expect(held).To(gomega.BeFalse(), "kind %q must never be churn-held", kind)
			}
		})
	})

	// The gate and the counter are only useful together: a gate with no recorder
	// never fires, and a recorder with no gate never stops anything. This spec drives
	// the real open path (commitOpened) rather than the tracker directly, so deleting
	// the recordResume call in commitOpened fails here.
	ginkgo.Describe("commitOpened", func() {
		ginkgo.It("counts an opened row and withholds the next resume at the cap", func() {
			tick := &FlaggedTick{CacheDir: ginkgo.GinkgoT().TempDir()}
			row := FlaggedRow{
				Kind:         "task",
				Vault:        "private-personal",
				Name:         "A churning task",
				Phase:        "execution",
				Met:          "1/3",
				ProgressHash: "h1",
			}
			ctx := context.Background()

			for i := 0; i < resumeChurnLimit; i++ {
				tick.commitOpened(ctx, row, false, base)
			}

			reason, held := tick.resumeChurnHold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(reasonResumeChurn))
		})

		ginkgo.It("restarts the count when the opened row has moved", func() {
			tick := &FlaggedTick{CacheDir: ginkgo.GinkgoT().TempDir()}
			row := FlaggedRow{Kind: "task", Met: "1/3", ProgressHash: "h1"}
			ctx := context.Background()

			for i := 0; i < resumeChurnLimit; i++ {
				tick.commitOpened(ctx, row, false, base)
			}
			moved := row
			moved.ProgressHash = "h2"
			tick.commitOpened(ctx, moved, false, base)

			_, held := tick.resumeChurnHold(ctx, moved)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		// The record side must skip a manager row too: without this, a manager
		// resumed every tick would climb 3→4→5 forever even after the hold is gone.
		ginkgo.It("does not count resumes for a manager row (counter stays frozen)", func() {
			tick := &FlaggedTick{CacheDir: ginkgo.GinkgoT().TempDir()}
			row := FlaggedRow{Kind: "goal", Vault: "private-personal", Name: "A manager row"}
			ctx := context.Background()
			for i := 0; i < resumeChurnLimit+2; i++ {
				tick.commitOpened(ctx, row, false, base)
			}
			_, held := tick.resumeChurnHold(ctx, row)
			gomega.Expect(held).To(gomega.BeFalse())
		})
	})
})

// seedResumeChurn writes one row's counter into a tracker's state file, so a spec
// can start a row at the cap without resuming it three times.
func seedResumeChurn(dir, key, fingerprint string, consecutive int, since time.Time) {
	body, err := json.Marshal(map[string]resumeChurnStamp{
		key: {Fingerprint: fingerprint, Consecutive: consecutive, Since: since},
	})
	gomega.Expect(err).To(gomega.BeNil())
	gomega.Expect(os.WriteFile(
		filepath.Join(dir, resumeChurnFileName), body, 0o600,
	)).To(gomega.Succeed())
}
