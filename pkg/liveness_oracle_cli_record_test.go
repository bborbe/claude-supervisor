// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// The cli-session regression: an interactive `cli` manager tab that the
// heartbeat poster skips and the holder scan cannot see must read LIVE from its
// session record. The heartbeat poster skips a tab the tab record writer owns,
// and a fresh-started tab carries no session id on its command line, so the
// session record is the only liveness channel it has.
var _ = ginkgo.Describe("the cli-session session-record liveness", func() {
	sid := "e8f9cb17-84c0-4592-b1b9-18ee3603083d"

	ginkgo.It("reads LIVE from a fresh record when the heartbeat store holds no row and no holder holds it", func() {
		got := OracleVerdict(OracleInput{
			SessionID:  sid,
			Readable:   true,
			Rows:       nil,
			RowMissing: true,
			Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
				sid: {Alive: liveFlag(true)},
			}},
			Holder:          OracleHolderNone,
			HolderDetail:    "no live process holds it",
			Records:         []OracleRecord{{SessionID: sid, Live: true, Activity: "idle"}},
			RecordsReadable: true,
		})
		gomega.Expect(got.State).To(gomega.Equal(LivenessLive))
		gomega.Expect(got.Source).To(gomega.Equal(LivenessSourceSessionRecord))
	})

	ginkgo.It("reads LIVE from a fresh record when the heartbeat row is stale", func() {
		// The Fleet Manager case: the heartbeat endpoint still serves an expired
		// `live: false` row while the session record is fresh.
		got := OracleVerdict(OracleInput{
			SessionID: sid,
			Readable:  true,
			Rows:      []OracleRow{{SessionID: sid, Live: liveFlag(false)}},
			Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
				sid: {Alive: liveFlag(true)},
			}},
			Records:         []OracleRecord{{SessionID: sid, Live: true, Activity: "busy"}},
			RecordsReadable: true,
		})
		gomega.Expect(got.State).To(gomega.Equal(LivenessLive))
		gomega.Expect(got.Source).To(gomega.Equal(LivenessSourceSessionRecord))
	})

	ginkgo.It("does not read LIVE from an exited record", func() {
		got := OracleVerdict(OracleInput{
			SessionID:  sid,
			Readable:   true,
			RowMissing: true,
			Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
				sid: {Alive: liveFlag(true)},
			}},
			Records:         []OracleRecord{{SessionID: sid, Live: true, Activity: "exited"}},
			RecordsReadable: true,
		})
		gomega.Expect(got.State).ToNot(gomega.Equal(LivenessLive))
	})

	ginkgo.It("does not read LIVE from a stale record", func() {
		got := OracleVerdict(OracleInput{
			SessionID:  sid,
			Readable:   true,
			RowMissing: true,
			Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
				sid: {Alive: liveFlag(true)},
			}},
			Records:         []OracleRecord{{SessionID: sid, Live: false, Activity: "unknown"}},
			RecordsReadable: true,
		})
		gomega.Expect(got.State).ToNot(gomega.Equal(LivenessLive))
	})

	ginkgo.It("resolves a prefix id against the session-record list", func() {
		got := OracleVerdict(OracleInput{
			SessionID:       "e8f9cb17",
			Readable:        true,
			RowMissing:      true,
			Registry:        OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			Records:         []OracleRecord{{SessionID: sid, Live: true, Activity: "busy"}},
			RecordsReadable: true,
		})
		gomega.Expect(got.State).To(gomega.Equal(LivenessLive))
		gomega.Expect(got.Source).To(gomega.Equal(LivenessSourceSessionRecord))
	})

	ginkgo.It("answers UNKNOWN when the record store is unreadable and the heartbeat store holds no row", func() {
		got := OracleVerdict(OracleInput{
			SessionID:  sid,
			Readable:   true,
			RowMissing: true,
			Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
				sid: {Alive: liveFlag(true)},
			}},
			RecordsReadable: false,
		})
		gomega.Expect(got.State).To(gomega.Equal(LivenessUnknown))
	})
})

// fakeSessionRecordReader answers the session-record list route.
type fakeSessionRecordReader struct {
	rows []SessionRecordLiveness
	err  error
}

func (f fakeSessionRecordReader) Records(context.Context) ([]SessionRecordLiveness, error) {
	return f.rows, f.err
}

// The cli-session regression through the in-process oracle: a fresh-started
// interactive `cli` tab carries no session id on its command line (the holder
// scan finds nothing) and the heartbeat poster skips it (the tab record writer
// owns it), so its session record is the only live source.
var _ = ginkgo.Describe("the cli-session in-process liveness probe", func() {
	ginkgo.It("reads LIVE from a fresh session record when no heartbeat row and no holder exist", func() {
		ctx := context.Background()
		sid := "e8f9cb17-84c0-4592-b1b9-18ee3603083d"
		alive := true
		probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
			Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
				sid: {Alive: &alive, PID: 12199},
			}},
			Heartbeats: &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false},
			Records: fakeSessionRecordReader{rows: []SessionRecordLiveness{{
				SessionID: sid,
				Live:      true,
				Activity:  "busy",
			}}},
			PS: fakePsReader{table: PsTable{{"12199", "claude --settings {} --model x"}}},
		})
		got, err := probe(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(SessionVerdictLive))
	})

	ginkgo.It("does not read LIVE from a stale session record", func() {
		ctx := context.Background()
		sid := "918506dc-93d5-4579-b32b-3d92cdc9c41f"
		alive := true
		probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
			Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
				sid: {Alive: &alive, PID: 95593},
			}},
			Heartbeats: &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false},
			Records: fakeSessionRecordReader{rows: []SessionRecordLiveness{{
				SessionID: sid,
				Live:      false,
				Activity:  "unknown",
			}}},
			PS: fakePsReader{table: PsTable{{"95593", "claude --settings {} --model x"}}},
		})
		got, err := probe(ctx, sid)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).NotTo(gomega.Equal(SessionVerdictLive))
	})
})
