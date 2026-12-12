// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// listerLedger is a LedgerReader that answers fixed rows or a fixed error.
type listerLedger struct {
	rows []pkg.LedgerRow
	err  error
}

func (l listerLedger) Rows(context.Context) ([]pkg.LedgerRow, error) {
	if l.err != nil {
		return nil, l.err
	}
	return l.rows, nil
}

// Post and Patch are unused by the lister; they exist to satisfy LedgerReader.
func (l listerLedger) Post(context.Context, string, pkg.LedgerRow) error { return nil }

func (l listerLedger) Patch(context.Context, string, pkg.LedgerPatch) error { return nil }

var _ = ginkgo.Describe("the live worker lister adapter", func() {
	verdicts := func(context.Context) ([]pkg.LivenessVerdict, error) {
		return []pkg.LivenessVerdict{
			{SessionID: "w1", Liveness: pkg.LivenessLive},
			{SessionID: "w2", Liveness: pkg.LivenessLive},
		}, nil
	}

	ginkgo.It("returns the live workers of the manager", func() {
		ledger := listerLedger{rows: []pkg.LedgerRow{
			{SessionID: "w1", SpawnerSessionID: "mgr"},
			{SessionID: "w2", SpawnerSessionID: "other"},
		}}
		lister := pkg.NewLiveWorkerLister(ledger, verdicts)

		workers, known := lister.LiveWorkers(context.Background(), "mgr")
		gomega.Expect(known).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.Equal([]string{"w1"}))
	})

	// An unreadable ledger is "could not count", never "none live": the caller
	// must not stand a manager down on a read it could not take.
	ginkgo.It("reports unknown when the ledger cannot be read", func() {
		lister := pkg.NewLiveWorkerLister(
			listerLedger{err: stderrors.New("down")}, verdicts)

		_, known := lister.LiveWorkers(context.Background(), "mgr")
		gomega.Expect(known).To(gomega.BeFalse())
	})

	ginkgo.It("reports unknown when the liveness source fails", func() {
		lister := pkg.NewLiveWorkerLister(
			listerLedger{rows: []pkg.LedgerRow{}},
			func(context.Context) ([]pkg.LivenessVerdict, error) {
				return nil, stderrors.New("down")
			})

		_, known := lister.LiveWorkers(context.Background(), "mgr")
		gomega.Expect(known).To(gomega.BeFalse())
	})
})
