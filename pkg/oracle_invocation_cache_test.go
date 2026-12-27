// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

type cachedTestPs struct{ calls int }

func (f *cachedTestPs) Table(context.Context) (PsTable, error) {
	f.calls++
	return PsTable{{"1", "claude-wrapper manager-predispatch --api"}}, nil
}

type cachedTestRegistry struct{ calls int }

func (f *cachedTestRegistry) Read() (map[string]sessionidentity.Entry, bool) {
	f.calls++
	return map[string]sessionidentity.Entry{"sid": {PID: 1}}, true
}

type cachedTestHeartbeats struct{ rows, byID int }

func (f *cachedTestHeartbeats) Rows(context.Context) ([]HeartbeatRow, error) {
	f.rows++
	return []HeartbeatRow{{SessionID: "sid", Live: true}}, nil
}

func (f *cachedTestHeartbeats) Row(
	context.Context,
	string,
) (HeartbeatRow, bool, error) {
	f.byID++
	return HeartbeatRow{SessionID: "sid"}, true, nil
}

type cachedTestSnapshot struct{}

func (cachedTestSnapshot) Idle(string) *time.Duration { return nil }

type cachedTestTranscript struct{ calls int }

func (f *cachedTestTranscript) Snapshot(context.Context) OracleTranscriptSnapshot {
	f.calls++
	return cachedTestSnapshot{}
}

type cachedTestRecords struct{ calls int }

func (f *cachedTestRecords) Records(context.Context) ([]SessionRecordLiveness, error) {
	f.calls++
	return []SessionRecordLiveness{{SessionID: "sid", Live: true, Activity: "busy"}}, nil
}

var _ = ginkgo.Describe("CachedOracleProbeSources", func() {
	ginkgo.It("reads the process table, registry, heartbeat list and transcript snapshot once", func() {
		ps := &cachedTestPs{}
		registry := &cachedTestRegistry{}
		heartbeats := &cachedTestHeartbeats{}
		transcript := &cachedTestTranscript{}
		sources := CachedOracleProbeSources(OracleProbeSources{
			PS:         ps,
			Registry:   registry,
			Heartbeats: heartbeats,
			Transcript: transcript,
		})
		ctx := context.Background()

		for i := 0; i < 3; i++ {
			_, err := sources.PS.Table(ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			_, ok := sources.Registry.Read()
			gomega.Expect(ok).To(gomega.BeTrue())
			_, err = sources.Heartbeats.Rows(ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(sources.Transcript.Snapshot(ctx)).NotTo(gomega.BeNil())
		}

		gomega.Expect(ps.calls).To(gomega.Equal(1))
		gomega.Expect(registry.calls).To(gomega.Equal(1))
		gomega.Expect(heartbeats.rows).To(gomega.Equal(1))
		gomega.Expect(transcript.calls).To(gomega.Equal(1))
	})

	ginkgo.It("keeps the per-id heartbeat confirmation reachable and memoised", func() {
		heartbeats := &cachedTestHeartbeats{}
		sources := CachedOracleProbeSources(OracleProbeSources{Heartbeats: heartbeats})
		ctx := context.Background()

		row, found, err := sources.Heartbeats.(HeartbeatRowReader).Row(ctx, "sid")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(row.SessionID).To(gomega.Equal("sid"))
		_, _, _ = sources.Heartbeats.(HeartbeatRowReader).Row(ctx, "sid")

		gomega.Expect(heartbeats.byID).To(gomega.Equal(1))
	})

	ginkgo.It("does not expose the per-id heartbeat route when the inner reader lacks it", func() {
		// A list-only reader has no per-id route: a wrapper that implemented
		// HeartbeatRowReader anyway would answer found=false, err=nil on a list miss,
		// which the oracle reads as "row missing" and which licenses ABSENT.
		sources := CachedOracleProbeSources(OracleProbeSources{
			Heartbeats: &cachedTestListOnlyHeartbeats{},
		})

		_, implementsRowReader := sources.Heartbeats.(HeartbeatRowReader)
		gomega.Expect(implementsRowReader).To(gomega.BeFalse())
		_, err := sources.Heartbeats.Rows(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("reads the session-record list once", func() {
		records := &cachedTestRecords{}
		sources := CachedOracleProbeSources(OracleProbeSources{Records: records})
		ctx := context.Background()

		for i := 0; i < 3; i++ {
			rows, err := sources.Records.Records(ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(rows).To(gomega.HaveLen(1))
		}

		gomega.Expect(records.calls).To(gomega.Equal(1))
	})
})

// cachedTestListOnlyHeartbeats implements HeartbeatReader only — no per-id route.
type cachedTestListOnlyHeartbeats struct{}

func (f *cachedTestListOnlyHeartbeats) Rows(context.Context) ([]HeartbeatRow, error) {
	return []HeartbeatRow{}, nil
}
