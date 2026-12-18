// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("ManagerFirstVerdict", func() {
	asked := func(v float64) *float64 { return &v }

	ginkgo.DescribeTable("decision table",
		func(in attentionaskpost.ManagerFirstVerdictInput, wantAccept bool, wantReason string) {
			accept, reason := attentionaskpost.ManagerFirstVerdict(in)
			gomega.Expect(accept).To(gomega.Equal(wantAccept))
			gomega.Expect(reason).To(gomega.Equal(wantReason))
		},
		ginkgo.Entry("not a worker", attentionaskpost.ManagerFirstVerdictInput{IsWorker: false}, true, "not-a-worker"),
		ginkgo.Entry("operator only", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, OperatorOnly: true}, true, "operator-only-by-form"),
		ginkgo.Entry("declined", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Declined: true}, true, "manager-declined"),
		ginkgo.Entry("fleet unowned", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "fleet", FleetState: "UNARMED"}, true, "no-manager-live"),
		ginkgo.Entry("unknown tier", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: ""}, false, "manager-unknown"),
		ginkgo.Entry("fleet liveness unknown", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "fleet", FleetState: ""}, false, "manager-liveness-unknown"),
		ginkgo.Entry("manager answered", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "goal", AskedAt: asked(100), Answered: true}, false, "manager-answered"),
		ginkgo.Entry("silent one round", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "goal", AskedAt: asked(100), Now: 1000, RoundSeconds: 900}, true, "manager-silent-one-round"),
		ginkgo.Entry("asked not yet a round", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "goal", AskedAt: asked(100), Now: 200, RoundSeconds: 900}, false, "manager-asked-not-yet-a-round"),
		ginkgo.Entry("live manager not asked", attentionaskpost.ManagerFirstVerdictInput{IsWorker: true, Tier: "goal"}, false, "manager-live:goal"),
	)
})
