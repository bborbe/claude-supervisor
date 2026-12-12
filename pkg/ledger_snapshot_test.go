// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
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

// jsonString renders a patch value the way LedgerPatch carries it — a raw JSON
// document, not a Go string.
func jsonString(value string) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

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

	ginkgo.It("applies a patch to the cached row without re-decoding", func() {
		// The heartbeat poster patches every live session on its own cadence. When
		// each patch dropped the snapshot, the TTL never survived and every read in
		// between re-decoded the whole array — 1285 MB of one 150 s window on
		// v0.465.0. Merging keeps the patched row fresh at no decode cost.
		inner.rows = []LedgerRow{{SessionID: "a1", Status: "running"}, {SessionID: "b2"}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))

		gomega.Expect(snapshot.Patch(ctx, "a1", LedgerPatch{"status": jsonString("done")})).
			To(gomega.Succeed())
		rows, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))
		gomega.Expect(rows).To(gomega.HaveLen(2))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("a1"))
		gomega.Expect(rows[0].Status).To(gomega.Equal("done"))
		gomega.Expect(rows[1].SessionID).To(gomega.Equal("b2"))
	})

	ginkgo.It("clears a field a null patch value names", func() {
		// NewTurnStartedLedgerPatch writes ended_at:null to mean "this turn has no
		// verdict yet". Decoding the merge into the OLD row would treat null as a
		// no-op and leave the stale instant standing.
		ended := "2026-12-11T11:00:00Z"
		inner.rows = []LedgerRow{{SessionID: "a1", Status: "done", EndedAt: &ended}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())

		gomega.Expect(snapshot.Patch(ctx, "a1", NewTurnStartedLedgerPatch())).To(gomega.Succeed())
		rows, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(rows[0].Status).To(gomega.Equal("running"))
		gomega.Expect(rows[0].EndedAt).To(gomega.BeNil())
	})

	ginkgo.It("does not mutate the slice it already handed a caller", func() {
		// The cache hands out its own slice. Merging into it in place would be a
		// data race against a caller still ranging over the previous result.
		inner.rows = []LedgerRow{{SessionID: "a1", Status: "running"}, {SessionID: "b2"}}
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		before, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())

		gomega.Expect(snapshot.Patch(ctx, "a1", LedgerPatch{"status": jsonString("done")})).
			To(gomega.Succeed())
		gomega.Expect(before[0].Status).To(gomega.Equal("running"))
	})

	ginkgo.It("leaves the snapshot alone for a session it is not holding", func() {
		// Patch cannot create a row, so a session absent from the snapshot changes
		// nothing a reader can see and costs no decode.
		snapshot := NewLedgerSnapshot(inner, DefaultLedgerSnapshotTTL, clock)
		_, err := snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))

		gomega.Expect(snapshot.Patch(ctx, "not-in-the-snapshot", LedgerPatch{"status": nil})).
			To(gomega.Succeed())
		_, err = snapshot.Rows(ctx)
		gomega.Expect(err).To(gomega.Succeed())
		gomega.Expect(inner.reads).To(gomega.Equal(1))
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
