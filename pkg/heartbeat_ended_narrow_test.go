// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// narrowLedger implements LedgerReader and LedgerAdoptReader and counts which
// read the heartbeat poster used.
type narrowLedger struct {
	rows       []LedgerRow
	adoptRows  []LedgerAdoptRow
	rowsCalls  int
	adoptCalls int
}

func (l *narrowLedger) Rows(context.Context) ([]LedgerRow, error) {
	l.rowsCalls++
	return l.rows, nil
}

func (l *narrowLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *narrowLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

func (l *narrowLedger) AdoptRows(context.Context) ([]LedgerAdoptRow, error) {
	l.adoptCalls++
	return l.adoptRows, nil
}

var _ = ginkgo.Describe("heartbeat endedSessions narrow read", func() {
	ginkgo.It("reads the narrow ledger rows instead of decoding the whole row", func() {
		ledger := &narrowLedger{adoptRows: []LedgerAdoptRow{
			{SessionID: "ended-headless", Status: "done", Mode: SpawnModeHeadless},
			{SessionID: "live-headless", Status: "running", Mode: SpawnModeHeadless},
			{SessionID: "ended-tab", Status: "done", Mode: SpawnModeInteractive},
		}}
		poster := &heartbeatPoster{ledger: ledger}

		ended := poster.endedSessions(context.Background())

		gomega.Expect(ended).To(gomega.Equal(map[string]bool{"ended-headless": true}))
		gomega.Expect(ledger.adoptCalls).To(gomega.Equal(1))
		gomega.Expect(ledger.rowsCalls).To(gomega.Equal(0))
	})

	ginkgo.It("falls back to the full rows for a ledger without the narrow read", func() {
		ledger := &fakeLedger{rows: []LedgerRow{
			{SessionID: "ended-headless", Status: "error", Mode: SpawnModeHeadless},
		}}
		poster := &heartbeatPoster{ledger: ledger}

		ended := poster.endedSessions(context.Background())

		gomega.Expect(ended).To(gomega.Equal(map[string]bool{"ended-headless": true}))
		gomega.Expect(ledger.calls).To(gomega.Equal(1))
	})
})
