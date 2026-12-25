// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

func writeStore(content string) string {
	path := filepath.Join(ginkgo.GinkgoT().TempDir(), "session-holds.json")
	gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	return path
}

// productionHold runs w with the production hold reader.
func productionHold(w *world) flaggedtriage.Row {
	deps := w.deps()
	deps.Held = nil
	report, err := flaggedtriage.Triage(context.Background(), deps)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return report.Rows[0]
}

var _ = ginkgo.Describe("Triage session holds", func() {
	ginkgo.It("asks about a held session instead of restarting it", func() {
		w := one(pkg.VaultWaitPage{DeferDate: past})
		w.holds = map[string]string{sid: "operator hand-resume"}
		report := triage(w)
		got := report.Rows[0]
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.NeedsOperator))
		gomega.Expect(got.Reason).To(gomega.Equal("session is held by the operator"))
		gomega.Expect(got.Question).To(gomega.MatchRegexp("Release the hold.*operator hand-resume|operator hand-resume.*Release the hold"))
		gomega.Expect(got.SessionLive).To(gomega.BeFalse())
		gomega.Expect(report.Green).To(gomega.BeFalse())
	})
	ginkgo.It("leaves another session's hold and a verified wait alone", func() {
		w := one(pkg.VaultWaitPage{DeferDate: past})
		w.holds = map[string]string{"other": "x"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ShouldRun))
		w = parked("review of o/r#1")
		w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
		w.holds = map[string]string{sid: "x"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
	})
	ginkgo.It("reads the operator's store, and refuses a corrupt one", func() {
		store := writeStore(`{"version":1,"holds":{"` + sid + `":{"reason":"mine"}}}`)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", store)
		w := one(pkg.VaultWaitPage{DeferDate: past})
		gomega.Expect(productionHold(w).Verdict).To(gomega.Equal(flaggedtriage.NeedsOperator))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", writeStore(`{"holds":`))
		gomega.Expect(productionHold(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
})

var _ = ginkgo.DescribeTable("the production readers", func(cards string, want flaggedtriage.Verdict) {
	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		body := []byte(cards)
		if req.URL.Path == "/api/1.0/openable" {
			body, _ = one(pkg.VaultWaitPage{}).deps().Census(req.Context())
		}
		_, _ = resp.Write(body)
	}))
	defer server.Close()
	ginkgo.GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", server.URL)
	ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
	deps := one(pkg.VaultWaitPage{}).deps()
	deps.Census, deps.OpenCards = nil, nil
	report, err := flaggedtriage.Triage(context.Background(), deps)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(want))
},
	ginkgo.Entry("no card", `[]`, flaggedtriage.ShouldRun),
	ginkgo.Entry("session", card("session:"+sid, "m"), flaggedtriage.NeedsOperator),
	ginkgo.Entry("heartbeat", card("heartbeat:/x/"+sid, "m"), flaggedtriage.NeedsOperator),
	ginkgo.Entry("producer", card("", "session:"+sid), flaggedtriage.NeedsOperator),
	ginkgo.Entry("no list", `null`, flaggedtriage.CouldNotVerify),
	ginkgo.Entry("oversized", strings.Repeat(" ", 17<<20)+`[]`, flaggedtriage.CouldNotVerify),
)

func card(ref, producer string) string {
	return `[{"state":"open","payload":"?","liveness_ref":"` + ref + `","producer_id":"` + producer + `"}]`
}

