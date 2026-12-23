// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

const (
	sid    = "11111111-2222-3333-4444-555555555555"
	cardID = "0123456789abcdef0123456789abcdef"
	head   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	past   = "2026-12-23T09:22:00Z"
	future = "2026-12-28T09:00:00Z"
)

var (
	now     = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	errDown = errors.New("connection refused")
)

// world is everything the run reads; the zero value answers "nothing there".
type world struct {
	rows        []map[string]any
	rawCensus   string
	censusErr   error
	sessions    map[string]flaggedtriage.SessionState
	sessionsErr error
	pages       map[string]pkg.VaultWaitPage
	pageErr     error
	prs         map[string]map[string]any
	prCalls     atomic.Int64
	tag         string
	releaseErr  error
	cards       map[string]map[string]any
	cardErr     error
	openCards   []map[string]any
	openErr     error
	holds       map[string]string
	holdErr     error
}

func (w *world) deps() flaggedtriage.Deps {
	return flaggedtriage.Deps{
		Now: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime { return libtime.DateTime(now) }),
		Census: func(context.Context) ([]byte, error) {
			if w.censusErr != nil || w.rawCensus != "" {
				return []byte(w.rawCensus), w.censusErr
			}
			return json.Marshal(map[string]any{"rows": w.rows})
		},
		Sessions: func(context.Context, []string) (map[string]flaggedtriage.SessionState, error) {
			return w.sessions, w.sessionsErr
		},
		Page: func(_ context.Context, key flaggedtriage.Key) (pkg.VaultWaitPage, bool, error) {
			page, ok := w.pages[key.Kind+":"+key.Name]
			return page, ok, w.pageErr
		},
		PullRequest: func(ctx context.Context, repo string, number int) (map[string]any, error) {
			w.prCalls.Add(1)
			data, ok := w.prs[fmt.Sprintf("%s#%d", repo, number)]
			if !ok {
				return nil, errDown
			}
			if data["hang"] == true {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return data, nil
		},
		ReleaseTag: func(context.Context, string, string) (string, error) { return w.tag, w.releaseErr },
		Card: func(_ context.Context, id string) (map[string]any, bool, error) {
			card, ok := w.cards[id]
			return card, ok, w.cardErr
		},
		OpenCards: func(context.Context) ([]map[string]any, error) { return w.openCards, w.openErr },
		Held: func(_ context.Context, id string) (string, bool, error) {
			reason, held := w.holds[id]
			return reason, held, w.holdErr
		},
	}
}

func row(kind, name, flagSetBy, reason string) map[string]any {
	return map[string]any{
		"vault": "v", "kind": kind, "name": name, "session_id": sid,
		"decision": "held", "reason": reason, "flag_set_by": flagSetBy,
	}
}

// one is a world with a single flagged task "T" on the given page.
func one(page pkg.VaultWaitPage) *world {
	page.Flagged, page.SessionID = true, sid
	if page.Status == "" {
		page.Status = "in_progress"
	}
	if page.Body == "" {
		page.Body = "# Success Criteria\n\n- [ ] SC1\n"
	}
	return &world{
		rows:  []map[string]any{row("task", "T", "operator", "deferred")},
		pages: map[string]pkg.VaultWaitPage{"task:T": page},
	}
}

func parked(event string) *world {
	return one(pkg.VaultWaitPage{DeferDate: future, ParkEvent: event})
}

func triage(w *world) *flaggedtriage.Report {
	report, err := flaggedtriage.Triage(context.Background(), w.deps())
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return report
}

func only(w *world) flaggedtriage.Row {
	report := triage(w)
	gomega.Expect(report.Rows).To(gomega.HaveLen(1))
	return report.Rows[0]
}

func review(state, commit string) map[string]any {
	return map[string]any{
		"state": state, "author": map[string]any{"login": "bot"},
		"commit": map[string]any{"oid": commit},
	}
}

