// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topicstart_test

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/topicstart"
)

type fakeReader struct {
	rows  []pkg.VaultAPIRow
	pages map[string]pkg.VaultAPIPage
}

func (f fakeReader) ListVaultFields(
	_ context.Context, _, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows, nil
}

func (f fakeReader) Page(
	_ context.Context, kind, id, _ string,
) (pkg.VaultAPIPage, error) {
	return f.pages[kind+"/"+id], nil
}

const topicBody = `# Success Criteria

- [x] SC1 — a met criterion
- [ ] SC2 — an open criterion

# Completion Gate

- [ ] G1 — every criterion met
- [ ] G2 — every goal completed

# Scope

## Goals

- [[Goal Open]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `) — closes G2
- [[Goal Closed Item]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `) — closes SC1
- [[Goal No Closes]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `)
- [[Goal Todo]] — ` + "`phase`" + ` ` + "`todo`" + ` — closes G1
- [[Goal Parked]] — ` + "`in_progress`" + ` (phase ` + "`planning`" + `) — closes G1
- [[Goal Live]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `) — closes G2
- [[Goal Terminal]] — ` + "`completed`" + ` (phase ` + "`done`" + `) — closes G2

### Lever A — more goals

- [[Goal Planning]] — ` + "`in_progress`" + ` (phase ` + "`planning`" + `) — closes G1
- [[Goal Multi]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `) — closes SC1, G2
- [[Goal Second]] — ` + "`in_progress`" + ` (phase ` + "`execution`" + `) — closes G2

## Related

