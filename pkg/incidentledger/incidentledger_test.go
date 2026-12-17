// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestIncidentLedger(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "incident-ledger suite")
}

var _ = ginkgo.Describe("incident-ledger slice 1", func() {
	ginkgo.It("parses timestamps and env budgets", func() {
		stamp := ParseTS("2026-10-18T12:00:00Z")
		gomega.Expect(stamp).NotTo(gomega.BeNil())
		gomega.Expect(stamp.UTC().Format(TS_FORMAT)).To(gomega.Equal("2026-10-18T12:00:00Z"))
		gomega.Expect(ParseTS("not a time")).To(gomega.BeNil())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_DEADLINE_SECONDS", "120")
		gomega.Expect(DeadlineSeconds()).To(gomega.Equal(120))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_DEADLINE_SECONDS", "0")
		gomega.Expect(DeadlineSeconds()).To(gomega.Equal(900))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_STALL_ROUNDS", "x")
		gomega.Expect(StallRounds()).To(gomega.Equal(2))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENT_STALL_BUDGET", "5")
		gomega.Expect(IncidentBudget()).To(gomega.Equal(5))
	})

	ginkgo.It("normalizes ids, names and dedup keys", func() {
		gomega.Expect(AsSessionID("ABC-123")).To(gomega.Equal("abc-123"))
		gomega.Expect(AsSessionID(42)).To(gomega.Equal(""))
		gomega.Expect(BoundedNames([]string{"a", "b", "c"}, 2)).To(gomega.Equal("a, b, … (+1 more)"))
		gomega.Expect(BoundedNames([]string{"a", "b"}, 5)).To(gomega.Equal("a, b"))
		gomega.Expect(IDKeys("ABCDEFGH-9999")).To(gomega.Equal([]string{"abcdefgh-9999", "abcdefgh"}))
		gomega.Expect(IDKeys("")).To(gomega.BeNil())
		gomega.Expect(DedupKey("sid", "stall")).To(gomega.Equal("incident:sid:stall"))
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSION_ID", "")
		gomega.Expect(CallerID()).To(gomega.Equal("unattributed"))
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "caller-1")
		gomega.Expect(CallerID()).To(gomega.Equal("caller-1"))
	})

	ginkgo.It("decides whether a session is parked on a human", func() {
		gomega.Expect(ParkedOnAHuman("sid", nil)).To(gomega.BeTrue())
		gomega.Expect(ParkedOnAHuman(42, map[string][2]string{})).To(gomega.BeTrue())
		states := map[string][2]string{
			"busy-sid":  {"busy", "busy"},
			"wait-sid":  {"idle", "waiting-on-operator"},
			"reg-wait":  {"waiting", "idle"},
			"shell-sid": {"shell", "idle"},
			"weird":     {"idle", "idle"},
		}
		gomega.Expect(ParkedOnAHuman("busy-sid", states)).To(gomega.BeFalse())
		gomega.Expect(ParkedOnAHuman("wait-sid", states)).To(gomega.BeTrue())
		gomega.Expect(ParkedOnAHuman("reg-wait", states)).To(gomega.BeTrue())
		gomega.Expect(ParkedOnAHuman("shell-sid", states)).To(gomega.BeFalse())
		gomega.Expect(ParkedOnAHuman("weird", states)).To(gomega.BeTrue())
		gomega.Expect(ParkedOnAHuman("absent", states)).To(gomega.BeFalse())
	})

	ginkgo.It("reads the liveness probe and fails open on unusable reads", func() {
		original := livenessProbe
		defer func() { livenessProbe = original }()
		var stderr bytes.Buffer
		livenessProbe = func() (int, string, string) {
			return 0, `[{"sessionId":"AAAA1111-2222","status":"busy","state":"busy","degraded":false}]`, ""
		}
		rows := LiveRows(&stderr)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(LiveSessions(&stderr)).To(gomega.HaveKey("aaaa1111-2222"))
		states := LiveStates(&stderr)
		gomega.Expect(states["aaaa1111"]).To(gomega.Equal([2]string{"busy", "busy"}))

		livenessProbe = func() (int, string, string) { return 0, "[]\n", "" }
		gomega.Expect(LiveRows(&stderr)).To(gomega.BeNil())

		livenessProbe = func() (int, string, string) {
			return 0, "rows=1 registry_live=1 degraded=1\n[{\"sessionId\":\"A\",\"degraded\":true}]\n", ""
		}
		stderr.Reset()
		gomega.Expect(LiveRows(&stderr)).To(gomega.BeNil())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("corroborated none of them"))

		livenessProbe = func() (int, string, string) { return 1, "", "" }
		gomega.Expect(LiveRows(&stderr)).To(gomega.BeNil())
	})

	ginkgo.It("reads, writes and locks the ledger, refusing a corrupt file", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "ledger.json")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", path)
		data, refusal := ReadLedger()
		gomega.Expect(refusal).To(gomega.BeNil())
		gomega.Expect(data["incidents"]).To(gomega.BeEmpty())

		lock, err := AcquireLock(LockPath())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		data["incidents"] = []any{NewIncident(IncidentArgs{Session: "sid", Kind: "stall", Owner: "mgr"}, "2026-10-18T12:00:00Z")}
		gomega.Expect(WriteLedger(data)).To(gomega.Succeed())
		lock.Release()

		loaded, refusal := ReadLedger()
		gomega.Expect(refusal).To(gomega.BeNil())
		incidents, ok := loaded["incidents"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(incidents).To(gomega.HaveLen(1))
		incident, ok := incidents[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(incident["dedup_key"]).To(gomega.Equal("incident:sid:stall"))
		gomega.Expect(incident["deadline"]).To(gomega.Equal("2026-10-18T12:15:00Z"))
		gomega.Expect(incident["outcome"]).To(gomega.Equal(PENDING))
		gomega.Expect(FindOpen(incidents, "incident:sid:stall")).NotTo(gomega.BeNil())
		gomega.Expect(FindOpen(incidents, "incident:other:stall")).To(gomega.BeNil())

		gomega.Expect(os.WriteFile(path, []byte("not json"), 0o644)).To(gomega.Succeed())
		_, refusal = ReadLedger()
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(refusal.Reason).To(gomega.ContainSubstring("is unreadable"))
		gomega.Expect(os.WriteFile(path, []byte(`{"version":1}`), 0o644)).To(gomega.Succeed())
		_, refusal = ReadLedger()
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(refusal.Reason).To(gomega.ContainSubstring("is not an incident ledger"))
	})
})