func openPR(mergeable, check string, reviews ...any) map[string]any {
	status, conclusion := "COMPLETED", check
	if check == "" {
		status = "IN_PROGRESS"
	}
	return map[string]any{
		"state": "OPEN", "isDraft": false, "labels": []any{}, "headRefOid": head, "mergeable": mergeable,
		"reviews": append([]any{}, reviews...),
		"statusCheckRollup": []any{
			map[string]any{"name": "test", "status": status, "conclusion": conclusion},
		},
	}
}

func withField(pr map[string]any, key string, value any) map[string]any {
	pr[key] = value
	return pr
}

// withChecks is an open pull request whose one check ran twice, listed newest first,
// beside a same-named check of another workflow.
func withChecks(first, second string) map[string]any {
	run := func(workflow, started, conclusion string) map[string]any {
		return map[string]any{"workflowName": workflow, "name": "test", "status": "COMPLETED",
			"startedAt": started, "conclusion": conclusion}
	}
	return withField(openPR("MERGEABLE", "SUCCESS"), "statusCheckRollup", []any{
		run("CI", "2026-12-23T11:00:00Z", second), run("CI", "2026-12-23T10:00:00Z", first),
		run("Other", "2026-12-23T09:00:00Z", "SUCCESS"),
	})
}

func openCard() map[string]any {
	return map[string]any{
		"item_id": cardID, "state": "open", "target": "operator",
		"liveness_ref": "session:" + sid, "payload": "Deploy v2 to prod?",
	}
}

func live(status string, age time.Duration) map[string]flaggedtriage.SessionState {
	return map[string]flaggedtriage.SessionState{
		sid: {Live: true, Status: status, TranscriptAge: age, TranscriptRead: true},
	}
}

var _ = ginkgo.Describe("Triage sessions", func() {
	ginkgo.DescribeTable("a live session",
		func(status string, age time.Duration, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{Body: "# Success Criteria\n- [x] finished\n"})
			w.sessions = live(status, age)
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("busy and writing runs", "busy", time.Minute, flaggedtriage.Running),
		ginkgo.Entry("in a shell call runs", "shell", time.Minute, flaggedtriage.Running),
		ginkgo.Entry("busy but silent is not decided", "busy", 30*time.Minute, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("idle does not", "idle", time.Second, flaggedtriage.ShouldRun),
	)
	ginkgo.It("puts an idle session's open card to the operator with its question", func() {
		w := one(pkg.VaultWaitPage{})
		w.sessions = live("idle", time.Minute)
		w.openCards = []map[string]any{openCard()}
		report := triage(w)
		got := report.Rows[0]
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.NeedsOperator))
		gomega.Expect(got.Question).To(gomega.Equal("Deploy v2 to prod?"))
		gomega.Expect(got.CardOpen).To(gomega.BeTrue())
		gomega.Expect(report.Green).To(gomega.BeTrue())
	})
	ginkgo.It("names the pending call of a prompt that has no card, and is not green", func() {
		w := one(pkg.VaultWaitPage{})
		w.sessions = live("waiting", time.Minute)
		state := w.sessions[sid]
		state.PendingCall = "Bash: git push"
		w.sessions[sid] = state
		report := triage(w)
		gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(flaggedtriage.NeedsOperator))
		gomega.Expect(report.Rows[0].Question).To(gomega.Equal("Bash: git push"))
		gomega.Expect(report.Green).To(gomega.BeFalse())
	})
	ginkgo.DescribeTable("an idle session's own ⏰ Ends: is probed",
		func(ends string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{})
			w.sessions = live("idle", time.Minute)
			state := w.sessions[sid]
			state.Ends = ends
			w.sessions[sid] = state
			w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("pending PR", "o/r#1 reviewed", flaggedtriage.ReasonVerified),
		ginkgo.Entry("pending PR with its watcher", "o/r#1 reviewed (watcher, card "+cardID+")", flaggedtriage.ReasonVerified),
		ginkgo.Entry("bare clock time", "the 12:30 round (now 11:58)", flaggedtriage.CouldNotVerify),
	)
})

