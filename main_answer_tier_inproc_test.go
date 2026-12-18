// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/answertier"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

func emptyTaskIndex(context.Context) fleetsessions.Index {
	return fleetsessions.Index{
		Titles: map[string][]string{},
		Meta:   map[string]fleetsessions.TaskMeta{},
	}
}

var _ = ginkgo.Describe("answerTierResolver", func() {
	ginkgo.It("maps the in-process verdict to pkg.AnswerTier", func() {
		adapter := answerTierResolver{deps: func() answertier.MainDeps {
			return answertier.MainDeps{
				Registry: func() (fleetboard.Registry, bool) {
					return fleetboard.Registry{
						"fleet-mgr": {Name: "Fleet Manager"},
					}, true
				},
				Inputs: answertier.Inputs{
					TaskIndex: emptyTaskIndex,
					Ledger:    func(context.Context) pkg.SpawnLedger { return nil },
				},
			}
		}}

		out, failure := adapter.Resolve(context.Background(), "w-nofile", "fleet-mgr")

		gomega.Expect(failure).To(gomega.BeEmpty())
		gomega.Expect(out.Allowed).To(gomega.BeTrue())
		gomega.Expect(out.Expected).To(gomega.Equal("fleet-mgr"))
		gomega.Expect(out.Tier).To(gomega.Equal(pkg.AnswerTierFleet))
		gomega.Expect(out.Answerer).To(gomega.Equal("fleet-mgr"))
		gomega.Expect(out.Reason).To(gomega.Equal(
			"the worker has no task file, so no goal or topic owns it"))
	})

	ginkgo.It("reports an expired probe context as a read failure", func() {
		adapter := answerTierResolver{deps: func() answertier.MainDeps {
			return answertier.MainDeps{
				Registry: func() (fleetboard.Registry, bool) {
					return fleetboard.Registry{
						"fleet-mgr": {Name: "Fleet Manager"},
					}, true
				},
				Inputs: answertier.Inputs{
					TaskIndex: emptyTaskIndex,
					Ledger:    func(context.Context) pkg.SpawnLedger { return nil },
				},
			}
		}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		out, failure := adapter.Resolve(ctx, "w-nofile", "fleet-mgr")

		gomega.Expect(out).To(gomega.Equal(pkg.AnswerTier{}))
		gomega.Expect(failure).To(gomega.ContainSubstring("could not run"))
	})

	ginkgo.It("reports an unreadable registry as a read failure", func() {
		adapter := answerTierResolver{deps: func() answertier.MainDeps {
			return answertier.MainDeps{
				Registry: func() (fleetboard.Registry, bool) {
					return nil, false
				},
				Inputs: answertier.Inputs{TaskIndex: emptyTaskIndex},
			}
		}}

		out, failure := adapter.Resolve(context.Background(), "w-nofile", "fleet-mgr")

		gomega.Expect(out).To(gomega.Equal(pkg.AnswerTier{}))
		gomega.Expect(failure).To(gomega.Equal("the session registry could not be read"))
	})
})
