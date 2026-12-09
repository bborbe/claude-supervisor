// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// keeperFake records what the decision did, so a branch can be asserted without a
// live fleet, a live board or a real pid.
type keeperFake struct {
	verdictWord   string
	verdictDetail string
	standDown     string
	standDownOK   bool
	sessionID     string
	hasSession    bool
	live          string

	cards       []keeperCard
	raiseOnceID string
	notifyID    string

	actedOnAnswer    []string
	actedOnFresh     []string
	lapse            *FleetKeeperLapse
	clearCalls       int
	endEpisodeCalls  int
	saveLapseCalls   int
	saveLapseFails   bool
	clearFails       bool
	endEpisodesFails bool
	logLines         []string
}

type keeperCard struct {
	key     string
	payload string
	options []string
}

func (f *keeperFake) effects() FleetKeeperEffects {
	return FleetKeeperEffects{
		Verdict: func(context.Context) (string, string) {
			return f.verdictWord, f.verdictDetail
		},
		StandDown: func(context.Context) (string, bool) {
			return f.standDown, f.standDownOK
		},
		FleetSession: func(context.Context) (string, bool) {
			return f.sessionID, f.hasSession
		},
		Liveness: func(context.Context, string) string { return f.live },
		RaiseOnce: func(_ context.Context, condition, payload, _ string, options []string) string {
			f.cards = append(f.cards, keeperCard{key: condition, payload: payload, options: options})
			return f.raiseOnceID
		},
		Notify: func(_ context.Context, key, payload, _ string, options []string) string {
			f.cards = append(f.cards, keeperCard{key: key, payload: payload, options: options})
			return f.notifyID
		},
		ActOnAnswer: func(_ context.Context, sessionID, condition, itemID string) {
			f.actedOnAnswer = append(f.actedOnAnswer, sessionID+"|"+condition+"|"+itemID)
		},
		ActOnFreshAnswer: func(_ context.Context, sessionID string, _ *FleetKeeperLapse) {
			f.actedOnFresh = append(f.actedOnFresh, sessionID)
		},
		LoadLapse: func(context.Context) (*FleetKeeperLapse, bool) {
			if f.lapse == nil {
				return nil, false
			}
			return f.lapse, true
		},
		SaveLapse: func(_ context.Context, lapse *FleetKeeperLapse) bool {
			f.saveLapseCalls++
			if f.saveLapseFails {
				return false
			}
			f.lapse = lapse
			return true
		},
		ClearLapse: func(context.Context) bool {
			f.clearCalls++
			if f.clearFails {
				return false
			}
			f.lapse = nil
			return true
		},
		EndEpisodes: func(context.Context) bool {
			f.endEpisodeCalls++
			return !f.endEpisodesFails
		},
		Logf: func(_ context.Context, line string) { f.logLines = append(f.logLines, line) },
	}
}

