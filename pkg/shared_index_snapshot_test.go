// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("SharedIndexSnapshot", func() {
	at := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)

	ginkgo.It("reports no snapshot before the first publish", func() {
		shared := NewSharedIndexSnapshot()
		_, _, _, ok := shared.Load(DefaultSharedIndexSnapshotMaxAge, at)
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("serves a fresh snapshot and rejects a stale one", func() {
		shared := NewSharedIndexSnapshot()
		index := map[string][]VaultAPIRow{"task": {{ID: "t1", Title: "Alpha"}}}
		rows := []FlaggedRow{{Kind: "task", Name: "Alpha"}}
		shared.Publish(index, rows, at)

		gotIndex, gotRows, gotAt, ok := shared.Load(DefaultSharedIndexSnapshotMaxAge, at.Add(time.Minute))
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(gotIndex).To(gomega.Equal(index))
		gomega.Expect(gotRows).To(gomega.Equal(rows))
		gomega.Expect(gotAt).To(gomega.Equal(at))

		_, _, _, ok = shared.Load(time.Minute, at.Add(2*time.Minute))
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("accepts a published snapshot for any maxAge when the bound is zero", func() {
		shared := NewSharedIndexSnapshot()
		shared.Publish(map[string][]VaultAPIRow{}, nil, at)
		_, _, _, ok := shared.Load(0, at.Add(24*time.Hour))
		gomega.Expect(ok).To(gomega.BeTrue())
	})

	ginkgo.It("treats a nil holder as a no-op", func() {
		var shared *SharedIndexSnapshot
		shared.Publish(map[string][]VaultAPIRow{}, nil, at)
		_, _, _, ok := shared.Load(DefaultSharedIndexSnapshotMaxAge, at)
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("VaultAPIFlaggedRowsSource: shared snapshot publish", func() {
	ginkgo.It("publishes the index rows and the flagged rows of a successful snapshot", func() {
		ctx := context.Background()
		client := snapshotFixture()
		shared := NewSharedIndexSnapshot()
		source := VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Shared:     shared,
		}
		snap, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		index, rows, _, ok := shared.Load(DefaultSharedIndexSnapshotMaxAge, time.Now())
		gomega.Expect(ok).To(gomega.BeTrue())
		for _, kind := range []string{"task", "goal", "topic"} {
			gomega.Expect(index[kind]).To(gomega.HaveLen(1), "kind %s", kind)
		}
		gomega.Expect(rows).To(gomega.Equal(snap.Rows))
	})

	ginkgo.It("skips the publish when no holder is wired", func() {
		ctx := context.Background()
		source := VaultAPIFlaggedRowsSource{
			Client:     snapshotFixture(),
			Supervisor: nativeSupervisor{},
		}
		_, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("uses the injected clock as the snapshot read time", func() {
		ctx := context.Background()
		at := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)
		shared := NewSharedIndexSnapshot()
		source := VaultAPIFlaggedRowsSource{
			Client:     snapshotFixture(),
			Supervisor: nativeSupervisor{},
			Shared:     shared,
			Now:        fixedNow(at),
		}
		_, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, gotAt, ok := shared.Load(0, at)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(gotAt.Equal(at)).To(gomega.BeTrue())
	})

	ginkgo.It("publishes the read START time, so a page edited during the read is caught", func() {
		ctx := context.Background()
		start := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)
		now := start
		client := &advancingClockClient{
			fakeVaultAPI: snapshotFixture(),
			advance: func() {
				// The index read finishes an hour after it started.
				now = start.Add(time.Hour)
			},
		}
		shared := NewSharedIndexSnapshot()
		source := VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Shared:     shared,
			Now: libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
				return libtime.DateTime(now)
			}),
		}
		_, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, gotAt, ok := shared.Load(0, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(gotAt.Equal(start)).To(gomega.BeTrue(),
			"the published time must be when the read started, not when it finished")
	})

	ginkgo.It("publishes the oldest fetch time when the client reports cached read instants", func() {
		ctx := context.Background()
		start := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)
		oldFetch := start.Add(-40 * time.Second)
		client := &fetchTimeClient{
			fakeVaultAPI: snapshotFixture(),
			at: map[string]time.Time{
				"task":  start.Add(-5 * time.Second),
				"goal":  oldFetch,
				"topic": start,
			},
		}
		shared := NewSharedIndexSnapshot()
		source := VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{},
			Shared:     shared,
			Now:        fixedNow(start),
		}
		_, err := source.Snapshot(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, _, gotAt, ok := shared.Load(0, start)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(gotAt.Equal(oldFetch)).To(gomega.BeTrue(),
			"a cached row list is only as fresh as its own fetch, so the snapshot carries the oldest")
	})
})

// fetchTimeClient reports a fixed fetch instant per kind, the shape the real
// client's ListFieldsAt has when it serves from VaultReadCache.
type fetchTimeClient struct {
	fakeVaultAPI
	at map[string]time.Time
}

func (c *fetchTimeClient) ListFieldsAt(
	ctx context.Context, kind string, fields []string,
) ([]VaultAPIRow, time.Time, error) {
	rows, err := c.ListFields(ctx, kind, fields)
	return rows, c.at[kind], err
}

// advancingClockClient advances the clock during the index read, so a test can
// tell a snapshot stamped at read start from one stamped at read completion.
type advancingClockClient struct {
	fakeVaultAPI
	advance func()
}

func (c *advancingClockClient) ListFields(
	ctx context.Context, kind string, fields []string,
) ([]VaultAPIRow, error) {
	if c.advance != nil {
		c.advance()
	}
	return c.fakeVaultAPI.ListFields(ctx, kind, fields)
}
