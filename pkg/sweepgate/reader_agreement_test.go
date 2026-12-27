// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The four fixtures SC2 pins: an orphaned row, an external wait, a human wait
// and a name containing `.md`. Each one is a class the sweep gate and the sweep
// reader disagreed on (task 3c59cb6d-98a1-4689-86a8-7316efa7c65a), and each
// expectation is the bucket SC1 settled as correct — so the same assertion
// fails if the gate regresses to its old answer.
var _ = ginkgo.Describe("agrees with the sweep reader on the settled fixtures", func() {
	emptyHolds := map[string]Hold{}

	ginkgo.DescribeTable("classifies the settled fixture to the reader's bucket",
		func(task Task, wantLabel, wantKey string) {
			label, key := Bucket(fixedNow, emptyHolds, task)
			gomega.Expect(key).To(gomega.Equal(wantKey))
			gomega.Expect(label).To(gomega.Equal(wantLabel))
		},
		ginkgo.Entry("an ownerless in_progress row with a recorded id is orphaned",
			Task{
				Name: "Orphaned Row", Status: "in_progress", Phase: "execution",
				Session: "dead-session", Liveness: LivenessNone,
			},
			"⚠️ ORPHANED", "orphaned"),
		ginkgo.Entry("an orphaned row that is stuck is still orphaned",
			Task{
				Name: "Stuck Orphaned Row", Status: "in_progress", Phase: "execution",
				Session: "dead-session", Liveness: LivenessNone, Stuck: true,
			},
			"⚠️ ORPHANED", "orphaned"),
		ginkgo.Entry("an empty-id in_progress row is not orphaned — it is the offer",
			Task{Name: "Never Started", Status: "in_progress", Phase: "execution"},
			"🚀 ready-to-start", "ready"),
		ginkgo.Entry("a dead owner whose newest Stop declares a machine wait is waiting-external",
			Task{
				Name: "External Wait Row", Status: "in_progress", Phase: "execution",
				Session: "ext-session", Liveness: LivenessNone, ExternalWait: true,
			},
			"⌛ waiting-external", "external"),
		ginkgo.Entry("a parked row whose turn ended with a machine wait is waiting-external",
			Task{
				Name: "Parked External Row", Status: "in_progress", Phase: "execution",
				Session: "ext-session", Liveness: LivenessParked, ExternalWait: true,
			},
			"⌛ waiting-external", "external"),
		ginkgo.Entry("an open gate is waiting-on-human whatever the liveness",
			Task{
				Name: "Human Wait Row", Status: "in_progress", Phase: "execution",
				Session: "gate-session", Liveness: LivenessNone, FeedGate: true,
			},
			"⌛ waiting-on-human", "waiting"),
		ginkgo.Entry("a phase todo row with no raised gate is waiting-approval",
			Task{
				Name: "Approval Row", Status: "in_progress", Phase: "todo",
				Session: "idle-session", Liveness: LivenessLive,
			},
			"⌛ waiting-approval", "approval"),
	)

	ginkgo.It("names a .md.md page with one .md removed, the same as the vault index", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "Document the Record in docs-record.md.md")
		content := "---\nstatus: completed\nphase: done\n---\n\n# Notes\n"
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
		task, ok, err := ReadTaskShallow(ginkgo.GinkgoT().Context(), path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.Name).To(gomega.Equal("Document the Record in docs-record.md"))
		label, key := Bucket(fixedNow, emptyHolds, task)
		gomega.Expect(key).To(gomega.Equal("done"))
		gomega.Expect(label).To(gomega.Equal("✅ done"))
	})
})

var _ = ginkgo.Describe("reads the external wait from the newest Stop record", func() {
	ginkgo.It("picks the newest Stop per session and ignores older ones", func() {
		records := []FeedRecord{
			{SessionID: "s1", Event: "Stop", Detail: "⏰ Ends: old watch", TS: 100},
			{SessionID: "s1", Event: "Stop", Detail: "done for now", TS: 300},
			{SessionID: "s2", Event: "Stop", Detail: "⏰ Ends: bot review", TS: 200},
			{SessionID: "s2", Event: "PermissionRequest", Detail: "⏰ Ends: not a Stop", TS: 400},
		}
		newest := NewestStopRecords(records)
		gomega.Expect(newest).To(gomega.HaveKey("s1"))
		gomega.Expect(newest["s1"].TS).To(gomega.Equal(float64(300)))
		gomega.Expect(newest["s2"].TS).To(gomega.Equal(float64(200)))
		gomega.Expect(IsExternalWait(newest["s1"])).To(gomega.BeFalse(),
			"an older Stop carrying ⏰ Ends: must not paint the row external")
		gomega.Expect(IsExternalWait(newest["s2"])).To(gomega.BeTrue())
	})

	ginkgo.It("requires a non-empty Ends value", func() {
		gomega.Expect(IsExternalWait(FeedRecord{
			Event: "Stop", Detail: "⏰ Ends:   \n",
		})).To(gomega.BeFalse())
		gomega.Expect(IsExternalWait(FeedRecord{
			Event: "Stop", Detail: "⏰ Ends: CI",
		})).To(gomega.BeTrue())
		gomega.Expect(IsExternalWait(FeedRecord{
			Event: "PermissionRequest", Detail: "⏰ Ends: CI",
		})).To(gomega.BeFalse())
	})

	ginkgo.It("does not set external wait on a row with an open gate", func() {
		records := map[string]FeedRecord{
			"gate-session": {SessionID: "gate-session", Event: "Stop", Detail: "⏰ Ends: CI"},
		}
		tasks := []Task{{Session: "gate-session", FeedGate: true}}
		ApplyExternalWaits(tasks, records)
		gomega.Expect(tasks[0].ExternalWait).To(gomega.BeFalse())
	})
})
