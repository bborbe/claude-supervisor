// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/attention-answer.py` before this port:
//
//	'operator'                   operator=True  marker=('', 'operator')
//	'attention-board'            operator=True  marker=('', 'operator')
//	'supervisor:attention-next'  operator=True  marker=('', 'operator')
//	'goal-manager'               operator=False marker=('sess-1', 'manager')
//	'supervisor:gate-answerer'   operator=False marker=('sess-1', 'manager')
//	'operator-ish'               operator=False marker=('sess-1', 'manager')
//	'watcher:attention-watcher'  operator=False marker=('sess-1', 'manager')
//	''                           operator=False marker=('sess-1', 'manager')
var _ = ginkgo.Describe("attribution", func() {
	ginkgo.Describe("IsOperatorArm", func() {
		ginkgo.It("recognises exactly the operator's own surfaces", func() {
			for _, arm := range []string{"operator", "attention-board", "supervisor:attention-next"} {
				gomega.Expect(IsOperatorArm(arm)).To(gomega.BeTrue(), arm)
			}
		})

		ginkgo.It("treats every lower arm as a lower tier", func() {
			for _, arm := range []string{
				"goal-manager", "supervisor:gate-answerer", "operator-ish",
				"watcher:attention-watcher", "",
			} {
				gomega.Expect(IsOperatorArm(arm)).To(gomega.BeFalse(), arm)
			}
		})
	})

	ginkgo.Describe("AnswererForArm", func() {
		ginkgo.It("derives the operator marker with no session, because an arm is not a session", func() {
			session, kind := AnswererForArm("attention-board", "sess-1")
			gomega.Expect(session).To(gomega.BeEmpty())
			gomega.Expect(kind).To(gomega.Equal("operator"))
		})

		ginkgo.It("derives the manager marker from the arm, never defaulting to operator", func() {
			session, kind := AnswererForArm("goal-manager", "sess-1")
			gomega.Expect(session).To(gomega.Equal("sess-1"))
			gomega.Expect(kind).To(gomega.Equal("manager"))
		})
	})

	ginkgo.Describe("WriteAnswerMarker", func() {
		const producer = "11111111-2222-3333-4444-555555555555"

		ginkgo.It("writes the marker with an epoch-seconds timestamp", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(WriteAnswerMarker(dir, producer, "sess-1", "manager")).To(gomega.BeTrue())
			data, err := os.ReadFile(filepath.Join(dir, producer+".answer.json"))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			var marker struct {
				AnswererSession string  `json:"answerer_session"`
				AnswererKind    string  `json:"answerer_kind"`
				TS              float64 `json:"ts"`
			}
			gomega.Expect(json.Unmarshal(data, &marker)).To(gomega.Succeed())
			gomega.Expect(marker.AnswererSession).To(gomega.Equal("sess-1"))
			gomega.Expect(marker.AnswererKind).To(gomega.Equal("manager"))
			// Epoch seconds, not milliseconds: a millisecond value reads ~50 000 years ahead
			// and the hook rejects it as future-dated, silently.
			gomega.Expect(marker.TS).To(gomega.BeNumerically(">", 1_700_000_000))
			gomega.Expect(marker.TS).To(gomega.BeNumerically("<", 10_000_000_000))
		})

		ginkgo.It("refuses a producer id that is not a UUID, so a path cannot escape the dir", func() {
			dir := ginkgo.GinkgoT().TempDir()
			for _, bad := range []string{"", "../../etc/passwd", "/etc/passwd", "not-a-uuid"} {
				gomega.Expect(WriteAnswerMarker(dir, bad, "sess-1", "manager")).To(gomega.BeFalse(), bad)
			}
			entries, err := os.ReadDir(dir)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(entries).To(gomega.BeEmpty())
		})

		ginkgo.It("refuses an answerer kind the hook cannot read", func() {
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(WriteAnswerMarker(dir, producer, "sess-1", "robot")).To(gomega.BeFalse())
		})
	})
})
