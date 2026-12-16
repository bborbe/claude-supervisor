// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("incident-ledger commands", func() {
	ginkgo.It("opens idempotently, answers and closes on evidence", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", filepath.Join(dir, "ledger.json"))
		var out, errOut bytes.Buffer
		gomega.Expect(CmdOpen(OpenArgs{Session: "sid", Kind: "question", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("opened incident:sid:question (kind question, owner mgr"))
		out.Reset()
		gomega.Expect(CmdOpen(OpenArgs{Session: "sid", Kind: "question", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("already open incident:sid:question"))

		out.Reset()
		gomega.Expect(CmdAnswer(AnswerArgs{Session: "sid", Kind: "question", By: "operator"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("answered incident:sid:question (by operator)\n"))

		out.Reset()
		gomega.Expect(CmdClose(CloseArgs{Session: "sid", Kind: "question", ResumeEvidence: "next tool call: Read"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("closed incident:sid:question (outcome operator)\n"))
		data, refusal := ReadLedger()
		gomega.Expect(refusal).To(gomega.BeNil())
		incident, ok := incidentsOf(data)[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(incident["outcome"]).To(gomega.Equal("operator"))
		gomega.Expect(incident["resume_evidence"]).To(gomega.Equal("next tool call: Read"))
	})

	ginkgo.It("refuses a close without evidence or an answer", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", filepath.Join(dir, "ledger.json"))
		var out, errOut bytes.Buffer
		gomega.Expect(CmdOpen(OpenArgs{Session: "sid", Kind: "question", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		errOut.Reset()
		gomega.Expect(CmdClose(CloseArgs{Session: "sid", Kind: "question"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("close needs --resume-evidence"))
		errOut.Reset()
		gomega.Expect(CmdClose(CloseArgs{Session: "sid", Kind: "question", Outcome: TIMED_OUT, ResumeEvidence: "x"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("`timed-out` is an escalation"))
		errOut.Reset()
		gomega.Expect(CmdClose(CloseArgs{Session: "sid", Kind: "question", ResumeEvidence: "x"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("has no recorded answer"))
	})

	ginkgo.It("escalates due incidents up to the budget and respects dry-run", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", filepath.Join(dir, "ledger.json"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_STALL_BUDGET", "1")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_DEADLINE_SECONDS", "1")
		var out, errOut bytes.Buffer
		gomega.Expect(CmdOpen(OpenArgs{Session: "s1", Kind: "question", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(CmdOpen(OpenArgs{Session: "s2", Kind: "question", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		// Deadlines are in the future; set them past by writing a ledger with old deadlines.
		data, _ := ReadLedger()
		for _, raw := range incidentsOf(data) {
			incident, ok := raw.(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			incident["deadline"] = "2026-01-01T00:00:00Z"
			incident["opened_at"] = "2026-01-01T00:00:00Z"
		}
		gomega.Expect(WriteLedger(data)).To(gomega.Succeed())

		out.Reset()
		gomega.Expect(CmdEscalate(EscalateArgs{RoundID: "r1", DryRun: true}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("would escalate incident:s1:question (stamp round:r1)"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("would hold back 1 incident(s) past their deadline: incident:s2:question"))
		data, _ = ReadLedger()
		first, ok := incidentsOf(data)[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(first["outcome"]).To(gomega.Equal(PENDING))

		out.Reset()
		gomega.Expect(CmdEscalate(EscalateArgs{RoundID: "r1"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("escalated incident:s1:question (stamp round:r1)"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("Blocker on session s1 (question) passed its deadline"))
		data, _ = ReadLedger()
		escalated, ok := incidentsOf(data)[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(escalated["outcome"]).To(gomega.Equal(TIMED_OUT))
		gomega.Expect(escalated["escalated_by"]).To(gomega.Equal("round:r1"))
	})
	ginkgo.It("refuses invalid enum values before touching the ledger", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "ledger.json")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", path)
		var out, errOut bytes.Buffer
		gomega.Expect(CmdOpen(OpenArgs{Session: "sid", Kind: "bogus", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("invalid kind"))
		gomega.Expect(CmdAnswer(AnswerArgs{Session: "sid", Kind: "question", By: "robot"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("invalid answer class"))
		gomega.Expect(CmdClose(CloseArgs{Session: "sid", Kind: "question", Outcome: "done", ResumeEvidence: "x"}, &out, &errOut)).To(gomega.Equal(REFUSED))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("invalid outcome"))
		_, err := os.Stat(path)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("retires gone stall incidents and skips mid-command ones on escalate", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", filepath.Join(dir, "ledger.json"))
		original := livenessProbe
		defer func() { livenessProbe = original }()
		livenessProbe = func() (int, string, string) {
			return 0, `[{"sessionId":"aaaa1111-2222-3333-4444-555555555555","status":"busy","state":"busy","degraded":false}]`, ""
		}
		var out, errOut bytes.Buffer
		gomega.Expect(CmdOpen(OpenArgs{Session: "gone-sid", Kind: "stall", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(CmdOpen(OpenArgs{Session: "aaaa1111-2222-3333-4444-555555555555", Kind: "stall", Owner: "mgr"}, &out, &errOut)).To(gomega.Equal(0))
		data, _ := ReadLedger()
		for _, raw := range incidentsOf(data) {
			incident, ok := raw.(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			incident["deadline"] = "2026-01-01T00:00:00Z"
		}
		gomega.Expect(WriteLedger(data)).To(gomega.Succeed())
		out.Reset()
		gomega.Expect(CmdEscalate(EscalateArgs{RoundID: "r1"}, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("retired 1 stall incident(s) for gone sessions: incident:gone-sid:stall"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("skipped 1 stall incident(s) for sessions mid-command: incident:aaaa1111-2222-3333-4444-555555555555:stall"))
		data, _ = ReadLedger()
		for _, raw := range incidentsOf(data) {
			incident, ok := raw.(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			if incident["session_id"] == "gone-sid" {
				gomega.Expect(incident["outcome"]).To(gomega.Equal(SKIPPED_GONE))
			} else {
				gomega.Expect(incident["outcome"]).To(gomega.Equal(PENDING))
			}
		}
	})

})
