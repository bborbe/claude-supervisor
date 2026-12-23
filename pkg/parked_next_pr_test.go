// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// nextPRCloser is the closer a headless worker ended on at 2026-12-22 21:31. It
// names its wait on `⏰ Next:` with backticked pull requests and no `⏰ Ends:`, so
// the row was resumed three times with nothing to do and then held as
// `resume-churn`.
const nextPRCloser = "Both PRs remain OPEN, CI green, `MERGEABLE`, awaiting bot review.\n\n" +
	"🟡 WAITING · nothing running locally (watcher retry backoff for both PRs) · nothing needed\n" +
	"👤 You: nothing\n" +
	"⏰ Next: bot review posted on `bborbe/agent-sentry-issue-analyzer#175` or `bborbe/nuke#1981` " +
	"(watcher `github-pr-watcher-0`, retry attempt 1/3)"

// fakePRRunner answers `gh pr view <n> --repo <owner/repo>` from a map keyed by
// owner/repo#n and records which pull requests were asked for.
type fakePRRunner struct {
	decisions map[string]string
	states    map[string]string
	err       error
	failing   map[string]bool
	asked     []string
}

func (f *fakePRRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	key := args[4] + "#" + args[2]
	f.asked = append(f.asked, key)
	if f.err != nil {
		return nil, f.err
	}
	if f.failing[key] {
		return nil, errors.New("could not resolve to a PullRequest")
	}
	state := f.states[key]
	if state == "" {
		state = "OPEN"
	}
	return []byte(`{"headRefOid":"abc","reviewDecision":"` + f.decisions[key] +
		`","state":"` + state + `"}`), nil
}

