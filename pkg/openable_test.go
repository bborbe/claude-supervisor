// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("Openable", func() {
	// PR 1 shape test. The full F1–F5 fixture table lives in PR 2: F3 (expects
	// `open`) and F5 (expects reason `indeterminate`) encode the classifier-input
	// swap that PR 2 introduces, so they cannot pass on PR 1's branch. Here we pin
	// only what the current tick deterministically yields.
	ginkgo.It("reports the tick's decision per row", func() {
		now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		rows := []FlaggedRow{
			{Kind: "task", Vault: "private-personal", Name: "f1-never-opened", Branch: "create", Liveness: "none", Phase: "planning", FlagSetBy: "operator"},
			{Kind: "task", Vault: "private-personal", Name: "f2-fresh", Branch: "resume", Liveness: "LIVE", SessionID: "11111111-1111-1111-1111-111111111111", Phase: "execution", FlagSetBy: "operator"},
			{Kind: "task", Vault: "private-personal", Name: "f4-blocked", Branch: "create", Liveness: "none", BlockedBy: []string{"[[x]]"}, FlagSetBy: "operator"},
		}
		tick := newTick(staticSource{rows: rows}, nil, nil)
		tick.Now = fixedNow(now)

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(3))

		byName := map[string]OpenableEntry{}
		for _, entry := range got {
			byName[entry.Name] = entry
			gomega.Expect(entry.Decision).To(
				gomega.BeElementOf(OpenableDecisionOpen, OpenableDecisionHeld))
			if entry.Decision == OpenableDecisionHeld {
				gomega.Expect(entry.Reason).ToNot(gomega.BeEmpty())
			}
		}
		gomega.Expect(byName["f1-never-opened"].Decision).To(gomega.Equal(OpenableDecisionOpen))
		gomega.Expect(byName["f2-fresh"].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(byName["f2-fresh"].Reason).To(gomega.Equal(reasonNotAbsent))
		gomega.Expect(byName["f4-blocked"].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(byName["f4-blocked"].Reason).To(gomega.Equal(reasonBlocked))
	})

	ginkgo.It("an unreadable row is reported by name, the readable rows still return", func() {
		now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		rows := []FlaggedRow{
			{Kind: "task", Vault: "private-personal", Name: "readable", Branch: "create", Liveness: "none", Phase: "planning", FlagSetBy: "operator"},
			{Kind: "task", Vault: "private-personal", Name: "Broken", RowError: "vault-api answered 500 for tasks/Broken: vault-api unavailable"},
		}
		tick := newTick(staticSource{rows: rows}, nil, nil)
		tick.Now = fixedNow(now)

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(2))

		byName := map[string]OpenableEntry{}
		for _, entry := range got {
			byName[entry.Name] = entry
		}
		// The readable row is still classified — not lost to the bad page.
		gomega.Expect(byName["readable"].Decision).To(gomega.Equal(OpenableDecisionOpen))
		// The bad page is reported BY NAME as unreadable and held, not dropped.
		gomega.Expect(byName["Broken"].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(byName["Broken"].Reason).To(gomega.Equal(OpenReasonRowUnreadable))
	})

	ginkgo.It("an unreadable row from another family is tagged foreign, not row-unreadable", func() {
		now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		rows := []FlaggedRow{
			{Kind: "task", Vault: "private-personal", Name: "own-broken", RowError: "vault-api answered 500 for tasks/own-broken"},
			{Kind: "task", Vault: "seibert-brogrammers", Name: "foreign-broken", RowError: "vault-api answered 500 for tasks/foreign-broken"},
		}
		tick := newTick(staticSource{rows: rows}, nil, nil)
		tick.OwnVault = DaemonVault{Name: "private-personal"}
		tick.Now = fixedNow(now)

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(2))

		byName := map[string]OpenableEntry{}
		for _, entry := range got {
			byName[entry.Name] = entry
		}
		// Own-family unreadable page: held and named row-unreadable.
		gomega.Expect(byName["own-broken"].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(byName["own-broken"].Reason).To(gomega.Equal(OpenReasonRowUnreadable))
		// Another family's unreadable page: tagged foreign so the merged handler
		// drops it — it must NOT surface as row-unreadable in every family's read.
		gomega.Expect(byName["foreign-broken"].Reason).To(gomega.Equal(ReasonForeignVault))
		gomega.Expect(byName["foreign-broken"].Reason).NotTo(gomega.Equal(OpenReasonRowUnreadable))
	})
})

