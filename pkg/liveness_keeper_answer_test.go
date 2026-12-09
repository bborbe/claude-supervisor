// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// answerFake records the order of the gate's effects, because the ORDER is the
// guard: the consumed marker must land before the resume runs.
type answerFake struct {
	option    string
	answered  float64
	known     bool
	corroboOK bool
	why       string
	retryable bool

	events      []string
	episodes    map[string]map[string]any
	saveFails   bool
	resumeDone  bool
	resumeCalls int
	freshCalls  int
	notices     []string
	logs        []string
}

func (f *answerFake) effects() FleetKeeperAnswerEffects {
	return FleetKeeperAnswerEffects{
		AnswerOf: func(context.Context, string) (string, float64, bool) {
			return f.option, f.answered, f.known
		},
		Corroborate: func(context.Context, string, float64) (bool, string, bool) {
			return f.corroboOK, f.why, f.retryable
		},
		LoadEpisodes: func(context.Context) map[string]map[string]any {
			if f.episodes == nil {
				f.episodes = map[string]map[string]any{}
			}
			return f.episodes
		},
		SaveEpisodes: func(_ context.Context, episodes map[string]map[string]any) bool {
			f.events = append(f.events, "save")
			if f.saveFails {
				return false
			}
			f.episodes = episodes
			return true
		},
		ResumeAbsent: func(context.Context, string) (bool, string) {
			f.events = append(f.events, "resume")
			f.resumeCalls++
			return f.resumeDone, "resumed"
		},
		RestartFresh: func(context.Context, string) (bool, string) {
			f.events = append(f.events, "fresh")
			f.freshCalls++
			return f.resumeDone, "restarted"
		},
		Notify: func(_ context.Context, key, _ string, _ []string) string {
			f.notices = append(f.notices, key)
			return "notice-item"
		},
		Logf: func(_ context.Context, line string) { f.logs = append(f.logs, line) },
	}
}