var _ = ginkgo.Describe("a pull request wait named on a Next line", func() {
	const (
		firstPR  = "bborbe/agent-sentry-issue-analyzer#175"
		secondPR = "bborbe/nuke#1981"
	)
	var (
		ctx         context.Context
		t0          time.Time
		sessionsDir string
		parkedDir   string
		clock       libtime.CurrentDateTime
		row         FlaggedRow
		runner      *fakePRRunner
		gate        ParkedHold
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		t0 = time.Date(2026, 12, 22, 20, 31, 28, 0, time.UTC)
		sessionsDir = ginkgo.GinkgoT().TempDir()
		parkedDir = ginkgo.GinkgoT().TempDir()
		writeSessionCloser(sessionsDir, parkedGateSessionID, nextPRCloser)
		// An execution row with an open box: `held-no-park` yields for it, so only
		// the pull request park can hold it.
		row = FlaggedRow{
			Kind:         "task",
			Vault:        "private-personal",
			Name:         "ABC-123",
			SessionID:    parkedGateSessionID,
			Phase:        "execution",
			Met:          "4/16",
			ProgressHash: "progress-1",
		}
		clock = libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(t0))
		runner = &fakePRRunner{decisions: map[string]string{}, states: map[string]string{}}
		gate = NewParkedGate(sessionsDir, parkedDir, nil, runner, clock)
	})

	holdAt := func(age time.Duration) (string, bool) {
		clock.SetNow(libtime.DateTime(t0.Add(age)))
		return gate.Hold(ctx, row)
	}

	ginkgo.It("parks on every pull request the line names", func() {
		reason, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(string(ParkedOnPR)))
		gomega.Expect(runner.asked).To(gomega.Equal([]string{firstPR, secondPR}))

		_, held = holdAt(10 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
	})

	ginkgo.It("reads as a wait, not as a broken row", func() {
		onOperator, ok := ClassifyStatedWait(nextPRCloser)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(onOperator).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("releases when either pull request changes",
		func(closer string, changed string) {
			writeSessionCloser(sessionsDir, parkedGateSessionID, closer)
			_, held := holdAt(0)
			gomega.Expect(held).To(gomega.BeTrue())

			runner.decisions[changed] = "APPROVED"
			_, held = gate.Evaluate(ctx, row)
			gomega.Expect(held).To(gomega.BeFalse())
			_, held = holdAt(2 * time.Minute)
			gomega.Expect(held).To(gomega.BeFalse())
		},
		ginkgo.Entry("Next, first", nextPRCloser, firstPR),
		ginkgo.Entry("Next, second", nextPRCloser, secondPR),
		ginkgo.Entry("Ends, first", "⏰ Ends: "+firstPR+" or "+secondPR+" reviewed", firstPR),
		ginkgo.Entry("Ends, second", "⏰ Ends: "+firstPR+" or "+secondPR+" reviewed", secondPR),
	)

	ginkgo.It("holds an Ends wait while an incidental second pull request is already merged", func() {
		writeSessionCloser(sessionsDir, parkedGateSessionID,
			"⏰ Ends: "+firstPR+" merges (follows "+secondPR+")")
		runner.states[secondPR] = "MERGED"
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
	})

	ginkgo.It("releases after one hour unchanged, then holds the repeated closer afresh", func() {
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(59 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeTrue())

		_, held = holdAt(60 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
		_, held = gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeFalse())

		// The resumed worker found nothing and repeated the identical closer.
		gate.Opened(ctx, row)
		_, held = holdAt(62 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(64 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(122 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("releases an unreadable pull request after one hour", func() {
		runner.err = errors.New("HTTP 404")
		reason, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.HavePrefix(string(ParkedOnPR) + ": "))
		_, held = holdAt(59 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(60 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
		_, held = gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("does not read a recovered probe as movement", func() {
		runner.err = errors.New("HTTP 502")
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.err = nil
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.decisions[firstPR] = "APPROVED"
		_, held = holdAt(4 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("counts the hour from the first failed probe", func() {
		runner.err = errors.New("HTTP 502")
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.err = nil
		_, held = holdAt(30 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(60 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("holds while the first pull request was merged before the park", func() {
		runner.states[firstPR] = "MERGED"
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.decisions[secondPR] = "APPROVED"
		_, held = holdAt(4 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("releases once when a pull request merges, then waits for the other", func() {
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.states[firstPR] = "MERGED"
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
		gate.Opened(ctx, row)
		_, held = holdAt(4 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.decisions[secondPR] = "APPROVED"
		_, held = holdAt(6 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("still sees the first review when a further reference cannot be read", func() {
		writeSessionCloser(sessionsDir, parkedGateSessionID,
			"⏰ Ends: "+firstPR+" merges (fixes "+secondPR+")")
		runner.failing = map[string]bool{secondPR: true}
		reason, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(string(ParkedOnPR)))
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.decisions[firstPR] = "APPROVED"
		_, held = holdAt(4 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("does not read a flapping further reference as movement, nor miss its change", func() {
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.failing = map[string]bool{secondPR: true}
		_, held = holdAt(2 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.failing = nil
		_, held = holdAt(4 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.failing = map[string]bool{secondPR: true}
		_, held = holdAt(6 * time.Minute)
		gomega.Expect(held).To(gomega.BeTrue())
		runner.failing = nil
		runner.decisions[secondPR] = "APPROVED"
		_, held = gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeFalse())
		_, held = holdAt(8 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("bounds an Ends wait that only a decorated reference names", func() {
		writeSessionCloser(sessionsDir, parkedGateSessionID,
			"⏰ Ends: bot review on the sentry PR ("+firstPR+")")
		runner.decisions[firstPR] = "APPROVED"
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(60 * time.Minute)
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.DescribeTable("a decorated reference does not override",
		func(text string, want ParkedClass) {
			declaration, _ := ClassifyParked("⏰ Ends: " + text)
			gomega.Expect(declaration.Class).To(gomega.Equal(want))
		},
		ginkgo.Entry("a clock", "2026-12-23T09:00 re-check (after `"+firstPR+"`)", ParkedUntil),
		ginkgo.Entry("a host", "sun:22 answers (see `"+firstPR+"`)", ParkedOnHost),
	)

	ginkgo.It("lets a bare reference lead a decorated one", func() {
		declaration, _ := ClassifyParked("⏰ Ends: (`" + secondPR + "`) then " + firstPR + " merges")
		gomega.Expect(declaration.PR.Number).To(gomega.Equal(175))
		gomega.Expect(declaration.OtherPRs).To(gomega.HaveLen(1))
		gomega.Expect(declaration.Bounded).To(gomega.BeFalse())
	})

	ginkgo.It("keeps an Ends pull request wait past one hour", func() {
		writeSessionCloser(sessionsDir, parkedGateSessionID, "⏰ Ends: "+firstPR+" merges")
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		_, held = holdAt(3 * time.Hour)
		gomega.Expect(held).To(gomega.BeTrue())
	})

	ginkgo.DescribeTable("does not park",
		func(closer string) {
			_, parked := ClassifyParked(closer)
			gomega.Expect(parked).To(gomega.BeFalse())
		},
		ginkgo.Entry("a worker about to act on the pull request",
			"🟢 ACTIVE · 1 running\n👤 You: nothing\n⏰ Next: I merge "+firstPR),
		ginkgo.Entry("a ready closer after an earlier waiting line",
			"🟡 WAITING · earlier\n\n🔵 READY · nothing running\n⏰ Next: review of "+firstPR),
		ginkgo.Entry("no state line", "⏰ Next: review of "+firstPR),
		ginkgo.Entry("a wait on the operator",
			"🟡 WAITING · nothing running\n👤 You: approve: merge\n⏰ Next: merge of "+firstPR),
		ginkgo.Entry("a line that names no pull request",
			"🟡 WAITING · 1 running\n👤 You: nothing\n⏰ Next: PR #175 reviewed"),
		ginkgo.Entry("a line that also waits on a card",
			"🟡 WAITING · 1 running\n👤 You: nothing\n⏰ Next: card answered, then "+firstPR),
		ginkgo.Entry("a line that also waits on cards",
			"🟡 WAITING · 1 running\n👤 You: nothing\n⏰ Next: cards answered, then "+firstPR),
	)

	ginkgo.DescribeTable("reads a decorated reference",
		func(token string) {
			declaration, parked := ClassifyParked("⏰ Ends: " + token + " is reviewed")
			gomega.Expect(parked).To(gomega.BeTrue())
			gomega.Expect(declaration.Class).To(gomega.Equal(ParkedOnPR))
			gomega.Expect(declaration.PR).To(
				gomega.Equal(PullRequestRef{Owner: "bborbe", Repo: "nuke", Number: 1981}),
			)
		},
		ginkgo.Entry("backticks", "`bborbe/nuke#1981`"),
		ginkgo.Entry("parentheses", "(bborbe/nuke#1981)"),
		ginkgo.Entry("square brackets", "[bborbe/nuke#1981]"),
		ginkgo.Entry("full stop", "bborbe/nuke#1981."),
		ginkgo.Entry("comma", "bborbe/nuke#1981,"),
		ginkgo.Entry("semicolon", "bborbe/nuke#1981;"),
		ginkgo.Entry("colon", "bborbe/nuke#1981:"),
		ginkgo.Entry("bold", "**bborbe/nuke#1981**"),
		ginkgo.Entry("backticks and comma", "`bborbe/nuke#1981`,"),
	)

	ginkgo.DescribeTable("still rejects a reference that could become a flag",
		func(token string) {
			declaration, _ := ClassifyParked("⏰ Ends: " + token)
			gomega.Expect(declaration.Class).To(gomega.Equal(ParkedUntil))
			gomega.Expect(declaration.PR).To(gomega.Equal(PullRequestRef{}))
		},
		ginkgo.Entry("bare", "-owner/repo#1"),
		ginkgo.Entry("in backticks", "`-owner/repo#1`"),
		ginkgo.Entry("in parentheses", "(-owner/repo#1)"),
		ginkgo.Entry("zero number", "`owner/repo#0`"),
	)

	ginkgo.It("probes a repeated reference once", func() {
		writeSessionCloser(sessionsDir, parkedGateSessionID,
			"⏰ Ends: "+firstPR+" reviewed, or `"+firstPR+"` merged")
		_, held := holdAt(0)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(runner.asked).To(gomega.Equal([]string{firstPR}))
	})

	ginkgo.It("names both pull requests on the openable endpoint", func() {
		tick := &FlaggedTick{Parked: gate}
		waiting := tick.parkedWaitingOn(ctx, row, string(ParkedOnPR))
		gomega.Expect(waiting.PRURL).To(
			gomega.Equal("https://github.com/" + strings.Replace(firstPR, "#", "/pull/", 1)),
		)
		gomega.Expect(waiting.Summary).To(gomega.ContainSubstring(firstPR))
		gomega.Expect(waiting.Summary).To(gomega.ContainSubstring(secondPR))
	})

	ginkgo.It("records no baseline on the read path", func() {
		_, held := gate.Evaluate(ctx, row)
		gomega.Expect(held).To(gomega.BeTrue())
		entries, err := os.ReadDir(filepath.Clean(parkedDir))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(entries).To(gomega.BeEmpty())
	})
})
