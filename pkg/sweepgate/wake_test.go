// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// wakeBase is one row's wake inputs, the fixture every case mutates.
func wakeBase() WakeInput {
	return WakeInput{
		Status:          "next",
		Phase:           "todo",
		Session:         "11111111-1111-1111-1111-111111111111",
		Met:             "1/2",
		DeferDate:       "",
		BlockedBy:       "",
		OperatorFlagged: false,
		DeclaredWait:    "",
		Deferred:        false,
		Stuck:           false,
	}
}

// wakePair returns a prev and a cur map holding one row each.
func wakePair() (map[string]WakeInput, map[string]WakeInput) {
	return map[string]WakeInput{"Row A": wakeBase()}, map[string]WakeInput{"Row A": wakeBase()}
}

var _ = ginkgo.Describe("WakeActionable", func() {
	ginkgo.DescribeTable("classifies a digest change",
		func(mutate func(prev, cur map[string]WakeInput), wantWake bool, wantReason string) {
			prev, cur := wakePair()
			mutate(prev, cur)
			wake, reason := WakeActionable(prev, cur)
			gomega.Expect(wake).To(gomega.Equal(wantWake))
			if wantWake {
				gomega.Expect(reason).To(gomega.BeEmpty())
			} else {
				gomega.Expect(reason).To(gomega.ContainSubstring(wantReason))
			}
		},
		ginkgo.Entry("wakes on a status change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Status = "in_progress"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a phase change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Phase = "execution"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a checkbox tick (met)",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Met = "2/2"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a defer_date change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.DeferDate = "2026-12-30"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a blocked_by change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.BlockedBy = "[[Other]]"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on an operator flag landing",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.OperatorFlagged = true
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a declared_wait change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.DeclaredWait = "later (on tomorrow)"
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on a defer coming due (deferred flips)",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Deferred = true
				cur["Row A"] = row
			}, true, ""),
		ginkgo.Entry("wakes on stuck rising",
			func(prev map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Stuck = true
				cur["Row A"] = row
				gomega.Expect(prev["Row A"].Stuck).To(gomega.BeFalse())
			}, true, ""),
		ginkgo.Entry("wakes on a row added",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				cur["Row B"] = wakeBase()
			}, true, ""),
		ginkgo.Entry("does not wake on stuck falling",
			func(prev map[string]WakeInput, cur map[string]WakeInput) {
				row := prev["Row A"]
				row.Stuck = true
				prev["Row A"] = row
			}, false, "stuck cleared"),
		ginkgo.Entry("does not wake on a session change",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				row := cur["Row A"]
				row.Session = "22222222-2222-2222-2222-222222222222"
				cur["Row A"] = row
			}, false, "session"),
		ginkgo.Entry("does not wake on a row removed",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				delete(cur, "Row A")
			}, false, "row removed"),
		ginkgo.Entry("does not wake on a rename",
			func(_ map[string]WakeInput, cur map[string]WakeInput) {
				delete(cur, "Row A")
				cur["Row B"] = wakeBase()
			}, false, "rename"),
	)
	ginkgo.It("fails open on a nil previous map", func() {
		wake, _ := WakeActionable(nil, map[string]WakeInput{"Row A": wakeBase()})
		gomega.Expect(wake).To(gomega.BeTrue())
	})
	ginkgo.It("fails open on a nil current map", func() {
		wake, _ := WakeActionable(map[string]WakeInput{"Row A": wakeBase()}, nil)
		gomega.Expect(wake).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the wake gate in the tick runner", func() {
	const taskPage = "25 Tasks/Next Task.md"

	ginkgo.It("skips a non-actionable change and wakes an actionable one", func() {
		ctx := context.Background()
		vault := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.CopyFS(vault, os.DirFS(fixtureVault()))).To(gomega.Succeed())

		collector := &lineCollector{}
		woken := 0
		built := []*SharedReads{}
		runner := sharedPassRunner([]string{"Parity Goal"}, &built)
		runner.Configs[0].Vault = vault
		runner.Configs[0].Logf = collector.logf
		runner.Configs[0].Wake = func(context.Context, string, string) string {
			woken++
			return "WOKEN"
		}

		runner.tickOnce(ctx) // first tick: no stored digest yet, wakes
		woken = 0

		page := filepath.Join(vault, taskPage)
		before, err := os.ReadFile(page)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		session := strings.Replace(
			string(before), "status: next",
			"status: next\nclaude_session_id: 11111111-1111-1111-1111-111111111111", 1)
		gomega.Expect(session).NotTo(gomega.Equal(string(before)))
		gomega.Expect(os.WriteFile(page, []byte(session), 0o600)).To(gomega.Succeed())
		runner.tickOnce(ctx)
		gomega.Expect(woken).To(gomega.BeZero())
		gomega.Expect(collector.count("WAKE skipped (non-actionable change: session)")).To(gomega.Equal(1))

		status := strings.Replace(session, "status: next", "status: in_progress", 1)
		gomega.Expect(status).NotTo(gomega.Equal(session))
		gomega.Expect(os.WriteFile(page, []byte(status), 0o600)).To(gomega.Succeed())
		runner.tickOnce(ctx)
		gomega.Expect(woken).To(gomega.Equal(1))
	})
})
