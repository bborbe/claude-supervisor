// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"sync"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

var _ = ginkgo.Describe("newEventWakeJob", func() {
	ginkgo.It("wires every guard and shares the due-park lock with the keepalive", func() {
		guard := &sync.Mutex{}
		job := newEventWakeJob(eventWakeParams{
			deps: &parkevent.Deps{Store: &parkevent.Store{Dir: ginkgo.GinkgoT().TempDir()}},
			act:  func(context.Context, string, pkg.LapsedManagerDecision) error { return nil },
			hold: func(context.Context, string) (pkg.HoldState, error) { return pkg.HoldNotHeld, nil },
			now:  libtime.NewCurrentDateTime(), guard: guard,
			clearChurn: clearResumeChurn(nil),
		})
		gomega.Expect(job.Runner).NotTo(gomega.BeNil())
		gomega.Expect(job.VaultName).NotTo(gomega.BeNil())
		gomega.Expect(job.Hold).NotTo(gomega.BeNil())
		gomega.Expect(job.ClearChurn).NotTo(gomega.BeNil())
		gomega.Expect(job.RefreshRows).NotTo(gomega.BeNil())
		gomega.Expect(job.Due.Guard).To(gomega.BeIdenticalTo(guard))
		gomega.Expect(job.Due.Index).NotTo(gomega.BeNil())
		gomega.Expect(job.Due.Release).NotTo(gomega.BeNil())
		gomega.Expect(job.Due.Repark).NotTo(gomega.BeNil())
	})
})