// countingOpenExecutor counts the rows the tick actually hands to OpenTick.
type countingOpenExecutor struct{ opened int }

func (c *countingOpenExecutor) OpenRequest(
	context.Context, []OpenRow, string,
) []OpenVerdict {
	return nil
}

func (c *countingOpenExecutor) OpenTick(_ context.Context, rows []OpenRow) []OpenVerdict {
	c.opened += len(rows)
	return nil
}

var _ = ginkgo.Describe("Openable negative probe", func() {
	// One full tick cycle: F1 must open (positive control), F2 and F4 must not.
	ginkgo.It("opens only F1, never F2 or F4", func() {
		now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
		rows := []FlaggedRow{
			{Kind: "task", Vault: "private-personal", Name: "f1", Branch: "create", Liveness: "none", Phase: "planning"},
			{Kind: "task", Vault: "private-personal", Name: "f2", Branch: "resume", Liveness: "LIVE", SessionID: "11111111-1111-1111-1111-111111111111", Phase: "execution"},
			{Kind: "task", Vault: "private-personal", Name: "f4", Branch: "create", Liveness: "none", BlockedBy: []string{"[[x]]"}},
		}
		opener := &countingOpenExecutor{}
		tick := newTick(staticSource{rows: rows}, nil, &recordingCaps{})
		tick.Open = opener
		tick.Now = fixedNow(now)

		tick.tickFromRows(context.Background(), rows)

		gomega.Expect(opener.opened).To(gomega.Equal(1))
	})
})

// recordingParkedHold records every Hold call, so a test can prove a read never
// takes the mutating path.
type recordingParkedHold struct {
	key    string
	writes int
}

func (h *recordingParkedHold) Hold(ctx context.Context, row FlaggedRow) (string, bool) {
	h.writes++
	return h.Evaluate(ctx, row)
}

func (h *recordingParkedHold) Evaluate(_ context.Context, row FlaggedRow) (string, bool) {
	if row.Key() == h.key {
		return "parked-until", true
	}
	return "", false
}

func (h *recordingParkedHold) Opened(context.Context, FlaggedRow) {}

var _ = ginkgo.Describe("Openable gate parity", func() {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

	ginkgo.It("holds the row past the per-cycle row budget with reasonRowBudget", func() {
		rows := make([]FlaggedRow, maxRowsPerTick+1)
		for i := range rows {
			rows[i] = FlaggedRow{
				Kind: "task", Vault: "private-personal", Name: fmt.Sprintf("r%d", i),
				Branch: "create", Liveness: "none",
			}
		}
		tick := newTick(staticSource{rows: rows}, nil, &recordingCaps{})
		tick.Now = fixedNow(now)

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(maxRowsPerTick + 1))
		opens, held := 0, 0
		for _, e := range got {
			if e.Decision == OpenableDecisionOpen {
				opens++
			} else {
				held++
				gomega.Expect(e.Reason).ToNot(gomega.BeEmpty())
			}
		}
		gomega.Expect(opens).To(gomega.Equal(maxRowsPerTick))
		gomega.Expect(held).To(gomega.Equal(1))
	})

	ginkgo.It("reports a parked row held and never calls Hold on a read", func() {
		row := FlaggedRow{
			Kind: "task", Vault: "private-personal", Name: "p", Branch: "create", Liveness: "none",
		}
		parked := &recordingParkedHold{key: row.Key()}
		tick := newTick(staticSource{rows: []FlaggedRow{row}}, nil, &recordingCaps{})
		tick.Parked = parked
		tick.Now = fixedNow(now)

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(got[0].Reason).To(gomega.Equal("parked-until"))
		gomega.Expect(parked.writes).To(gomega.Equal(0))
	})
})

// publishingSource answers a fixed row set and counts its reads, so a spec can
// assert the route served the published set instead of reading the source.
type publishingSource struct {
	mutex sync.Mutex
	rows  []FlaggedRow
	calls int
}

func (s *publishingSource) Rows(context.Context) ([]FlaggedRow, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.calls++
	return s.rows, nil
}

func (s *publishingSource) count() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.calls
}

