// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// liveWorkersLedger serves fixed ledger rows or a read error.
type liveWorkersLedger struct {
	LedgerReader
	rows []LedgerRow
	err  error
}

func (l *liveWorkersLedger) Rows(context.Context) ([]LedgerRow, error) {
	return l.rows, l.err
}

var _ = ginkgo.Describe("LiveSpawnedWorkers", func() {
	verdicts := []LivenessVerdict{
		{SessionID: "w-live-b", Liveness: LivenessLive},
		{SessionID: "w-live-a", Liveness: LivenessLive},
		{SessionID: "w-dead", Liveness: LivenessNotLive},
		{SessionID: "other-live", Liveness: LivenessLive},
		{SessionID: "mgr", Liveness: LivenessLive},
	}
	rows := []LedgerRow{
		{SessionID: "w-live-b", SpawnerSessionID: "mgr"},
		{SessionID: "w-live-a", SpawnerSessionID: "mgr"},
		{SessionID: "w-live-a", SpawnerSessionID: "mgr"},
		{SessionID: "w-dead", SpawnerSessionID: "mgr"},
		{SessionID: "other-live", SpawnerSessionID: "someone-else"},
		{SessionID: "mgr", SpawnerSessionID: "mgr"},
	}

	ginkgo.It("returns the manager's live workers, sorted and de-duplicated", func() {
		gomega.Expect(LiveSpawnedWorkers("mgr", rows, verdicts)).To(
			gomega.Equal([]string{"w-live-a", "w-live-b"}))
	})

	ginkgo.It("returns none for a session that spawned nothing live", func() {
		gomega.Expect(LiveSpawnedWorkers("nobody", rows, verdicts)).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses to answer on an unreadable ledger", func() {
		read := NewLiveSpawnedWorkers(&liveWorkersLedger{err: stderrors.New("down")},
			func(context.Context) ([]LivenessVerdict, error) { return verdicts, nil })
		_, err := read(context.Background(), "mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses to answer on an unreadable liveness read", func() {
		read := NewLiveSpawnedWorkers(&liveWorkersLedger{rows: rows},
			func(context.Context) ([]LivenessVerdict, error) { return nil, stderrors.New("down") })
		_, err := read(context.Background(), "mgr")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("joins the ledger with the verdicts", func() {
		read := NewLiveSpawnedWorkers(&liveWorkersLedger{rows: rows},
			func(context.Context) ([]LivenessVerdict, error) { return verdicts, nil })
		workers, err := read(context.Background(), "mgr")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(workers).To(gomega.Equal([]string{"w-live-a", "w-live-b"}))
	})
})
