// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

var _ = ginkgo.Describe("FreshnessRefusal", func() {
	ginkgo.It("refuses a card that predates the park it would settle", func() {
		item := map[string]any{"created_at": "2026-12-17T08:00:00Z"}
		question := map[string]any{"requested_at": "2026-12-17T08:00:10Z"}
		gomega.Expect(gateanswercheck.FreshnessRefusal(item, question)).
			To(gomega.Equal("card predates the park it would settle — an answer for an earlier gate"))
	})
	ginkgo.It("accepts a card created within the skew of its park", func() {
		item := map[string]any{"created_at": "2026-12-17T08:00:00Z"}
		question := map[string]any{"requested_at": "2026-12-17T08:00:04Z"}
		gomega.Expect(gateanswercheck.FreshnessRefusal(item, question)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the card's bound park", func() {
	const self = "11111111-1111-4111-8111-111111111111"
	const producer = "22222222-2222-4222-8222-222222222222"
	base := func() gateanswercheck.DecideInput {
		return gateanswercheck.DecideInput{
			ItemID: "item-1", SelfID: self, Holds: map[string]bool{},
			Claims: map[string]string{}, Allowlist: []permissiontier.AllowlistEntry{},
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
			SpawnEdge: func(_, _ string) (bool, string) { return true, "spawned by this session" },
			MaxTier:   "operator",
		}
	}
	boundCard := func() map[string]any {
		return map[string]any{
			"state": "open", "answer_mechanism": "permission", "producer_id": producer,
			"payload": "Bash: git status", "created_at": "2026-12-28T11:25:15Z",
			"request_id": "req-bound",
		}
	}
	nextParkSession := func() []map[string]any {
		return []map[string]any{{
			"id": producer, "cwd": "/work",
			"question": map[string]any{
				"kind": "permission", "tool_name": "Bash", "request_id": "req-next",
				"requested_at": "2026-12-28T11:25:49Z",
				"input":        map[string]any{"command": "git diff"},
			},
		}}
	}
	boundPark := func() map[string]any {
		return map[string]any{
			"kind": "permission", "tool_name": "Bash", "request_id": "req-bound",
			"requested_at": "2026-12-28T11:25:14Z",
			"input":        map[string]any{"command": "git status"},
		}
	}
	ginkgo.It("judges the card against the park it is bound to, not the session's current park", func() {
		in := base()
		in.Item = boundCard()
		in.Sessions = nextParkSession()
		in.ParkByRequestID = func(gotProducer, requestID string) *gateanswercheck.BoundPark {
			gomega.Expect(gotProducer).To(gomega.Equal(producer))
			gomega.Expect(requestID).To(gomega.Equal("req-bound"))
			return &gateanswercheck.BoundPark{Question: boundPark()}
		}
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["tool"]).To(gomega.Equal("Bash"))
	})
	ginkgo.It("still refuses a stale card whose bound park is gone and the current park is newer", func() {
		in := base()
		in.Item = boundCard()
		in.Sessions = nextParkSession()
		in.ParkByRequestID = func(_, _ string) *gateanswercheck.BoundPark { return nil }
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.Equal("card predates the park it would settle — an answer for an earlier gate"))
	})
	ginkgo.It("skips a card whose bound park was already answered", func() {
		in := base()
		in.Item = boundCard()
		in.Sessions = nextParkSession()
		in.ParkByRequestID = func(_, _ string) *gateanswercheck.BoundPark {
			return &gateanswercheck.BoundPark{Question: boundPark(), Answered: true}
		}
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Skip))
		gomega.Expect(out["why"]).To(gomega.ContainSubstring("already answered"))
	})
})