// The route must serve the tick's own result: no vault read per request, and a
// change the next tick sees must reach the route without one. This is the
// freshness half of SC1 — a cache that is fast but never refreshes would show a
// deferred row as deferred forever.
var _ = ginkgo.Describe("openable route: serves the tick's published set", func() {
	ginkgo.It("reflects a change published by a later tick without reading the source", func() {
		now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		row := FlaggedRow{
			Kind: "task", Vault: "private-personal", Name: "probe-row",
			Branch: "create", Liveness: "none", Phase: "planning", FlagSetBy: "operator",
			RunningSet: true, Running: false, Deferred: true,
		}
		source := &publishingSource{rows: []FlaggedRow{row}}
		tick := newTick(source, nil, nil)
		tick.Now = fixedNow(now)
		tick.publishOpenableRows(source.rows, now)

		held, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(held).To(gomega.HaveLen(1))
		gomega.Expect(held[0].Decision).To(gomega.Equal(OpenableDecisionHeld))
		// `deferred`, not `stopped`: `decision` no longer produces `reasonStopped`
		// (v0.484.2 removed that rung — a Stop is re-marked by `ensureRunning`
		// rather than held). A future `defer_date` is the hold this path still
		// yields, and it is the one whose disappearance the route must reflect.
		gomega.Expect(held[0].Reason).To(gomega.Equal("deferred"))
		gomega.Expect(source.count()).To(gomega.Equal(0),
			"a published set must be served without reading the source")

		// The defer date passes and the operator resumes; the next tick publishes it.
		resumed := row
		resumed.Deferred = false
		resumed.Running = true
		tick.publishOpenableRows([]FlaggedRow{resumed}, now.Add(time.Minute))

		open, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(open).To(gomega.HaveLen(1))
		gomega.Expect(open[0].Decision).To(gomega.Equal(OpenableDecisionOpen))
		gomega.Expect(open[0].Reason).To(gomega.BeEmpty())
		gomega.Expect(source.count()).To(gomega.Equal(0),
			"the resumed verdict must arrive from the published set, not a re-read")
	})
})

// The rows were only half the cost: Openable() also ran the ledger read and the
// liveness probes per request, which kept the endpoint at 0.5–10 s (measured
// 2026-12-14 on v0.485.5). The verdict set itself is cached, so a board poll
// between ticks costs no I/O.
var _ = ginkgo.Describe("openable route: caches the computed verdict", func() {
	ginkgo.It("serves a second request from the cache without recomputing", func() {
		now := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
		row := FlaggedRow{
			Kind: "task", Vault: "private-personal", Name: "probe-row",
			Branch: "create", Liveness: "none", Phase: "planning", FlagSetBy: "operator",
			RunningSet: true, Running: false, Deferred: true,
		}
		source := &publishingSource{rows: []FlaggedRow{row}}
		ledger := &countingLedger{}
		tick := newTick(source, nil, nil)
		tick.SnapshotLedger = ledger
		tick.Now = fixedNow(now)
		tick.publishOpenableRows(source.rows, now)

		first, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first).To(gomega.HaveLen(1))

		afterFirst := ledger.reads
		second, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(second).To(gomega.HaveLen(1))
		gomega.Expect(ledger.reads).To(gomega.Equal(afterFirst),
			"a second request inside the tick must serve the cached verdict, not re-read the ledger")
	})
})

// The route answers from the verdicts the tick already reached, so a board poll
// runs no gate. That shortcut must obey the same serve bound as every other
// cache: a tick that stopped publishing must not pin the answer forever.
var _ = ginkgo.Describe("openable route: serves the tick's own verdicts", func() {
	ginkgo.It("answers from the published gates, and falls back once they age out", func() {
		now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		row := FlaggedRow{
			Kind: "task", Vault: "private-personal", Name: "probe-row",
			Branch: "create", Liveness: "none", Phase: "planning", FlagSetBy: "operator",
			RunningSet: true, Running: false, Deferred: true,
		}
		source := &publishingSource{rows: []FlaggedRow{row}}
		tick := newTick(source, nil, nil)
		tick.Now = fixedNow(now)
		tick.publishOpenableRows(source.rows, now)
		tick.publishOpenableGates(map[string]openableGate{
			row.Key(): {Reason: "deferred", Action: rowSkipped},
		})

		got, err := tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0].Decision).To(gomega.Equal(OpenableDecisionHeld))
		gomega.Expect(got[0].Reason).To(gomega.Equal("deferred"))
		gomega.Expect(source.count()).To(gomega.Equal(0),
			"a published verdict must answer the request without a source read")

		// Past the bound the shortcut is refused and the full pass runs.
		tick.Now = fixedNow(now.Add(tick.openableServeBound() + time.Minute))
		_, err = tick.Openable(context.Background())
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(source.count()).To(gomega.BeNumerically(">", 0),
			"an aged-out verdict set must fall back to the full pass")
	})
})