var _ = ginkgo.Describe("Triage waits that are not read yet", func() {
	const progress = "# Success Criteria\n- [ ] a\n# Progress\n- 2026-12-23 "

	ginkgo.DescribeTable("never read should-run or reason-verified",
		func(page pkg.VaultWaitPage, reason string, on map[string]any) {
			w := one(page)
			w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
			w.rows[0]["reason"] = reason
			if on != nil {
				w.rows[0]["waiting_on"] = on
			}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
		},
		ginkgo.Entry("census park", pkg.VaultWaitPage{}, "parked-until", map[string]any{"summary": "x"}),
		ginkgo.Entry("census park beside a merged PR", pkg.VaultWaitPage{DeferDate: future, ParkEvent: "o/r#2"},
			"parked-on-card", map[string]any{"summary": "x"}),
		ginkgo.Entry("held without a declaration", pkg.VaultWaitPage{}, "held-no-park", map[string]any{"summary": "x"}),
		ginkgo.Entry("census card", pkg.VaultWaitPage{}, "progress-stalled", map[string]any{"summary": "x", "card_id": cardID}),
		ginkgo.Entry("census blocker", pkg.VaultWaitPage{}, "blocked", map[string]any{"summary": "x", "blockers": []string{"B"}}),
		ginkgo.Entry("release beside a merged PR",
			pkg.VaultWaitPage{DeferDate: future, ParkEvent: "the release with o/r#2"}, "deferred", nil),
		ginkgo.Entry("date window", pkg.VaultWaitPage{DeferDate: future, ParkEvent: "window closes 2026-12-28"}, "deferred", nil),
		ginkgo.Entry("Progress entry behind a defer",
			pkg.VaultWaitPage{DeferDate: future, Body: progress + "waiting for o/r#2\n"}, "deferred", nil),
		ginkgo.Entry("undeferred prose", pkg.VaultWaitPage{ParkEvent: "Jana signs off"}, "", nil),
		ginkgo.Entry("Progress names a PR, no defer", pkg.VaultWaitPage{Body: progress + "waiting for o/r#2\n"}, "", nil),
		ginkgo.Entry("Progress names a date", pkg.VaultWaitPage{Body: progress + "waiting until 2026-12-28\n"}, "", nil),
		ginkgo.Entry("Progress names a person", pkg.VaultWaitPage{Body: progress + "Jana signs off\n"}, "", nil),
		ginkgo.Entry("Progress waits on a review word only", pkg.VaultWaitPage{Body: progress + "waiting for the review\n"}, "", nil),
	)
	ginkgo.It("does not restart a row whose blockers are done but whose park is unread", func() {
		w := one(pkg.VaultWaitPage{BlockedBy: []string{"[[B]]"}, DeferDate: future})
		w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("still restarts a row whose Progress section is empty", func() {
		gomega.Expect(only(one(pkg.VaultWaitPage{Body: "# Success Criteria\n- [ ] a\n# Progress\n"})).Verdict).
			To(gomega.Equal(flaggedtriage.ShouldRun))
	})
	ginkgo.DescribeTable("a merged reference does not clear the rest of the sentence",
		func(event string, want flaggedtriage.Verdict) {
			w := parked(event)
			w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
			w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("the reference alone", "bot review verdict on [o/r#2](https://github.com/o/r/pull/2) at head abc1234",
			flaggedtriage.ShouldRun),
		ginkgo.Entry("a date", "o/r#2 merged, 2026-12-28", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a person", "Jana signs off after o/r#2 merged", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a person after a blocker", "Jana signs off after [[B]]", flaggedtriage.CouldNotVerify),
	)
	ginkgo.It("does not decide an idle session, whose closer is not read", func() {
		w := one(pkg.VaultWaitPage{})
		w.sessions = live("idle", time.Second)
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.DescribeTable("only an allowed census reason restarts an absent session",
		func(reason string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{})
			w.rows[0]["reason"] = reason
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("open", "", flaggedtriage.ShouldRun),
		ginkgo.Entry("blocked", "blocked", flaggedtriage.ShouldRun),
		ginkgo.Entry("parked with a detail", "parked-on-pr: x", flaggedtriage.ShouldRun),
		ginkgo.Entry("still starting", "recently-spawned", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("not proven gone", "not-absent", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("sleeping", "sleeping", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a reason added later", "something-new", flaggedtriage.CouldNotVerify),
	)
})
