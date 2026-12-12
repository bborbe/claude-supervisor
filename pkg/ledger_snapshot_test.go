// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// countingLedger records every full read so a test can prove a snapshot actually
// spared one, and serves a programmable result.
type countingLedger struct {
	rows  []LedgerRow
	err   error
	reads int
}

func (l *countingLedger) Rows(context.Context) ([]LedgerRow, error) {
	l.reads++
	if l.err != nil {
		return nil, l.err
	}
	return l.rows, nil
}

func (l *countingLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *countingLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

// countingIdentityLedger serves the narrow shape and records both read kinds, so
// a test can prove the census took the cheap one.
type countingIdentityLedger struct {
	countingLedger
	identities []LedgerIdentity
	identity   int
}

func (l *countingIdentityLedger) IdentityRows(context.Context) ([]LedgerIdentity, error) {
	l.identity++
	if l.err != nil {
		return nil, l.err
	}
	return l.identities, nil
}

var _ = ginkgo.Describe("ledgerSnapshot", func() {
	var (
		ctx   context.Context
		clock libtime.CurrentDateTime
		inner *countingLedger
		at    time.Time
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		clock = libtime.NewCurrentDateTime()
		at = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
		clock.SetNow(libtime.DateTime(at))
		inner = &countingLedger{rows: []LedgerRow{{SessionID: "a1"}, {SessionID: "b2"}}}
	})

	ginkgo.It("decodes once for every read inside the TTL", func() {
		// The point of the type: the board endpoint and the roster read the ledger
		// per request, so N reads inside one TTL window must produce ONE decode.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		for i := 0; i < 5; i++ {
			rows, err := snapshot.Rows(ctx)
			gomega.Expect(err).To(gomega.Succeed())
			gomega.Expect(rows).To(gomega.HaveLen(2))
		}
		ginkgo.GinkgoWriter.Printf("inner reads=%d\n", inner.reads)
		gomega.Expect(inner.reads).To(gomega.Equal(1))
	})

	ginkgo.It("decodes afresh once the TTL has passed", func() {
		// The TTL is the whole freshness contract: a caller that gets a stale row is
		// meant to get it for five seconds, never for the life of the process.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))

		clock.SetNow(libtime.DateTime(at.Add(DefaultLedgerSnapshotTTL - time.Millisecond)))
		_, err = snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1), "one millisecond short of the TTL is still fresh")

		clock.SetNow(libtime.DateTime(at.Add(DefaultLedgerSnapshotTTL)))
		_, err = snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(2), "the TTL boundary must decode again")
	})

	ginkgo.It("returns exactly the rows a direct read returns", func() {
		// A snapshot that returned a filtered or narrowed list would pass a TTL test
		// and still answer a caller with something the store never said.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		fromSnapshot, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		direct, err := inner.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(fromSnapshot).To(gomega.Equal(direct))
	})

	ginkgo.It("does not overwrite the snapshot when a read fails", func() {
		// A failed refresh must not turn a transient store failure into a caller's
		// empty fleet — the collapse the LedgerReader contract forbids.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		first, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())

		inner.err = errors.Errorf(ctx, "store down")
		clock.SetNow(libtime.DateTime(at.Add(DefaultLedgerSnapshotTTL + time.Second)))
		_, err = snapshot.Rows(ctx)
		gomega.Expect(err).NotTo(gomega.Succeed())

		inner.err = nil
		clock.SetNow(libtime.DateTime(at.Add(DefaultLedgerSnapshotTTL + 2*time.Second)))
		second, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(second).To(gomega.Equal(first))
	})

	ginkgo.It("forces a decode on Refresh whatever the snapshot's age", func() {
		// The flagged tick's double-open guard reads through Refresh: a spawn it
		// misses reopens a row that is already running.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))

		inner.rows = append(inner.rows, LedgerRow{SessionID: "c3"})
		rows, err := snapshot.Refresh(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(rows).To(gomega.HaveLen(3))
		gomega.Expect(inner.reads).To(gomega.Equal(2))
	})

	ginkgo.It("invalidates the snapshot when a patch lands", func() {
		// The writer is the process best placed to know the cached copy is wrong.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))

		gomega.Expect(snapshot.Patch(ctx, "a1", LedgerPatch{"status": nil})).To(gomega.Succeed())
		_, err = snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(2))
	})

	ginkgo.It("decodes every call when the TTL is disabled", func() {
		snapshot := NewLedgerSnapshot(inner, 0, clock)
		_, _ = snapshot.Rows(ctx)
		_, _ = snapshot.Rows(ctx)
		gomega.Expect(inner.reads).To(gomega.Equal(2))
	})
})

