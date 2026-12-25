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
	"unicode/utf8"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

const noDeadline = "parked on an event with no deadline (released 1h0m0s after first sighting): "

func waitingOn(w *world, reason string, on map[string]any) *world {
	w.rows[0]["reason"] = reason
	w.rows[0]["waiting_on"] = on
	return w
}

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

var _ = ginkgo.Describe("Triage census waiting_on", func() {
	ginkgo.DescribeTable("a page that names no wait",
		func(reason string, on map[string]any, want flaggedtriage.Verdict, reading bool) {
			w := waitingOn(one(pkg.VaultWaitPage{}), reason, on)
			w.prs = map[string]map[string]any{
				"o/r#1": openPR("MERGEABLE", "SUCCESS"), "o/r#2": {"state": "MERGED"},
			}
			w.cards = map[string]map[string]any{cardID: openCard()}
			w.pages["task:B"] = pkg.VaultWaitPage{Status: "in_progress"}
			got := only(w)
			gomega.Expect(got.Verdict).To(gomega.Equal(want), got.Reason)
			gomega.Expect(got.Reason == "needs reading").To(gomega.Equal(reading), got.Reason)
		},
		ginkgo.Entry("event without a deadline", "parked-until",
			map[string]any{"summary": noDeadline + "a new FROZEN line in the log"},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("event the daemon cut short may hide its reference", "parked-until",
			map[string]any{"summary": noDeadline + "24 h window closes 2026-12-28T08:00:00Z after o/r#1…"},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("dated window", "parked-until", map[string]any{
			"summary": noDeadline + "24 h window closes 2026-12-28T08:00:00Z", "until": future},
			flaggedtriage.ReasonVerified, false),
		ginkgo.Entry("a bare deadline does not say what it waits on", "parked-until",
			map[string]any{"summary": "parked until " + future, "until": future},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("a deadline beside an outside event", "parked-until",
			map[string]any{"summary": "operator answers by 2026-12-28", "until": future},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("a deadline that passed", "parked-until",
			map[string]any{"summary": "parked until " + past, "until": past},
			flaggedtriage.ShouldRun, false),
		ginkgo.Entry("a passed deadline beside a person", "parked-until",
			map[string]any{"summary": "Jana signs until " + past, "until": past},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("pending pull request", "parked-on-pr", map[string]any{
			"summary": "parked on PR o/r#1 (released 1h0m0s after first sighting at the latest)",
			"pr_url":  "https://github.com/o/r/pull/1"}, flaggedtriage.ReasonVerified, false),
		ginkgo.Entry("merged pull request", "parked-on-pr",
			map[string]any{"summary": "parked", "pr_url": "https://github.com/o/r/pull/2"},
			flaggedtriage.ShouldRun, false),
		ginkgo.Entry("open card", "progress-stalled",
			map[string]any{"summary": "no progress", "card_id": cardID},
			flaggedtriage.NeedsOperator, false),
		ginkgo.Entry("open blocker", "blocked",
			map[string]any{"summary": "blocked by 1 task(s)", "blockers": []string{"[[B]]"}},
			flaggedtriage.ReasonVerified, false),
		ginkgo.Entry("missing blocker", "blocked",
			map[string]any{"summary": "blocked by 1 task(s)", "blockers": []string{"[[Nope]]"}},
			flaggedtriage.CouldNotVerify, false),
		ginkgo.Entry("held without a declaration", "held-no-park",
			map[string]any{"summary": "held: the last closer declares no wait"},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("merged pull request before a deadline", "parked-on-pr",
			map[string]any{"summary": "parked", "pr_url": "https://github.com/o/r/pull/2", "until": future},
			flaggedtriage.CouldNotVerify, true),
		ginkgo.Entry("merged pull request beside a person", "parked-until",
			map[string]any{"summary": noDeadline + "Jana signs off after o/r#2"}, flaggedtriage.CouldNotVerify, true),
	)
	ginkgo.It("shows the reader a cut summary in full", func() {
		got := only(waitingOn(one(pkg.VaultWaitPage{}), "parked-until",
			map[string]any{"summary": noDeadline + "a new line in `/tmp/some.lo…"}))
		gomega.Expect(got.Brief.WaitText).To(gomega.Equal("a new line in `/tmp/some.lo…"))
	})
	ginkgo.It("does not read a live idle session as a wait", func() {
		w := waitingOn(one(pkg.VaultWaitPage{}), "not-absent",
			map[string]any{"summary": "session 11111111 still live"})
		w.sessions = live("idle", time.Hour)
		gomega.Expect(only(w).Brief.WaitText).To(gomega.Equal("no current wait text"))
	})
	ginkgo.DescribeTable("a wait that one source calls over and another does not is read",
		func(event string, want flaggedtriage.Verdict) {
			w := waitingOn(parked(event), "parked-on-pr",
				map[string]any{"summary": "parked on PR o/r#2", "pr_url": "https://github.com/o/r/pull/2"})
			gomega.Expect(decide(w).Verdict).To(gomega.Equal(want))
			w = parked(event)
			w.sessions = live("idle", time.Minute)
			state := w.sessions[sid]
			state.Ends = "o/r#2 merged"
			w.sessions[sid] = state
			gomega.Expect(decide(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("none on the page", "", flaggedtriage.ShouldRun),
		ginkgo.Entry("the same on the page", "o/r#2", flaggedtriage.ShouldRun),
		ginkgo.Entry("a person", "Jana signs off", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a window", "soak window closes 2026-12-28T08:00:00Z", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a pending review", "o/r#1", flaggedtriage.CouldNotVerify),
	)
	ginkgo.DescribeTable("a passed date or a finished blocker does not end what the daemon still reports",
		func(on map[string]any, want flaggedtriage.Verdict) {
			for _, page := range []pkg.VaultWaitPage{{DeferDate: past}, {BlockedBy: []string{"[[B]]"}}} {
				w := waitingOn(one(page), "blocked", on)
				w.cards = map[string]map[string]any{cardID: openCard()}
				gomega.Expect(decide(w).Verdict).To(gomega.Equal(want), page.DeferDate)
			}
		},
		ginkgo.Entry("pending PR", map[string]any{"summary": "x", "pr_url": "https://github.com/o/r/pull/1"}, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("open blocker", map[string]any{"summary": "x", "blockers": []string{"[[Open]]"}}, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("open card", map[string]any{"summary": "x", "card_id": cardID}, flaggedtriage.NeedsOperator),
		ginkgo.Entry("finished blocker", map[string]any{"summary": "x", "blockers": []string{"[[B]]"}}, flaggedtriage.ShouldRun),
	)
	ginkgo.It("does not stop at the page's reference when the daemon's is another", func() {
		w := waitingOn(parked("o/r#1"), "parked-on-pr",
			map[string]any{"summary": "parked", "pr_url": "https://github.com/o/r/pull/2"})
		w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("keeps the page's wait when the daemon only says that none was declared", func() {
		w := waitingOn(parked("o/r#1"), "held-no-park",
			map[string]any{"summary": "held: the last closer declares no wait"})
		w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
	})
})

var _ = ginkgo.Describe("Triage session holds", func() {
	ginkgo.It("takes the operator's hold as the reason", func() {
		w := one(pkg.VaultWaitPage{DeferDate: past})
		w.holds = map[string]string{sid: "operator hand-resume"}
		report := triage(w)
		got := report.Rows[0]
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
		gomega.Expect(got.Reason).To(gomega.Equal("session is held by the operator (operator hand-resume)"))
		gomega.Expect(got.Question).To(gomega.BeEmpty())
		gomega.Expect(report.Green).To(gomega.BeTrue())
	})
	ginkgo.It("takes the hold for a wait nobody has read, too", func() {
		w := parked("Jana signs")
		w.holds = map[string]string{sid: "mine"}
		got := only(w)
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
		gomega.Expect(got.Brief).To(gomega.BeNil())
	})
	ginkgo.It("leaves another session's hold and a verified wait alone", func() {
		w := one(pkg.VaultWaitPage{DeferDate: past})
		w.holds = map[string]string{"other": "x"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ShouldRun))
		w = parked("24 h window closes 2026-12-28T08:00:00Z")
		w.holds = map[string]string{sid: "x"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
	})
	ginkgo.It("reads the operator's store, and refuses a corrupt one", func() {
		store := writeStore(`{"version":1,"holds":{"` + sid + `":{"reason":"mine"}}}`)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", store)
		w := one(pkg.VaultWaitPage{DeferDate: past})
		gomega.Expect(productionHold(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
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
	deps := one(pkg.VaultWaitPage{DeferDate: past}).deps()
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

var _ = ginkgo.Describe("Triage briefs", func() {
	body := func(progress string) string {
		return "# Success Criteria\n- [ ] SC1 open\n- [x] SC2 done\n# Tasks\n- [ ] T1\n- [x] T2\n# Progress\n" + progress
	}
	ginkgo.It("carries the wait, the open boxes and the newest entries", func() {
		w := one(pkg.VaultWaitPage{DeferDate: future, ParkEvent: "Jana hands it over", Body: body(
			"- 2026-12-19 a\n- 2026-12-20 b\n- 2026-12-21 c\n  more\n- 2026-12-22 d\n")})
		report := triage(w)
		brief := report.Rows[0].Brief
		gomega.Expect(brief).To(gomega.Equal(&flaggedtriage.Brief{
			WaitText: "Jana hands it over", WaitSource: "park_event", DeferDate: future,
			ParkEvent: "Jana hands it over", OpenGatingBoxes: []string{"SC1 open"}, OpenTasks: []string{"T1"},
			Progress:      []string{"- 2026-12-22 d", "- 2026-12-21 c more", "- 2026-12-20 b"},
			ProgressOrder: "newest first", Omitted: 1,
		}))
		gomega.Expect(report.BriefChars).To(gomega.BeNumerically(">", 0))
	})
	ginkgo.It("stays within its limits on a long page", func() {
		long := strings.Repeat("ü", 5000)
		text := "# Success Criteria\n" + strings.Repeat("- [ ] "+long+"\n", 12) +
			"# Tasks\n" + strings.Repeat("- [ ] "+long+"\n", 12) +
			"# Progress\n" + "- 2026-12-20 a\n" + strings.Repeat("- 2026-12-23 "+long+"\n", 5)
		report := triage(one(pkg.VaultWaitPage{DeferDate: future, ParkEvent: "Jana " + long, Body: text}))
		brief := report.Rows[0].Brief
		gomega.Expect(report.BriefChars).To(gomega.BeNumerically("<=", 2500))
		gomega.Expect(brief.Progress).To(gomega.HaveLen(3))
		gomega.Expect(utf8.RuneCountInString(brief.Progress[0])).To(gomega.Equal(400))
		gomega.Expect(utf8.RuneCountInString(brief.OpenGatingBoxes[0])).To(gomega.Equal(200))
		gomega.Expect(len(brief.OpenGatingBoxes)).To(gomega.BeNumerically("<=", 8))
		gomega.Expect(brief.Omitted).To(gomega.BeNumerically(">=", 8))
	})
	ginkgo.DescribeTable("says which end of Progress is newer, or shows both",
		func(entries, order string, want ...string) {
			brief := only(one(pkg.VaultWaitPage{DeferDate: future, Body: body(entries)})).Brief
			gomega.Expect(brief.ProgressOrder).To(gomega.Equal(order))
			gomega.Expect(brief.Progress).To(gomega.Equal(want))
		},
		ginkgo.Entry("prepended", "- 2026-12-23 d\n- 2026-12-22 c\n- 2026-12-21 b\n- 2026-12-20 a\n", "newest first",
			"- 2026-12-23 d", "- 2026-12-22 c", "- 2026-12-21 b"),
		ginkgo.Entry("one day without times", "- 2026-12-23 a\n- 2026-12-23 b\n- 2026-12-23 c\n- 2026-12-23 d\n- 2026-12-23 e\n",
			"unknown", "- 2026-12-23 a", "- 2026-12-23 b", "- 2026-12-23 d", "- 2026-12-23 e"),
	)
	ginkgo.It("is absent on a row a probe decided", func() {
		report := triage(one(pkg.VaultWaitPage{DeferDate: past}))
		gomega.Expect(report.Rows[0].Brief).To(gomega.BeNil())
		gomega.Expect(report.BriefChars).To(gomega.BeZero())
	})
	ginkgo.DescribeTable("an outdated park entry is not presented as the wait",
		func(entry, want string) {
			got := only(one(pkg.VaultWaitPage{DeferDate: future, Body: body(entry)}))
			gomega.Expect(got.Reason).To(gomega.Equal("needs reading"))
			gomega.Expect(got.Brief.WaitText).To(gomega.Equal(want))
		},
		ginkgo.Entry("names nothing to look up", "- 2026-12-20 — waiting on the verdict\n", "no current wait text"),
		ginkgo.Entry("re-check moment passed today",
			"- 2026-12-23 — waiting on the verdict; re-check 2026-12-23T08:00:00Z\n", "no current wait text"),
		ginkgo.Entry("undated under a past day",
			"- 2026-12-20 — read\n- 06:28 local: waiting on the verdict\n", "no current wait text"),
	)
})

var _ = ginkgo.Describe("Triage unread waits", func() {
	ginkgo.DescribeTable("a merged reference does not clear the rest of the sentence",
		func(event string, want flaggedtriage.Verdict) {
			w := parked(event)
			w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
			w.tag = "v1.0.0"
			w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("the reference alone", "bot review verdict on [o/r#2](https://github.com/o/r/pull/2) at head abc1234",
			flaggedtriage.ShouldRun),
		ginkgo.Entry("a release alone", "the release of o/r containing abc1234", flaggedtriage.ShouldRun),
		ginkgo.Entry("a release naming two repos beside a merged PR",
			"the release of o/r and o/x containing abc1234 after o/r#2 merged", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a release naming no commit beside a merged PR",
			"the release of o/r after o/r#2 merged", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a person after a release", "Jana signs off after the release of o/r with abc1234",
			flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a date", "o/r#2 merged, 2026-12-28", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a person", "Jana signs off after o/r#2 merged", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a person after a blocker", "Jana signs off after [[B]]", flaggedtriage.CouldNotVerify),
	)
	ginkgo.It("does not let a live closer decide against a census wait that holds", func() {
		w := one(pkg.VaultWaitPage{})
		w.sessions = live("idle", time.Minute)
		state := w.sessions[sid]
		state.Ends = "[[B]]"
		w.sessions[sid] = state
		w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
		w.rows[0]["reason"] = "parked-until"
		w.rows[0]["waiting_on"] = map[string]any{
			"summary": noDeadline + "soak window closes 2026-12-28T08:00:00Z"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("does not let a live closer's wait stand against a park_event that is over", func() {
		w := one(pkg.VaultWaitPage{DeferDate: future, ParkEvent: "[[B]]"})
		w.sessions = live("idle", time.Minute)
		state := w.sessions[sid]
		state.Ends = "waiting on [[Open]]"
		w.sessions[sid] = state
		w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
		w.pages["task:Open"] = pkg.VaultWaitPage{Status: "in_progress"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("asks GitHub for the commit as a String, as the schema takes it", func() {
		gomega.Expect(flaggedtriage.ReleaseQuery).To(gomega.ContainSubstring("$commit:String!"))
		gomega.Expect(flaggedtriage.ReleaseQuery).NotTo(gomega.ContainSubstring("GitObjectID"))
	})
	ginkgo.It("does not let a cleared blocker decide a release wait it cannot read", func() {
		w := one(pkg.VaultWaitPage{})
		w.rows[0]["reason"] = "blocked"
		w.rows[0]["waiting_on"] = map[string]any{
			"summary": "the release of o/r and o/x with abc1234", "blockers": []string{"[[B]]"}}
		w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("does not restart a row whose undeferred park_event is prose", func() {
		gomega.Expect(only(one(pkg.VaultWaitPage{ParkEvent: "Jana signs off"})).Verdict).
			To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.DescribeTable("only an allowed census reason restarts an absent session",
		func(reason string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{DeferDate: past})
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
	ginkgo.It("bounds a release read whose child keeps the pipe open", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nsleep 6 &\nsleep 6\n"), 0o700)).
			To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("PATH", dir+":"+os.Getenv("PATH"))
		deps := parked("the release of o/r with abc1234").deps()
		deps.ReleaseTag, deps.ProbeTimeout = nil, time.Second
		start := time.Now()
		report, err := flaggedtriage.Triage(context.Background(), deps)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
		gomega.Expect(time.Since(start)).To(gomega.BeNumerically("<", 4*time.Second))
	})
	ginkgo.It("asks GitHub for the draft state and the labels", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := "#!/bin/sh\ncase \"$*\" in *isDraft*labels*) draft='\"isDraft\":true,\"labels\":[],' ;; esac\n" +
			"echo \"{\\\"state\\\":\\\"OPEN\\\",$draft\\\"headRefOid\\\":\\\"" + head +
			"\\\",\\\"mergeable\\\":\\\"MERGEABLE\\\",\\\"reviews\\\":[],\\\"statusCheckRollup\\\":[]}\"\n"
		gomega.Expect(os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("PATH", dir+":"+os.Getenv("PATH"))
		deps := parked("bot review on o/r#1").deps()
		deps.PullRequest = nil
		report, err := flaggedtriage.Triage(context.Background(), deps)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Rows[0].Reason).To(gomega.ContainSubstring("is a draft"))
	})
	ginkgo.DescribeTable("a finished live row follows the census reasons too",
		func(reason string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{Body: "# Success Criteria\n- [x] a\n"})
			w.sessions = live("idle", time.Minute)
			w.rows[0]["reason"] = reason
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("sleeping", "sleeping", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("refused by the daemon", "mode-switch-refused:busy-target", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("only live", "not-absent", flaggedtriage.ShouldRun),
	)
	ginkgo.DescribeTable("work to do beside unread prose, in every text source",
		func(page pkg.VaultWaitPage, ends, reason string, on map[string]any) {
			w := one(page)
			w.prs = map[string]map[string]any{"o/r#3": openPR("CONFLICTING", "SUCCESS")}
			if ends != "" {
				w.sessions = live("idle", time.Minute)
				state := w.sessions[sid]
				state.Ends = ends
				w.sessions[sid] = state
			}
			w.rows[0]["reason"] = reason
			if on != nil {
				w.rows[0]["waiting_on"] = on
			}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
		},
		ginkgo.Entry("Progress entry", pkg.VaultWaitPage{DeferDate: future,
			Body: "# Progress\n- 2026-12-23 waiting for Jana and o/r#3\n"}, "", "deferred", nil),
		ginkgo.Entry("Progress entry with a second reference", pkg.VaultWaitPage{DeferDate: future,
			Body: "# Progress\n- 2026-12-23 waiting for o/r#3. Review of o/r#9\n"}, "", "deferred", nil),
		ginkgo.Entry("live closer", pkg.VaultWaitPage{}, "Jana signs off, then o/r#3", "not-absent", nil),
		ginkgo.Entry("census", pkg.VaultWaitPage{}, "", "parked-until",
			map[string]any{"summary": noDeadline + "Jana signs off, then o/r#3"}),
	)
	ginkgo.It("says that the daemon may have just opened an open row without a session", func() {
		w := one(pkg.VaultWaitPage{DeferDate: past})
		page := w.pages["task:T"]
		page.SessionID = ""
		w.pages["task:T"] = page
		w.rows[0]["session_id"], w.rows[0]["reason"] = "", ""
		gomega.Expect(only(w).Reason).To(gomega.Equal("the daemon may have just opened it"))
	})
	ginkgo.It("does not clear a Progress wait whose entry goes on", func() {
		w := one(pkg.VaultWaitPage{
			DeferDate: future, Body: "# Progress\n- 2026-12-23 waiting for o/r#2. Then Jana signs off\n",
		})
		w.prs = map[string]map[string]any{"o/r#2": {"state": "MERGED"}}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
})

var _ = ginkgo.Describe("Triage a superseded bot review", func() {
	const body = "Automated review superseded — no review was posted.\n\nThe current head needs a fresh review."
	comment := func(commit, submitted, body string) map[string]any {
		out := review("COMMENTED", commit)
		out["submittedAt"], out["body"] = submitted, body
		return out
	}
	ginkgo.DescribeTable("is no pending review",
		func(want flaggedtriage.Verdict, reason string, reviews ...any) {
			w := parked("bot review on o/r#1")
			w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS", reviews...)}
			got := only(w)
			gomega.Expect(got.Verdict).To(gomega.Equal(want))
			gomega.Expect(got.Reason).To(gomega.ContainSubstring(reason))
		},
		ginkgo.Entry("59 minutes old", flaggedtriage.ReasonVerified, "review superseded, re-queue expected",
			comment(head, "2026-12-23T11:01:00Z", body)),
		ginkgo.Entry("60 minutes old", flaggedtriage.ShouldRun,
			"review superseded 60 min ago and not repeated; request it again", comment(head, "2026-12-23T11:00:00Z", body)),
		ginkgo.Entry("the newest of two counts", flaggedtriage.ReasonVerified, "re-queue expected",
			comment(head, "2026-12-23T09:00:00Z", body), comment(head, "2026-12-23T11:30:00Z", body)),
		ginkgo.Entry("approved later on the head", flaggedtriage.ShouldRun, "is approved on its head",
			comment(head, "2026-12-23T09:00:00Z", body), review("APPROVED", head)),
		ginkgo.Entry("old, on an old head", flaggedtriage.CouldNotVerify, "none since",
			comment("old", "2026-12-23T09:00:00Z", body)),
		ginkgo.Entry("fresh, on an old head", flaggedtriage.ReasonVerified, "re-queue expected",
			comment("old", "2026-12-23T11:30:00Z", body)),
		ginkgo.Entry("another comment after it", flaggedtriage.ShouldRun, "request it again",
			comment(head, "2026-12-23T09:00:00Z", body), comment(head, "2026-12-23T11:30:00Z", "nice")),
		ginkgo.Entry("decided after it, on an old head", flaggedtriage.ReasonVerified, "still waits for a review of its head",
			comment("old", "2026-12-23T09:00:00Z", body), review("APPROVED", "old")),
		ginkgo.Entry("another author decided on an old head", flaggedtriage.ShouldRun, "request it again",
			comment(head, "2026-12-23T09:00:00Z", body), map[string]any{"state": "APPROVED",
				"author": map[string]any{"login": "Jana"}, "commit": map[string]any{"oid": "old"}}),
		ginkgo.Entry("another comment", flaggedtriage.ReasonVerified, "still waits for a review of its head",
			comment(head, "2026-12-23T09:00:00Z", "Looks fine. Automated review superseded — no review was posted")),
		ginkgo.Entry("unreadable date", flaggedtriage.CouldNotVerify, "unreadable date", comment(head, "yesterday", body)),
	)
})

// understood holds the texts a script decides.
var understood = map[string]flaggedtriage.Verdict{
	"review of o/r#1":          flaggedtriage.ReasonVerified,
	"waiting for o/r#2 merged": flaggedtriage.ShouldRun,
	"waiting on [[Open]]":      flaggedtriage.ReasonVerified,
	"[[B]]":                    flaggedtriage.ShouldRun,
	"soak window closes 2026-12-28T08:00:00Z":         flaggedtriage.ReasonVerified,
	"the 24 h observation window -> 2026-12-28 08:00": flaggedtriage.ReasonVerified,
	"parked on card " + cardID:                        flaggedtriage.ShouldRun,
	"waiting for the release of o/r with abc1234":     flaggedtriage.ShouldRun,
}

// waitSources puts one text into each place a wait is read from.
var waitSources = map[string]func(text string) *world{
	"park_event": parked,
	"live closer": func(text string) *world {
		w := one(pkg.VaultWaitPage{})
		w.sessions = live("idle", time.Minute)
		state := w.sessions[sid]
		state.Ends = text
		w.sessions[sid] = state
		return w
	},
	"census": func(text string) *world {
		return waitingOn(one(pkg.VaultWaitPage{}), "parked-until", map[string]any{"summary": noDeadline + text})
	},
}

func progress(entries string) *world {
	return one(pkg.VaultWaitPage{DeferDate: future, Body: "# Success Criteria\n- [ ] a\n# Progress\n" + entries})
}

func decide(w *world) flaggedtriage.Row {
	w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS"), "o/r#2": {"state": "MERGED"}}
	w.pages["task:Open"] = pkg.VaultWaitPage{Status: "in_progress"}
	w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
	w.tag = "v1.0.0"
	return only(w)
}

var _ = ginkgo.Describe("A wait text is decided only when all of it is understood", func() {
	ginkgo.It("decides the texts it understands, in every source", func() {
		for source, world := range waitSources {
			for text, want := range understood {
				gomega.Expect(decide(world(text)).Verdict).To(gomega.Equal(want), "%s: %s", source, text)
			}
		}
	})
	ginkgo.It("decides none of them once an unknown word is added anywhere", func() {
		for source, world := range waitSources {
			for text := range understood {
				words := strings.Fields(strings.ReplaceAll(text, "[[B]]", "[[B]] "))
				for at := 0; at <= len(words); at++ {
					for _, extra := range []string{
						"Jana", "not", "or", "either", "if", "unless", "before", "by", "after", "until", "deploy",
						"approval", "operator", "answer", "14:00", "2026-12-29", "|", "~~", "[[Open]]", "o/r#1,",
					} {
						mutant := strings.Join(words[:at], " ") + " " + extra + " " + strings.Join(words[at:], " ")
						got := decide(world(strings.TrimSpace(mutant)))
						gomega.Expect(got.Verdict).NotTo(gomega.Equal(flaggedtriage.ShouldRun), "%s: %s", source, mutant)
						if !strings.ContainsAny(extra, "[#") {
							gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify), "%s: %s", source, mutant)
						}
					}
				}
			}
		}
	})
	ginkgo.DescribeTable("needs a reader in every source",
		func(text string) {
			for source, world := range waitSources {
				got := decide(world(text))
				gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify), source)
				gomega.Expect(got.Brief).NotTo(gomega.BeNil(), source)
			}
		},
		ginkgo.Entry(nil, "clock-bound on Jana's answer"),
		ginkgo.Entry(nil, "24 h window closes once the operator answers"),
		ginkgo.Entry(nil, "no longer clock-bound, next step is mine"),
		ginkgo.Entry(nil, "2026-12-10 parked until the 24 h window closes"),
		ginkgo.Entry(nil, "next step: Jana signs off 2026-12-28"),
		ginkgo.Entry(nil, "next call with the vendor 2026-12-28"),
		ginkgo.Entry(nil, "24 h window closes 2026-12-22, Jana looks at it 2026-12-28"),
		ginkgo.Entry(nil, "Jana delivers the file for [[Open]]"),
		ginkgo.Entry(nil, "Jana signs the contract, see o/r#1"),
		ginkgo.Entry(nil, "vendor fixes the API; next poll round 14:00"),
		ginkgo.Entry(nil, "Jana's next message; re-check 14:00"),
		ginkgo.Entry(nil, "no longer waiting on o/r#1"),
		ginkgo.Entry(nil, "blocked on review of o/r#1"),
		ginkgo.Entry(nil, "operator answer and o/r#2"),
		ginkgo.Entry(nil, "operator answer on o/r#1"),
		ginkgo.Entry(nil, "o/r#2 merged, waiting for the verdict"),
		ginkgo.Entry(nil, "the PR and o/r#2"),
		ginkgo.Entry(nil, "approval and [[B]]"),
		ginkgo.Entry(nil, "request the review of o/r#1"),
		ginkgo.Entry(nil, "review o/r#1"),
		ginkgo.Entry(nil, "merge o/r#1"),
		ginkgo.Entry(nil, "o/r#2 merged (background build must finish)"),
		ginkgo.Entry(nil, "o/r#2 (watcher: Jana signs first)"),
		ginkgo.Entry(nil, "card "+cardID+" answered, waiting for o/r#1"),
		ginkgo.Entry(nil, "card "+cardID+" and [[Open]]"),
		ginkgo.Entry(nil, "o/r#1 | o/r#2"),
		ginkgo.Entry(nil, "~~o/r#2~~"),
		ginkgo.Entry(nil, "[[B|Jana signs]]"),
		ginkgo.Entry(nil, "https://github.com/o/r/pull/2,Jana-signs"),
		ginkgo.Entry(nil, "soak window closes 2026-12-28T08:00:00Z…"),
		ginkgo.Entry(nil, "opened o/r#1, awaiting bot review"),
	)
	ginkgo.DescribeTable("no verdict is read out of Progress",
		func(entries string) {
			got := decide(progress(entries))
			gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
			gomega.Expect(got.Brief.WaitText).To(gomega.Equal("no current wait text"))
		},
		ginkgo.Entry("merged", "- 2026-12-23 waiting for o/r#2\n"),
		ginkgo.Entry("pending", "- 2026-12-23 waiting for o/r#1\n"),
		ginkgo.Entry("window", "- 2026-12-23 soak window closes 2026-12-28T08:00:00Z\n"),
	)
	ginkgo.DescribeTable("a finished blocker leaves a declared wait standing",
		func(change func(w *world, page *pkg.VaultWaitPage), want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{BlockedBy: []string{"[[B]]"}})
			page := w.pages["task:T"]
			change(w, &page)
			w.pages["task:T"] = page
			gomega.Expect(decide(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("none", func(*world, *pkg.VaultWaitPage) {}, flaggedtriage.ShouldRun),
		ginkgo.Entry("park_event", func(_ *world, page *pkg.VaultWaitPage) { page.ParkEvent = "Jana signs" }, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("live closer", func(w *world, _ *pkg.VaultWaitPage) {
			w.sessions = map[string]flaggedtriage.SessionState{sid: {Live: true, Status: "idle", TranscriptRead: true, Ends: "Jana signs"}}
		}, flaggedtriage.CouldNotVerify),
	)
	ginkgo.It("does not cut a reference out of a truncated summary", func() {
		w := waitingOn(one(pkg.VaultWaitPage{}), "parked-until", map[string]any{"summary": noDeadline + "o/r#2…"})
		gomega.Expect(decide(w).Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.DescribeTable("shows the reader every kind of note",
		func(entries string, want ...string) {
			gomega.Expect(decide(progress(entries)).Brief.Progress).To(gomega.Equal(want))
		},
		ginkgo.Entry("prose under a dated heading", "- 2026-12-22 a\n### 2026-12-23\nwaiting for Jana\nstill\n",
			"waiting for Jana still", "- 2026-12-22 a"),
		ginkgo.Entry("a heading that says it", "- 2026-12-22 a\n### 2026-12-23 — waiting for Jana\n",
			"### 2026-12-23 — waiting for Jana", "- 2026-12-22 a"),
		ginkgo.Entry("a fenced heading is text", "- 2026-12-22 a\n```\n# Next\n- x\n```\n- 2026-12-23 b\n",
			"- 2026-12-23 b", "- 2026-12-22 a ``` # Next - x ```"),
	)
	ginkgo.DescribeTable("a declared wait that ended restarts a row unless the daemon gave up on it",
		func(reason, entries string, want flaggedtriage.Verdict) {
			for _, change := range []func(*pkg.VaultWaitPage){
				func(p *pkg.VaultWaitPage) { p.DeferDate = past },
				func(p *pkg.VaultWaitPage) { p.DeferDate, p.BlockedBy = "", []string{"[[B]]"} },
			} {
				w := progress(entries)
				page := w.pages["task:T"]
				change(&page)
				w.pages["task:T"] = page
				w.rows[0]["reason"] = reason
				gomega.Expect(decide(w).Verdict).To(gomega.Equal(want), page.DeferDate)
			}
		},
		ginkgo.Entry("opens by itself", "deferred", "- 2026-12-23 awaiting Jana\n", flaggedtriage.ShouldRun),
		ginkgo.Entry("blocked", "blocked", "- 2026-12-23 awaiting Jana\n", flaggedtriage.ShouldRun),
		ginkgo.Entry("churn, with a note", "resume-churn", "- 2026-12-23 awaiting Jana\n", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("stalled, with a note", "progress-stalled", "- 2026-12-23 on hold until Jana signs\n", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("churn, nothing noted", "resume-churn", "", flaggedtriage.ShouldRun),
	)
})