- [[Goal Outside]]
`

type fakePages map[string]topicstart.Page

func (f fakePages) Page(
	_ context.Context, kind, title string,
) (topicstart.Page, bool, error) {
	page, ok := f[kind+"/"+title]
	return page, ok, nil
}

func pages() fakePages {
	return fakePages{
		"topic/Topic":           {Body: topicBody},
		"goal/Goal Open":        {Status: "in_progress", Phase: "execution"},
		"goal/Goal Closed Item": {Status: "in_progress", Phase: "execution"},
		"goal/Goal No Closes":   {Status: "in_progress", Phase: "execution"},
		"goal/Goal Todo":        {Status: "in_progress", Phase: "todo"},
		"goal/Goal Parked": {
			Status: "in_progress", Phase: "planning", DeferDate: "2099-01-01",
		},
		"goal/Goal Live":     {Status: "in_progress", Phase: "execution"},
		"goal/Goal Terminal": {Status: "completed", Phase: "done"},
		"goal/Goal Planning": {Status: "in_progress", Phase: "planning"},
		"goal/Goal Multi":    {Status: "in_progress", Phase: "execution"},
		"goal/Goal Second":   {Status: "in_progress", Phase: "execution"},
		"goal/Goal Outside":  {Status: "in_progress", Phase: "execution"},
	}
}

func intPtr(value int) *int { return &value }

func capacity(topicLive, topicSoft, fleetLive int) topicstart.Capacity {
	return topicstart.Capacity{
		TopicLive: intPtr(topicLive), TopicSoft: intPtr(topicSoft),
		FleetLive: intPtr(fleetLive),
	}
}

func decide(
	topicLive, topicSoft, fleetLive, fleetSoft int,
	candidates ...topicstart.Candidate,
) topicstart.Decision {
	return topicstart.Decider{
		Pages:     pages(),
		FleetSoft: fleetSoft,
		Now:       func() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) },
	}.Decide(context.Background(), topicstart.Request{
		Topic: "Topic", Capacity: capacity(topicLive, topicSoft, fleetLive),
		Candidates: candidates,
	})
}

func refusal(decision topicstart.Decision, name string) topicstart.Reason {
	for _, refused := range decision.Refused {
		if refused.Name == name {
			return refused.Reason
		}
	}
	return ""
}

var _ = ginkgo.Describe("topic-start decide", func() {
	ginkgo.It("starts a goal manager for an approved goal that closes an open item", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Open"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Start[0].Name).To(gomega.Equal("Goal Open"))
		gomega.Expect(decision.Start[0].Item).To(gomega.Equal("G2"))
		gomega.Expect(decision.Refused).To(gomega.BeEmpty())
	})

	ginkgo.It("starts a planning goal as well as an execution goal", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Planning"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Start[0].Item).To(gomega.Equal("G1"))
	})

	ginkgo.It("starts a goal whose open closing item is not first in a comma-separated list", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Multi"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Start[0].Name).To(gomega.Equal("Goal Multi"))
		gomega.Expect(decision.Start[0].Item).To(gomega.Equal("G2"))
	})

	ginkgo.It("refuses a goal named twice in one request", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Open"},
			topicstart.Candidate{Name: "Goal Open"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Refused).To(gomega.HaveLen(1))
		gomega.Expect(decision.Refused[0].Reason).
			To(gomega.Equal(topicstart.ReasonDuplicateCandidate))
	})

	ginkgo.It("refuses a goal of another topic", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Outside"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Outside")).
			To(gomega.Equal(topicstart.ReasonOtherTopic))
	})

	ginkgo.It("refuses a goal that closes no open item", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal No Closes"},
			topicstart.Candidate{Name: "Goal Closed Item"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal No Closes")).
			To(gomega.Equal(topicstart.ReasonNoOpenItem))
		gomega.Expect(refusal(decision, "Goal Closed Item")).
			To(gomega.Equal(topicstart.ReasonNoOpenItem))
	})

	ginkgo.It("refuses an unapproved goal", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Todo"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Todo")).
			To(gomega.Equal(topicstart.ReasonNotApproved))
	})

	ginkgo.It("refuses a parked goal", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Parked"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Parked")).
			To(gomega.Equal(topicstart.ReasonParked))
	})

	ginkgo.It("refuses a goal that already has a live manager", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Live", LiveManager: true})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Live")).
			To(gomega.Equal(topicstart.ReasonLiveManager))
	})

	ginkgo.It("refuses a terminal goal", func() {
		decision := decide(0, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Terminal"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Terminal")).
			To(gomega.Equal(topicstart.ReasonTerminal))
	})

	ginkgo.It("refuses a candidate whose goal page cannot be read", func() {
		// A goal the topic declares but vault-api has no page for.
		fake := pages()
		fake["topic/Topic"] = topicstart.Page{Body: strings.Replace(
			topicBody, "## Related", "- [[Goal Missing]] — closes G1\n\n## Related", 1)}
		missing := topicstart.Decider{
			Pages: fake,
			Now:   func() time.Time { return time.Now() },
		}.Decide(context.Background(), topicstart.Request{
			Topic:    "Topic",
			Capacity: capacity(0, 3, 0),
			Candidates: []topicstart.Candidate{
				{Name: "Goal Missing"},
			},
		})
		gomega.Expect(missing.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(missing, "Goal Missing")).
			To(gomega.Equal(topicstart.ReasonUnreadable))
	})

	ginkgo.It("holds the per-topic limit of 3 goal managers", func() {
		decision := decide(2, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Open"},
			topicstart.Candidate{Name: "Goal Planning"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Start[0].Name).To(gomega.Equal("Goal Open"))
		gomega.Expect(refusal(decision, "Goal Planning")).
			To(gomega.Equal(topicstart.ReasonTopicCap))
	})

	ginkgo.It("never raises the per-topic limit above 3 for a caller-supplied topic_soft", func() {
		decision := decide(0, 10, 0, 10,
			topicstart.Candidate{Name: "Goal Open"},
			topicstart.Candidate{Name: "Goal Planning"},
			topicstart.Candidate{Name: "Goal Multi"},
			topicstart.Candidate{Name: "Goal Second"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(3))
		gomega.Expect(refusal(decision, "Goal Second")).
			To(gomega.Equal(topicstart.ReasonTopicCap))
	})

	ginkgo.It("reads a lowercase closing-item label in a box", func() {
		fake := pages()
		fake["topic/Topic"] = topicstart.Page{Body: "# Success Criteria\n\n- [ ] sc2 — open\n\n# Scope\n\n## Goals\n\n- [[Goal Lower]] — closes SC2\n"}
		fake["goal/Goal Lower"] = topicstart.Page{Status: "in_progress", Phase: "execution"}
		decision := topicstart.Decider{
			Pages:     fake,
			FleetSoft: 10,
			Now:       func() time.Time { return time.Now() },
		}.Decide(context.Background(), topicstart.Request{
			Topic:      "Topic",
			Capacity:   capacity(0, 3, 0),
			Candidates: []topicstart.Candidate{{Name: "Goal Lower"}},
		})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(decision.Start[0].Item).To(gomega.Equal("SC2"))
	})

	ginkgo.It("refuses every start at the per-topic limit", func() {
		decision := decide(3, 3, 0, 10,
			topicstart.Candidate{Name: "Goal Open"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Open")).
			To(gomega.Equal(topicstart.ReasonTopicCap))
	})

	ginkgo.It("refuses a start past the fleet manager ceiling", func() {
		decision := decide(0, 3, 10, 10,
			topicstart.Candidate{Name: "Goal Open"})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Open")).
			To(gomega.Equal(topicstart.ReasonManagerCap))
	})

	ginkgo.It("counts each start against the fleet ceiling", func() {
		decision := decide(0, 3, 9, 10,
			topicstart.Candidate{Name: "Goal Open"},
			topicstart.Candidate{Name: "Goal Planning"})
		gomega.Expect(decision.Start).To(gomega.HaveLen(1))
		gomega.Expect(refusal(decision, "Goal Planning")).
			To(gomega.Equal(topicstart.ReasonManagerCap))
	})

	ginkgo.It("refuses every candidate when the topic page cannot be read", func() {
		decision := topicstart.Decider{
			Pages: fakePages{},
			Now:   func() time.Time { return time.Now() },
		}.Decide(context.Background(), topicstart.Request{
			Topic:      "Topic",
			Capacity:   capacity(0, 3, 0),
			Candidates: []topicstart.Candidate{{Name: "Goal Open"}},
		})
		gomega.Expect(decision.Start).To(gomega.BeEmpty())
		gomega.Expect(refusal(decision, "Goal Open")).
			To(gomega.Equal(topicstart.ReasonUnreadable))
	})
})

var _ = ginkgo.Describe("topic-start decide CLI", func() {
	ginkgo.It("refuses a malformed request with exit 2 and nothing on stdout", func() {
		var out, errOut bytes.Buffer
		code := topicstart.Run(
			context.Background(), []string{"decide", "--vault", "v", "--topic", "Topic"},
			nil, time.Now, strings.NewReader(`{"cap":{}}`), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a negative cap count", func() {
		var out, errOut bytes.Buffer
		code := topicstart.Run(
			context.Background(), []string{"decide", "--vault", "v", "--topic", "Topic"},
			nil, time.Now,
			strings.NewReader(`{"cap":{"topic_live":-1,"topic_soft":3,"fleet_live":0},"candidates":[]}`),
			&out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("prints the decision for a well-formed request", func() {
		var out, errOut bytes.Buffer
		reader := fakeReader{
			rows: []pkg.VaultAPIRow{
				{ID: "t1", Title: "Topic", Status: "in_progress", Phase: "execution"},
				{ID: "g1", Title: "Goal Open", Status: "in_progress", Phase: "execution"},
			},
			pages: map[string]pkg.VaultAPIPage{
				"topic/t1": {Body: topicBody},
			},
		}
		code := topicstart.Run(
			context.Background(), []string{"decide", "--vault", "v", "--topic", "Topic"},
			reader, time.Now,
			strings.NewReader(`{"cap":{"topic_live":0,"topic_soft":3,"fleet_live":0},"candidates":[{"name":"Goal Open"}]}`),
			&out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(`"name": "Goal Open"`))
	})
})