var _ = ginkgo.Describe("Triage page rules", func() {
	ginkgo.DescribeTable("finished means gating boxes exist and none is open",
		func(body string, want flaggedtriage.Verdict, reason string) {
			got := only(one(pkg.VaultWaitPage{Body: body}))
			gomega.Expect(got.Verdict).To(gomega.Equal(want))
			gomega.Expect(got.Reason).To(gomega.ContainSubstring(reason))
		},
		ginkgo.Entry("all ticked, open task rows ignored",
			"# Success Criteria\n- [x] a\n# Definition of Done\n- [x] b\n# Tasks\n- [ ] c\n",
			flaggedtriage.ShouldRun, "finished but not closed"),
		ginkgo.Entry("open definition of done",
			"# Success Criteria\n- [x] a\n# Definition of Done\n- [/] b\n",
			flaggedtriage.CouldNotVerify, "needs reading"),
		ginkgo.Entry("open completion gate",
			"# Success Criteria\n- [x] a\n# Completion Gate\n- [ ] b\n",
			flaggedtriage.CouldNotVerify, "needs reading"),
		ginkgo.Entry("no gating section", "# Tasks\n- [x] c\n",
			flaggedtriage.CouldNotVerify, "needs reading"),
	)
	ginkgo.It("closes a finished row out of a future defer", func() {
		got := only(one(pkg.VaultWaitPage{DeferDate: future, Body: "# Success Criteria\n- [x] a\n"}))
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.ShouldRun))
	})
	ginkgo.It("leaves an operator hold alone, finished or not", func() {
		got := only(one(pkg.VaultWaitPage{Status: "hold", Body: "# Success Criteria\n- [x] a\n"}))
		gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
		gomega.Expect(got.Reason).To(gomega.Equal("operator hold"))
	})
	ginkgo.It("asks the operator about an agent-set flag", func() {
		w := one(pkg.VaultWaitPage{})
		w.rows[0]["flag_set_by"] = "test-agent"
		report := triage(w)
		gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(flaggedtriage.NeedsOperator))
		gomega.Expect(report.Rows[0].Question).To(gomega.ContainSubstring("test-agent"))
		gomega.Expect(report.Green).To(gomega.BeFalse())
	})
	ginkgo.DescribeTable("blocked_by",
		func(kind, status, deferDate, event string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{
				BlockedBy: []string{"[[B|alias]]"}, DeferDate: deferDate, ParkEvent: event,
			})
			if kind != "" {
				w.pages[kind+":B"] = pkg.VaultWaitPage{Status: status}
			}
			got := only(w)
			gomega.Expect(got.Verdict).To(gomega.Equal(want))
			if event == "" && deferDate == "" {
				gomega.Expect(got.Reason).To(gomega.ContainSubstring(`"B"`))
			}
		},
		ginkgo.Entry("open", "task", "in_progress", "", "", flaggedtriage.ReasonVerified),
		ginkgo.Entry("completed", "task", "completed", "", "", flaggedtriage.ShouldRun),
		ginkgo.Entry("completed goal, unread defer", "goal", "completed", future, "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("missing", "", "", "", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("aborted", "task", "aborted", "", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("completed, later date window holds", "task", "completed",
			future, "24 h window closes 2026-12-28T08:00:00Z", flaggedtriage.ReasonVerified),
	)
	ginkgo.DescribeTable("a title that several blocker pages share",
		func(task, goal string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{BlockedBy: []string{"[[B]]"}})
			w.pages["task:B"] = pkg.VaultWaitPage{Status: task}
			w.pages["goal:B"] = pkg.VaultWaitPage{Status: goal}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("open goal behind a completed task", "completed", "in_progress", flaggedtriage.ReasonVerified),
		ginkgo.Entry("aborted goal behind a completed task", "completed", "aborted", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("both completed", "completed", "completed", flaggedtriage.ShouldRun),
	)
	ginkgo.DescribeTable("a row that names itself as its blocker",
		func(page pkg.VaultWaitPage) {
			got := only(one(page))
			gomega.Expect(got.Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
			gomega.Expect(got.Reason).To(gomega.ContainSubstring("drop the edge"))
		},
		ginkgo.Entry("in blocked_by", pkg.VaultWaitPage{BlockedBy: []string{"[[T]]"}}),
		ginkgo.Entry("in its wait text", pkg.VaultWaitPage{DeferDate: future, ParkEvent: "waiting on [[T|me]]"}),
	)
	ginkgo.DescribeTable("defer_date",
		func(deferDate, event, recurring string, want flaggedtriage.Verdict) {
			got := only(one(pkg.VaultWaitPage{
				DeferDate: deferDate, ParkEvent: event, Recurring: recurring,
			}))
			gomega.Expect(got.Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("past", past, "", "", flaggedtriage.ShouldRun),
		ginkgo.Entry("past, the declared window is still open", past, "24 h window closes 2026-12-28T08:00:00Z", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("past, free text", past, "Jana signs", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, dated window", future, "24 h window closes 2026-12-28T08:00:00Z", "", flaggedtriage.ReasonVerified),
		ginkgo.Entry("future, undated window", future, "24 h observation window 4 closes", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, window that has not begun", future, "the fix is deployed; next 7-day window starts there", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, window date already past", future, "window closes 2026-12-22", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, free text", future, "Jana hands over the file after Christmas", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, a person beside a date", future, "Jana signs 2026-12-28", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, own reading at a date", future, "next nightly reading 2026-12-28", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, event with a hoped-for date", future, "operator answers by 2026-12-28", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, date only restates the defer", future, "vendor call, parked until 2026-12-28", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, no wait text", future, "", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("future, recurring", future, "", "weekly", flaggedtriage.ReasonVerified),
		ginkgo.Entry("unreadable", "soon", "", "", flaggedtriage.CouldNotVerify),
	)
	ginkgo.DescribeTable("the newest park entry stands in for park_event",
		func(progress string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{
				DeferDate: future, Body: "# Success Criteria\n- [ ] a\n# Progress\n" + progress,
			})
			w.prs = map[string]map[string]any{
				"o/r#1": openPR("MERGEABLE", "SUCCESS"), "o/r#2": {"state": "MERGED"},
			}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("oldest first",
			"- 2026-12-22 — waiting for o/r#2\n- 2026-12-23 — waiting for o/r#1\n", flaggedtriage.ReasonVerified),
		ginkgo.Entry("newest first",
			"- 2026-12-23 — waiting for o/r#2\n- 2026-12-22 — waiting for o/r#1\n", flaggedtriage.ShouldRun),
		ginkgo.Entry("a dated wait beside a reference it does not probe",
			"- 2026-12-22 — waiting for the 2026-12-28 reading. Then merge o/r#2.\n", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("park as part of a name is no wait",
			"- 2026-12-22 — seeded park-gone row, card "+cardID+" answered\n", flaggedtriage.CouldNotVerify),
	)
	ginkgo.DescribeTable("churn is never verified by itself",
		func(reason, event string, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{ParkEvent: event})
			w.rows[0]["reason"] = reason
			w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("resume-churn without a wait", "resume-churn", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("held-no-park without a wait", "held-no-park", "", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("resume-churn on a pending PR", "resume-churn", "review of o/r#1", flaggedtriage.ReasonVerified),
	)
})

var _ = ginkgo.Describe("Triage observables", func() {
	ginkgo.DescribeTable("a named pull request",
		func(pr map[string]any, want flaggedtriage.Verdict) {
			w := parked("bot review on o/r#1")
			w.prs = map[string]map[string]any{"o/r#1": pr}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("merged", map[string]any{"state": "MERGED"}, flaggedtriage.ShouldRun),
		ginkgo.Entry("closed", map[string]any{"state": "CLOSED"}, flaggedtriage.ShouldRun),
		ginkgo.Entry("approved on head", openPR("MERGEABLE", "SUCCESS", review("APPROVED", head)), flaggedtriage.ShouldRun),
		ginkgo.Entry("approved on an old head", openPR("MERGEABLE", "SUCCESS", review("APPROVED", "old")), flaggedtriage.ReasonVerified),
		ginkgo.Entry("changes requested on head", openPR("MERGEABLE", "SUCCESS", review("CHANGES_REQUESTED", head)), flaggedtriage.ShouldRun),
		ginkgo.Entry("changes requested on an old head", openPR("MERGEABLE", "SUCCESS", review("CHANGES_REQUESTED", "old")), flaggedtriage.ReasonVerified),
		ginkgo.Entry("conflicting", openPR("CONFLICTING", "SUCCESS"), flaggedtriage.ShouldRun),
		ginkgo.Entry("failed check", openPR("MERGEABLE", "FAILURE"), flaggedtriage.ShouldRun),
		ginkgo.Entry("draft", withField(openPR("MERGEABLE", "SUCCESS"), "isDraft", true), flaggedtriage.ShouldRun),
		ginkgo.Entry("no isDraft field", withField(openPR("MERGEABLE", "SUCCESS"), "isDraft", nil), flaggedtriage.CouldNotVerify),
		ginkgo.Entry("labelled do-not-merge, its check failed", withField(openPR("MERGEABLE", "FAILURE"),
			"labels", []any{map[string]any{"name": "do-not-merge"}}), flaggedtriage.CouldNotVerify),
		ginkgo.Entry("failed check that was re-run", withChecks("FAILURE", "SUCCESS"), flaggedtriage.ReasonVerified),
		ginkgo.Entry("passed check that failed on its re-run", withChecks("SUCCESS", "FAILURE"), flaggedtriage.ShouldRun),
		ginkgo.Entry("failed check without a start time beside a passed one", withField(openPR("MERGEABLE", "SUCCESS"),
			"statusCheckRollup", []any{
				map[string]any{"name": "test", "status": "COMPLETED", "conclusion": "FAILURE"},
				map[string]any{"name": "test", "status": "COMPLETED", "startedAt": past, "conclusion": "SUCCESS"},
			}), flaggedtriage.ShouldRun),
		ginkgo.Entry("no review yet", openPR("MERGEABLE", "SUCCESS"), flaggedtriage.ReasonVerified),
		ginkgo.Entry("approved, checks running", openPR("MERGEABLE", "", review("APPROVED", head)), flaggedtriage.ReasonVerified),
		ginkgo.Entry("mergeability not computed", openPR("UNKNOWN", "SUCCESS"), flaggedtriage.CouldNotVerify),
		ginkgo.Entry("unknown state", map[string]any{"state": "?"}, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("no reviews field", map[string]any{"state": "OPEN", "headRefOid": head, "mergeable": "MERGEABLE"}, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("probe error", nil, flaggedtriage.CouldNotVerify),
	)
	ginkgo.It("turns a hanging probe into could-not-verify", func() {
		w := parked("review of o/r#1")
		w.prs = map[string]map[string]any{"o/r#1": {"hang": true}}
		deps := w.deps()
		deps.ProbeTimeout = 10 * time.Millisecond
		report, err := flaggedtriage.Triage(context.Background(), deps)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.DescribeTable("several pull requests",
		func(event string, want flaggedtriage.Verdict) {
			w := parked(event)
			w.pages["task:B"] = pkg.VaultWaitPage{Status: "completed"}
			w.prs = map[string]map[string]any{
				"o/r#1": openPR("MERGEABLE", "SUCCESS"), "o/r#2": {"state": "MERGED"},
				"o/r#3": openPR("CONFLICTING", "SUCCESS"),
			}
			gomega.Expect(only(w).Verdict).To(gomega.Equal(want))
		},
		ginkgo.Entry("one still pending holds", "o/r#1 and o/r#2", flaggedtriage.ReasonVerified),
		ginkgo.Entry("either of two", "o/r#1 or o/r#2", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("one with work to do runs", "o/r#1 and o/r#3", flaggedtriage.ShouldRun),
		ginkgo.Entry("one unreadable is not verified", "o/r#1 and o/r#9", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a bare number names no repo", "review of PR #1", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("work to do beside a later date", "soak until 2026-12-28, then o/r#3", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("work to do beside a person", "Jana signs off after o/r#3 is rebased", flaggedtriage.CouldNotVerify),
		ginkgo.Entry("a bare number beside a finished blocker", "[[B]] and review of #7", flaggedtriage.CouldNotVerify),
	)
	ginkgo.DescribeTable("a named release",
		func(tag string, err error, want flaggedtriage.Verdict) {
			w := parked("a release of bborbe/foo containing abc1234")
			w.tag, w.releaseErr = tag, err
			report := triage(w)
			gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(want))
			gomega.Expect(report.GitHubCalls).To(gomega.Equal(int64(1)))
		},
		ginkgo.Entry("out", "v1.2.3", nil, flaggedtriage.ShouldRun),
		ginkgo.Entry("not yet", "", nil, flaggedtriage.ReasonVerified),
		ginkgo.Entry("probe error", "", errDown, flaggedtriage.CouldNotVerify),
	)
	ginkgo.DescribeTable("a named card",
		func(deferDate string, card map[string]any, err error, want flaggedtriage.Verdict) {
			w := one(pkg.VaultWaitPage{DeferDate: deferDate, ParkEvent: "operator answer to card " + cardID})
			w.cardErr = err
			if card != nil {
				w.cards = map[string]map[string]any{cardID: card}
			}
			got := only(w)
			gomega.Expect(got.Verdict).To(gomega.Equal(want))
			if want == flaggedtriage.NeedsOperator {
				gomega.Expect(got.Question).To(gomega.Equal("Deploy v2 to prod?"))
				gomega.Expect(got.CardOpen).To(gomega.BeTrue())
			}
		},
		ginkgo.Entry("open", future, openCard(), nil, flaggedtriage.NeedsOperator),
		ginkgo.Entry("open past the defer", past, openCard(), nil, flaggedtriage.NeedsOperator),
		ginkgo.Entry("answered", future, map[string]any{"state": "answered", "answered_at": past}, nil, flaggedtriage.ShouldRun),
		ginkgo.Entry("closed unanswered", future, map[string]any{"state": "closed"}, nil, flaggedtriage.ShouldRun),
		ginkgo.Entry("missing", future, nil, nil, flaggedtriage.ShouldRun),
		ginkgo.Entry("no state", future, map[string]any{}, nil, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("store down", future, nil, errDown, flaggedtriage.CouldNotVerify),
		ginkgo.Entry("store down past the defer", past, nil, errDown, flaggedtriage.CouldNotVerify),
	)
	ginkgo.It("cannot look up a shortened card id", func() {
		gomega.Expect(only(parked("card `1e0f6f61…` until 2026-12-28")).Verdict).
			To(gomega.Equal(flaggedtriage.CouldNotVerify))
	})
	ginkgo.It("probes a blocker the wait text names", func() {
		w := parked("waiting on [[B]]")
		w.pages["task:B"] = pkg.VaultWaitPage{Status: "in_progress"}
		gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
	})
	ginkgo.It("reads a pull request two rows share once", func() {
		w := parked("review of o/r#1")
		w.rows = append(w.rows, row("goal", "G", "operator", "deferred"))
		w.pages["goal:G"] = w.pages["task:T"]
		w.prs = map[string]map[string]any{"o/r#1": openPR("MERGEABLE", "SUCCESS")}
		report := triage(w)
		gomega.Expect(report.Counts[flaggedtriage.ReasonVerified]).To(gomega.Equal(2))
		gomega.Expect(w.prCalls.Load()).To(gomega.Equal(int64(1)))
		gomega.Expect(report.GitHubCalls).To(gomega.Equal(int64(1)))
	})
	ginkgo.DescribeTable("a failed local read is never verified",
		func(fail func(w *world)) {
			w := parked("24 h window closes 2026-12-28T08:00:00Z")
			gomega.Expect(only(w).Verdict).To(gomega.Equal(flaggedtriage.ReasonVerified))
			fail(w)
			report := triage(w)
			gomega.Expect(report.Rows[0].Verdict).To(gomega.Equal(flaggedtriage.CouldNotVerify))
			gomega.Expect(report.Green).To(gomega.BeFalse())
		},
		ginkgo.Entry("page", func(w *world) { w.pageErr = errDown }),
		ginkgo.Entry("page missing", func(w *world) { w.pages = nil }),
		ginkgo.Entry("closer log", func(w *world) {
			w.sessions = map[string]flaggedtriage.SessionState{sid: {Live: true, Status: "idle", EndsFailed: true}}
		}),
		ginkgo.Entry("session changed since the census", func(w *world) { w.rows[0]["session_id"] = "" }),
		ginkgo.Entry("open row without a session, maybe just opened", func(w *world) {
			w.rows[0]["session_id"], w.rows[0]["reason"], w.pages["task:T"] = "", "", pkg.VaultWaitPage{
				Status: "in_progress", Flag: "true", Flagged: true, DeferDate: past}
		}),
		ginkgo.Entry("session registry", func(w *world) { w.sessionsErr = errDown }),
		ginkgo.Entry("open cards", func(w *world) { w.openErr = errDown }),
	)
})

var _ = ginkgo.Describe("Triage census", func() {
	ginkgo.It("covers every flag_set_by key once, as a row or as flag_off", func() {
		w := one(pkg.VaultWaitPage{})
		on := pkg.VaultWaitPage{Status: "in_progress", Flag: "true", Flagged: true}
		w.pages = map[string]pkg.VaultWaitPage{
			"task:Same": on, "topic:X": on, // goal:Same has no page
			"goal:Off": {Status: "in_progress", Flag: "false"}, "task:NoFlag": {Status: "in_progress"},
		}
		w.rows = []map[string]any{
			row("task", "Same", "operator", ""), row("goal", "Same", "legacy", ""),
			row("task", "Same", "operator", ""), row("topic", "X", "agent", ""),
			row("goal", "Off", "operator", ""), row("task", "NoFlag", "operator", ""),
			row("goal", "Unflagged", "", "flag-provenance-unrecorded: …"),
		}
		report := triage(w)
		keys := make([]flaggedtriage.Key, 0, len(report.Rows))
		for _, got := range report.Rows {
			keys = append(keys, got.Key)
		}
		gomega.Expect(keys).To(gomega.ConsistOf(
			flaggedtriage.Key{Vault: "v", Kind: "task", Name: "Same"},
			flaggedtriage.Key{Vault: "v", Kind: "goal", Name: "Same"},
			flaggedtriage.Key{Vault: "v", Kind: "topic", Name: "X"},
		))
		gomega.Expect(report.Census).To(gomega.Equal(flaggedtriage.Census{
			Rows: 7, Flagged: 5, Unflagged: 1, Duplicates: 1,
			FlagOff: []flaggedtriage.FlagOff{
				{Key: flaggedtriage.Key{Vault: "v", Kind: "goal", Name: "Off"}, Flag: "false"},
				{Key: flaggedtriage.Key{Vault: "v", Kind: "task", Name: "NoFlag"}},
			},
		}))
		gomega.Expect(len(report.Rows) + len(report.Census.FlagOff)).To(gomega.Equal(report.Census.Flagged))
		total := 0
		for _, count := range report.Counts {
			total += count
		}
		gomega.Expect(total).To(gomega.Equal(len(report.Rows)))
	})
	ginkgo.It("does not count a working session whose flag is off", func() {
		w := one(pkg.VaultWaitPage{})
		w.pages["task:T"] = pkg.VaultWaitPage{Status: "in_progress", Flag: "false"}
		w.sessions = live("busy", time.Second)
		report := triage(w)
		gomega.Expect(report.Rows).To(gomega.BeEmpty())
		gomega.Expect(report.Census.FlagOff).To(gomega.HaveLen(1))
		gomega.Expect(report.Green).To(gomega.BeTrue())
	})
	ginkgo.DescribeTable("an unusable census exits non-zero and prints no report",
		func(raw string, err error) {
			w := &world{rawCensus: raw, censusErr: err}
			var out, errOut bytes.Buffer
			code := flaggedtriage.Run(context.Background(), []string{"--json"}, &out, &errOut, w.deps())
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.BeEmpty())
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("census"))
		},
		ginkgo.Entry("daemon down", "", errDown),
		ginkgo.Entry("not JSON", "<html>", nil),
		ginkgo.Entry("no rows", `{}`, nil),
		ginkgo.Entry("null rows", `{"rows":null}`, nil),
		ginkgo.Entry("row without flag_set_by", `{"rows":[{"vault":"v","kind":"task","name":"T"}]}`, nil),
		ginkgo.Entry("row without a name", `{"rows":[{"vault":"v","kind":"task","flag_set_by":""}]}`, nil),
		ginkgo.Entry("unknown kind", `{"rows":[{"vault":"v","kind":"x","name":"T","flag_set_by":""}]}`, nil),
	)
})

var _ = ginkgo.Describe("Run", func() {
	run := func(w *world, argv ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := flaggedtriage.Run(context.Background(), argv, &out, &errOut, w.deps())
		return code, out.String()
	}
	ginkgo.It("prints JSON with every verdict counted", func() {
		code, out := run(one(pkg.VaultWaitPage{Status: "hold"}), "--json")
		gomega.Expect(code).To(gomega.Equal(0))
		var report flaggedtriage.Report
		gomega.Expect(json.Unmarshal([]byte(out), &report)).To(gomega.Succeed())
		gomega.Expect(report.Green).To(gomega.BeTrue())
		gomega.Expect(report.Counts).To(gomega.HaveLen(len(flaggedtriage.Verdicts)))
	})
	ginkgo.It("prints a table and is not green with a row that should run", func() {
		code, out := run(one(pkg.VaultWaitPage{DeferDate: past}))
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.Split(out, "\n")[0]).To(gomega.HavePrefix("VERDICT"))
		gomega.Expect(out).To(gomega.ContainSubstring("defer_date is past"))
		gomega.Expect(out).To(gomega.ContainSubstring("green: false · GitHub calls: 0"))
	})
	ginkgo.It("refuses an unknown argument", func() {
		code, _ := run(&world{}, "--apply")
		gomega.Expect(code).To(gomega.Equal(2))
	})
})

var _ = ginkgo.DescribeTable("ParseReleaseTag",
	func(nodes, want string, fails bool) {
		raw := `{"data":{"repository":{"refs":{"nodes":[` + nodes + `]}}}}`
		tag, err := flaggedtriage.ParseReleaseTag(context.Background(), []byte(raw))
		gomega.Expect(err != nil).To(gomega.Equal(fails))
		gomega.Expect(tag).To(gomega.Equal(want))
	},
	ginkgo.Entry("behind the tag", `{"name":"v2.0.0","compare":{"status":"BEHIND"}}`, "v2.0.0", false),
	ginkgo.Entry("the tag itself", `{"name":"v2.0.0","compare":{"status":"IDENTICAL"}}`, "v2.0.0", false),
	ginkgo.Entry("ahead of every tag", `{"name":"v2.0.0","compare":{"status":"AHEAD"}}`, "", false),
	ginkgo.Entry("no tags", ``, "", true),
	ginkgo.Entry("only tags of other branches", `{"name":"v2.0.0","compare":{"status":"DIVERGED"}}`, "", true),
	ginkgo.Entry("ahead of one, diverged from another", `{"name":"v2.0.0","compare":{"status":"DIVERGED"}},{"name":"v1.0.0","compare":{"status":"AHEAD"}}`, "", false),
	ginkgo.Entry("a pre-release and a moving tag", `{"name":"v1.0.0-rc1","compare":{"status":"BEHIND"}},{"name":"nightly","compare":{"status":"BEHIND"}}`, "", true),
	ginkgo.Entry("a pre-release above a release", `{"name":"v1.1.0-rc1","compare":{"status":"BEHIND"}},{"name":"v1.0.0","compare":{"status":"AHEAD"}}`, "", false),
	ginkgo.Entry("commit not comparable", `{"name":"v2.0.0","compare":null}`, "", true),
	ginkgo.Entry("unknown status", `{"name":"v2.0.0","compare":{"status":"?"}}`, "", true),
)