var _ = ginkgo.Describe("spawnCaps.readLedger", func() {
	var (
		ctx   context.Context
		clock libtime.CurrentDateTime
		at    time.Time
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		clock = libtime.NewCurrentDateTime()
		at = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
		clock.SetNow(libtime.DateTime(at))
	})

	ginkgo.It("reads a row written after the snapshot was taken", func() {
		// SC2's freshness test, in its two directions.
		//
		// RED: a spawn-cap census holding the SNAPSHOT cannot see a row written after
		// the snapshot was taken — that is the stale-negative that over-spawns.
		inner := &countingLedger{rows: []LedgerRow{{SessionID: "a1"}}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		inner.rows = append(inner.rows, LedgerRow{SessionID: "spawned-a-moment-ago"})

		staleCensus := liveCensus{}
		(&spawnCaps{ledger: snapshot}).readLedger(ctx, &staleCensus)
		gomega.Expect(staleCensus.ledgerOK).To(gomega.BeTrue())
		gomega.Expect(staleCensus.rows).To(gomega.HaveLen(1), "the snapshot must not see the new row")

		// GREEN: the same census holding the RAW reader sees it immediately.
		freshCensus := liveCensus{}
		(&spawnCaps{ledger: inner}).readLedger(ctx, &freshCensus)
		gomega.Expect(freshCensus.ledgerOK).To(gomega.BeTrue())
		gomega.Expect(freshCensus.rows).To(gomega.HaveLen(2), "the raw reader must see the new row")
	})

	ginkgo.It("prefers the narrow identity read when the reader serves it", func() {
		// The targeted decode is the allocation fix; a census that quietly fell back
		// to the full read would pass every behavioural test and save nothing.
		inner := &countingIdentityLedger{
			countingLedger: countingLedger{rows: []LedgerRow{{SessionID: "full"}}},
			identities:     []LedgerIdentity{{SessionID: "narrow"}},
		}
		cen := liveCensus{}
		(&spawnCaps{ledger: inner}).readLedger(ctx, &cen)

		gomega.Expect(cen.ledgerOK).To(gomega.BeTrue())
		gomega.Expect(inner.identity).To(gomega.Equal(1))
		gomega.Expect(inner.reads).To(gomega.Equal(0), "the full read must not be paid")
		gomega.Expect(cen.rows).To(gomega.HaveLen(1))
		gomega.Expect(cen.rows[0].SessionID).To(gomega.Equal("narrow"))
	})

	ginkgo.It("falls back to the full read for a reader without the narrow shape", func() {
		inner := &countingLedger{rows: []LedgerRow{{SessionID: "a1", Role: RoleManager}}}
		cen := liveCensus{}
		(&spawnCaps{ledger: inner}).readLedger(ctx, &cen)

		gomega.Expect(cen.ledgerOK).To(gomega.BeTrue())
		gomega.Expect(inner.reads).To(gomega.Equal(1))
		gomega.Expect(cen.rows).To(gomega.HaveLen(1))
		gomega.Expect(cen.rows[0].Role).To(gomega.Equal(RoleManager))
	})
})

var _ = ginkgo.Describe("spawn-cap census wiring", func() {
	var (
		ctx   context.Context
		clock libtime.CurrentDateTimeGetter
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		clock = libtime.NewCurrentDateTime()
	})

	ginkgo.It("takes the targeted decode through the production constructor", func() {
		// NewSpawnCaps is the exact call main.go makes for the fleet-wide caps, so
		// this pins the constructor rather than a hand-built struct: a census built
		// the production way must reach IdentityRows.
		inner := &countingIdentityLedger{
			countingLedger: countingLedger{rows: []LedgerRow{{SessionID: "full"}}},
			identities:     []LedgerIdentity{{SessionID: "narrow"}},
		}
		caps := NewSpawnCaps(inner, nil, nil, clock, "", nil)

		cen := liveCensus{}
		caps.(*spawnCaps).readLedger(ctx, &cen)

		gomega.Expect(cen.ledgerOK).To(gomega.BeTrue())
		gomega.Expect(inner.identity).To(gomega.Equal(1), "the census must take the targeted decode")
		gomega.Expect(inner.reads).To(gomega.Equal(0), "and must not also pay the full read")
		gomega.Expect(cen.rows[0].SessionID).To(gomega.Equal("narrow"))
	})

	ginkgo.It("cannot take the targeted decode from a snapshot", func() {
		// The type-level half of the wiring guarantee. A snapshot is a LedgerReader
		// but deliberately NOT a LedgerIdentityReader, so a census handed one would
		// silently fall back to a cached FULL read — the stale-negative that
		// authorises an over-spawn. Nothing should pass a snapshot to NewSpawnCaps;
		// this asserts the mistake cannot also buy the targeted decode.
		var inner LedgerReader = &countingLedger{}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)

		_, snapshotServesIdentity := snapshot.(LedgerIdentityReader)
		gomega.Expect(snapshotServesIdentity).To(gomega.BeFalse(),
			"a snapshot must not serve the census's targeted decode")

		var client LedgerReader = &ledgerClient{}
		_, clientServesIdentity := client.(LedgerIdentityReader)
		gomega.Expect(clientServesIdentity).To(gomega.BeTrue(),
			"the raw client is the only reader that serves it")
	})
})