var _ = ginkgo.Describe("fleet keeper answer gate", func() {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	nowEpoch := float64(now.UnixNano()) / 1e9
	const sid = "11111111-2222-4333-8444-555555555555"
	const condition = "absent-11111111"
	const item = "item-dead"

	ginkgo.It("resumes once on a corroborated death, and writes the marker FIRST", func() {
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true, corroboOK: true,
			resumeDone: true, episodes: map[string]map[string]any{},
		}
		ran := ActOnAnswer(ctx, now, sid, condition, item, f.effects())
		gomega.Expect(ran).To(gomega.BeTrue())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(1))
		// ⚠️ The order IS the guard: a tick that dies mid-resume must not resume twice.
		gomega.Expect(f.events).To(gomega.Equal([]string{"save", "resume"}))
		gomega.Expect(f.episodes[condition]["consumed_item"]).To(gomega.Equal(item))
	})

	ginkgo.It("never resumes twice from the same answer", func() {
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true, corroboOK: true, resumeDone: true,
			episodes: map[string]map[string]any{condition: {"consumed_item": item}},
		}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
	})

	ginkgo.It("resumes nothing on acknowledge", func() {
		// `acknowledge` is not a resolution.
		f := &answerFake{
			option: FleetKeeperAcknowledgeOption, known: true, corroboOK: true,
			episodes: map[string]map[string]any{},
		}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
		gomega.Expect(f.events).To(gomega.BeEmpty())
	})

	ginkgo.It("holds a transient miss inside the window and tells the operator once", func() {
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true,
			corroboOK: false, why: "transcript too fresh", retryable: true,
			episodes: map[string]map[string]any{},
		}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
		gomega.Expect(f.notices).To(gomega.Equal([]string{"fleet-keeper-resume-held-" + item}))
		gomega.Expect(f.episodes[condition]["consumed_item"]).To(gomega.BeNil(),
			"a held answer is not consumed")

		// A second tick inside the window posts nothing new.
		f.notices = nil
		ActOnAnswer(ctx, now.Add(time.Minute), sid, condition, item, f.effects())
		gomega.Expect(f.notices).To(gomega.BeEmpty(), "the held notice is posted once")
	})

	ginkgo.It("drops a transient miss that outlasts the window, UNRUN", func() {
		// An answer that could fire hours later, when the reads happen to agree, would be
		// the timer the operator's answer-gating forbids.
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true,
			corroboOK: false, why: "transcript too fresh", retryable: true,
			episodes: map[string]map[string]any{},
		}
		// ⚠️ Two ticks, not one: `seen` is stamped on FIRST sight, so a single late call
		// starts its own window and would correctly hold. The window only passes across
		// ticks, which is the real shape.
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		late := now.Add(FleetKeeperResumeDeferMax + time.Minute)
		gomega.Expect(ActOnAnswer(ctx, late, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
		gomega.Expect(f.episodes[condition]["consumed_item"]).To(gomega.Equal(item))
		gomega.Expect(f.notices).To(gomega.ContainElement("fleet-keeper-resume-dropped-" + item))
	})

	ginkgo.It("consumes a FINAL miss unrun", func() {
		// A registry entry that carries the id means the session is ALIVE — final, not
		// retryable, so the answer is spent rather than retried.
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true,
			corroboOK: false, why: "registry entry still carries the session", retryable: false,
			episodes: map[string]map[string]any{},
		}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
		gomega.Expect(f.episodes[condition]["consumed_item"]).To(gomega.Equal(item))
	})

	ginkgo.It("REFUSES the resume when the marker cannot be persisted", func() {
		// An unpersisted marker means a tick dying mid-resume would resume again.
		f := &answerFake{
			option: FleetKeeperResumeOption, known: true, corroboOK: true,
			saveFails: true, episodes: map[string]map[string]any{},
		}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.resumeCalls).To(gomega.Equal(0))
	})

	ginkgo.It("does nothing for an unanswered card", func() {
		f := &answerFake{known: false, episodes: map[string]map[string]any{}}
		gomega.Expect(ActOnAnswer(ctx, now, sid, condition, item, f.effects())).To(gomega.BeFalse())
		gomega.Expect(f.events).To(gomega.BeEmpty())
	})

	ginkgo.Describe("restart fresh", func() {
		newLapse := func() *FleetKeeperLapse {
			return &FleetKeeperLapse{Since: nowEpoch - 3000, Reported: item, ReportedDay: 0}
		}

		ginkgo.It("restarts a LIVE manager on the fresh answer", func() {
			f := &answerFake{option: FleetKeeperFreshOption, known: true, resumeDone: true}
			ran := ActOnFreshAnswer(ctx, now, sid, newLapse(), "LIVE", f.effects())
			gomega.Expect(ran).To(gomega.BeTrue())
			gomega.Expect(f.freshCalls).To(gomega.Equal(1))
		})

		ginkgo.It("never restarts a manager that is not LIVE", func() {
			// The card offered the option only because it was live; an answer arriving after
			// it died is not a licence to kill.
			f := &answerFake{option: FleetKeeperFreshOption, known: true, resumeDone: true}
			ran := ActOnFreshAnswer(ctx, now, sid, newLapse(), "UNKNOWN", f.effects())
			gomega.Expect(ran).To(gomega.BeFalse())
			gomega.Expect(f.freshCalls).To(gomega.Equal(0))
		})

		ginkgo.It("restarts nothing on acknowledge", func() {
			f := &answerFake{option: FleetKeeperAcknowledgeOption, known: true}
			gomega.Expect(ActOnFreshAnswer(ctx, now, sid, newLapse(), "LIVE", f.effects())).
				To(gomega.BeFalse())
			gomega.Expect(f.freshCalls).To(gomega.Equal(0))
		})

		ginkgo.It("retries a busy refusal inside the bound without spending the answer", func() {
			f := &answerFake{option: FleetKeeperFreshOption, known: true, resumeDone: false}
			lapse := newLapse()
			gomega.Expect(ActOnFreshAnswer(ctx, now, sid, lapse, "LIVE", f.effects())).
				To(gomega.BeFalse())
			gomega.Expect(lapse.FreshConsumed).To(gomega.BeEmpty(),
				"a retryable refusal does not spend the answer")
		})

		ginkgo.It("never restarts from an answer already spent", func() {
			f := &answerFake{option: FleetKeeperFreshOption, known: true, resumeDone: true}
			lapse := newLapse()
			lapse.FreshConsumed = item
			gomega.Expect(ActOnFreshAnswer(ctx, now, sid, lapse, "LIVE", f.effects())).
				To(gomega.BeFalse())
			gomega.Expect(f.freshCalls).To(gomega.Equal(0))
		})
	})
})