var _ = ginkgo.Describe("fleet keeper", func() {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	nowEpoch := float64(now.UnixNano()) / 1e9

	ginkgo.It("reads a healthy round as ok and clears the episode record", func() {
		f := &keeperFake{verdictWord: "ok", verdictDetail: "round 4 min old"}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("ok"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(0))
		gomega.Expect(run.Sentence).To(gomega.Equal("round 4 min old"))
		gomega.Expect(f.clearCalls).To(gomega.Equal(1))
		gomega.Expect(f.endEpisodeCalls).To(gomega.Equal(1))
	})

	ginkgo.It("names the lapse that recovered", func() {
		f := &keeperFake{verdictWord: "ok", lapse: &FleetKeeperLapse{Since: nowEpoch - 3600}}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("ok"))
		gomega.Expect(run.Sentence).To(gomega.ContainSubstring("; the lapse since "))
		gomega.Expect(run.Sentence).To(gomega.ContainSubstring(" recovered"))
	})

	ginkgo.It("reports an unreadable ledger as cannot-tell, never as healthy", func() {
		f := &keeperFake{verdictWord: "unknown", verdictDetail: "ledger unreadable"}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("cannot-tell"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(1))
		gomega.Expect(f.cards).To(gomega.HaveLen(1))
		gomega.Expect(f.cards[0].key).To(gomega.Equal("unknown"))
	})

	ginkgo.It("leaves a deliberate stand-down alone", func() {
		f := &keeperFake{verdictWord: "stale", standDown: "STOPPED", standDownOK: true}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("stopped"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(0))
		gomega.Expect(f.cards).To(gomega.BeEmpty(), "a deliberate stop is not a lapse")
		gomega.Expect(f.clearCalls).To(gomega.Equal(1))
	})

	ginkgo.It("holds a stale round inside the threshold as pending", func() {
		f := &keeperFake{
			verdictWord: "stale", standDown: "running", standDownOK: true,
			sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true, live: "LIVE",
			lapse: &FleetKeeperLapse{Since: nowEpoch - 600},
		}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("pending"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(0))
		gomega.Expect(f.cards).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a lapse past the threshold with the fresh option", func() {
		f := &keeperFake{
			verdictWord: "stale", standDown: "running", standDownOK: true,
			sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true, live: "LIVE",
			lapse: &FleetKeeperLapse{Since: nowEpoch - 3000}, notifyID: "item-1",
		}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("reported"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(1))
		gomega.Expect(f.cards).To(gomega.HaveLen(1))
		gomega.Expect(f.cards[0].options).To(gomega.Equal([]string{
			FleetKeeperFreshOption, FleetKeeperAcknowledgeOption,
		}), "a live manager gets the restart-fresh option")
		gomega.Expect(f.lapse.Reported).To(gomega.Equal("item-1"),
			"the reported marker is what stops a same-day re-post")
	})

	ginkgo.It("offers no fresh option to a manager that is not live", func() {
		f := &keeperFake{
			verdictWord: "stale", standDown: "running", standDownOK: true,
			sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true, live: "UNKNOWN",
			lapse: &FleetKeeperLapse{Since: nowEpoch - 3000}, notifyID: "item-2",
		}
		RunFleetKeeper(ctx, now, f.effects())
		var lapseCard keeperCard
		for _, card := range f.cards {
			if strings.HasPrefix(card.key, "fleet-keeper-lapse-") {
				lapseCard = card
			}
		}
		gomega.Expect(lapseCard.options).To(gomega.Equal([]string{FleetKeeperAcknowledgeOption}))
	})

	ginkgo.It("does NOT report a lapse whose card failed to post", func() {
		// ⚠️ Reporting `reported` here is what made a six-hour lapse silent: the verdict
		// said "reported" while no card existed.
		f := &keeperFake{
			verdictWord: "stale", standDown: "running", standDownOK: true,
			sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true, live: "LIVE",
			lapse: &FleetKeeperLapse{Since: nowEpoch - 3000}, notifyID: "",
		}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("cannot-tell"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(1))
		gomega.Expect(run.Sentence).To(gomega.ContainSubstring("lapse NOT reported"))
		gomega.Expect(f.lapse.Reported).To(gomega.BeEmpty(),
			"the lapse stays unmarked so the next tick retries")
	})

	ginkgo.It("re-posts nothing for a lapse already reported this episode-day", func() {
		f := &keeperFake{
			verdictWord: "stale", standDown: "running", standDownOK: true,
			sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true, live: "LIVE",
			lapse: &FleetKeeperLapse{Since: nowEpoch - 3000, Reported: "item-1", ReportedDay: 0},
		}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("reported"))
		gomega.Expect(f.cards).To(gomega.BeEmpty())
	})

	ginkgo.Describe("a dead fleet manager", func() {
		newAbsent := func() *keeperFake {
			return &keeperFake{
				verdictWord: "stale", standDown: "running", standDownOK: true,
				sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true,
				live: "ABSENT", raiseOnceID: "item-dead",
			}
		}

		ginkgo.It("cards it once and offers the resume", func() {
			f := newAbsent()
			run := RunFleetKeeper(ctx, now, f.effects())
			gomega.Expect(run.Word).To(gomega.Equal("dead"))
			gomega.Expect(run.ExitCode).To(gomega.Equal(1))
			gomega.Expect(f.cards).To(gomega.HaveLen(1))
			gomega.Expect(f.cards[0].options).To(gomega.Equal([]string{
				FleetKeeperResumeOption, FleetKeeperAcknowledgeOption,
			}))
			gomega.Expect(f.actedOnAnswer).To(gomega.HaveLen(1),
				"the answer gate runs only on the card's answer")
		})

		ginkgo.It("suppresses a death the keeper itself caused, keyed on the session", func() {
			f := newAbsent()
			f.lapse = &FleetKeeperLapse{
				FreshConsumed: "item-fresh",
				FreshSid:      f.sessionID,
				FreshFirstTry: nowEpoch - 30,
			}
			run := RunFleetKeeper(ctx, now, f.effects())
			gomega.Expect(run.Word).To(gomega.Equal("pending"))
			gomega.Expect(f.cards).To(gomega.BeEmpty())
		})

		ginkgo.It("still cards the REPLACEMENT's death inside the window", func() {
			// ⚠️ The guard is session-keyed: once the replacement registers, the newest
			// id is the new session, and its death is exactly what the keeper reports.
			f := newAbsent()
			f.lapse = &FleetKeeperLapse{
				FreshConsumed: "item-fresh",
				FreshSid:      "99999999-8888-4777-8666-555555555555",
				FreshFirstTry: nowEpoch - 30,
			}
			run := RunFleetKeeper(ctx, now, f.effects())
			gomega.Expect(run.Word).To(gomega.Equal("dead"))
		})

		ginkgo.It("cards once the suppression window has passed", func() {
			f := newAbsent()
			f.lapse = &FleetKeeperLapse{
				FreshConsumed: "item-fresh",
				FreshSid:      f.sessionID,
				FreshFirstTry: nowEpoch - FleetKeeperResumeDeferMax.Seconds() - 1,
			}
			run := RunFleetKeeper(ctx, now, f.effects())
			gomega.Expect(run.Word).To(gomega.Equal("dead"))
		})
	})

	ginkgo.Describe("an unreadable stand-down", func() {
		ginkgo.It("says so ON the card, because the card carries an action", func() {
			f := &keeperFake{
				verdictWord: "stale", standDownOK: false,
				sessionID: "11111111-2222-4333-8444-555555555555", hasSession: true,
				live: "ABSENT", raiseOnceID: "item-dead",
			}
			RunFleetKeeper(ctx, now, f.effects())
			gomega.Expect(f.cards[0].payload).To(gomega.ContainSubstring(
				"could not read whether the fleet was stood down on purpose"))
		})
	})

	ginkgo.It("reports a state record it cannot clear", func() {
		f := &keeperFake{
			verdictWord: "ok", clearFails: true, notifyID: "item-unclearable",
		}
		run := RunFleetKeeper(ctx, now, f.effects())
		gomega.Expect(run.Word).To(gomega.Equal("cannot-tell"))
		gomega.Expect(run.ExitCode).To(gomega.Equal(1))
		gomega.Expect(f.cards).To(gomega.HaveLen(1))
		gomega.Expect(f.cards[0].key).To(gomega.HavePrefix("fleet-keeper-state-unclearable-"))
	})
})
