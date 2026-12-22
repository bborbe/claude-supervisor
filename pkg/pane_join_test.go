// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

var _ = ginkgo.Describe("PaneJoin", func() {
	ginkgo.Describe("JoinPanes", func() {
		ginkgo.It("joins pid to pane through the tty", func() {
			panes := map[string]string{"11": "/dev/ttys008"}
			ttys := map[int]string{4242: "ttys008"}
			gomega.Expect(JoinPanes(panes, ttys)).To(gomega.Equal(map[int]string{4242: "11"}))
		})

		ginkgo.It("matches whether or not either side carries /dev/", func() {
			panes := map[string]string{"11": "ttys008"}
			ttys := map[int]string{4242: "/dev/ttys008"}
			gomega.Expect(JoinPanes(panes, ttys)).To(gomega.Equal(map[int]string{4242: "11"}))
		})

		ginkgo.It("drops a pid whose tty names no pane", func() {
			panes := map[string]string{"11": "/dev/ttys008"}
			ttys := map[int]string{4242: "ttys099"}
			gomega.Expect(JoinPanes(panes, ttys)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("paneRecordsToMap", func() {
		ginkgo.It("reads pane_id and tty_name pairs", func() {
			panes := paneRecordsToMap([]paneclient.Pane{
				{PaneID: 11, TTYName: "/dev/ttys008"},
				{PaneID: 16, TTYName: "/dev/ttys023"},
			})
			gomega.Expect(panes).To(gomega.Equal(map[string]string{
				"11": "/dev/ttys008",
				"16": "/dev/ttys023",
			}))
		})
	})

	ginkgo.Describe("snapshotTTYs", func() {
		ginkgo.It("reads the requested pids' ttys and strips the device prefix", func() {
			snap := DtachSnapshot{
				{PID: 4242, PPID: 1, TTY: "/dev/ttys008", Args: "claude"},
				{PID: 4243, PPID: 1, TTY: "ttys023", Args: "claude"},
				{PID: 9999, PPID: 1, TTY: "ttys099", Args: "other"},
			}
			ttys := snapshotTTYs(snap, []int{4242, 4243})
			gomega.Expect(ttys).To(gomega.Equal(map[int]string{4242: "ttys008", 4243: "ttys023"}))
		})

		ginkgo.It("omits a requested pid the snapshot does not list", func() {
			snap := DtachSnapshot{{PID: 4242, PPID: 1, TTY: "ttys008", Args: "claude"}}
			ttys := snapshotTTYs(snap, []int{4242, 5555})
			gomega.Expect(ttys).To(gomega.Equal(map[int]string{4242: "ttys008"}))
		})

		ginkgo.It("returns an empty map for no pids", func() {
			ttys := snapshotTTYs(DtachSnapshot{{PID: 4242, TTY: "ttys008"}}, nil)
			gomega.Expect(ttys).To(gomega.BeEmpty())
		})
	})
})

var _ = ginkgo.Describe("weztermPaneJoiner dtach snapshot", func() {
	ctx := context.Background()

	ginkgo.It("reuses one process-table read inside the TTL and re-reads after it", func() {
		clock := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		reads := 0
		joiner := &weztermPaneJoiner{
			now: func() time.Time { return clock },
			readSnapshot: func(context.Context) (DtachSnapshot, error) {
				reads++
				return DtachSnapshot{{PID: 1, TTY: "ttys001", Args: "claude"}}, nil
			},
		}

		_, err := joiner.dtachSnapshot(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = joiner.dtachSnapshot(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reads).To(gomega.Equal(1), "a second lookup inside the TTL reuses the snapshot")

		clock = clock.Add(dtachSnapshotTTL)
		_, err = joiner.dtachSnapshot(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reads).To(gomega.Equal(2), "the TTL expiring re-reads the process table")
	})

	ginkgo.It("never caches a failed process-table read", func() {
		reads := 0
		joiner := &weztermPaneJoiner{
			readSnapshot: func(context.Context) (DtachSnapshot, error) {
				reads++
				if reads == 1 {
					return nil, errors.New("ps failed")
				}
				return DtachSnapshot{{PID: 1, TTY: "ttys001", Args: "claude"}}, nil
			},
		}

		_, err := joiner.dtachSnapshot(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		_, err = joiner.dtachSnapshot(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reads).To(gomega.Equal(2))
	})
})

var _ = ginkgo.Describe("weztermPaneJoiner pane list cache", func() {
	ctx := context.Background()

	ginkgo.It("keeps the snapshot and pane-list ttl in a short window", func() {
		gomega.Expect(dtachSnapshotTTL).To(gomega.BeNumerically(">=", 2*time.Second))
		gomega.Expect(dtachSnapshotTTL).To(gomega.BeNumerically("<=", 10*time.Second))
	})

	ginkgo.It("reuses one pane-list read inside the TTL and re-reads after it", func() {
		clock := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		reads := 0
		joiner := &weztermPaneJoiner{
			now: func() time.Time { return clock },
			listPanes: func(context.Context) ([]paneclient.Pane, error) {
				reads++
				return []paneclient.Pane{{PaneID: 1, TTYName: "ttys001"}}, nil
			},
		}

		first, err := joiner.panes(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first).To(gomega.HaveKey("1"))
		second, err := joiner.panes(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(second).To(gomega.HaveKey("1"))
		gomega.Expect(reads).To(gomega.Equal(1), "a second lookup inside the TTL reuses the pane list")

		clock = clock.Add(dtachSnapshotTTL)
		_, err = joiner.panes(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(reads).To(gomega.Equal(2), "the TTL expiring re-reads the pane list")
	})

	ginkgo.It("never caches a failed pane-list read", func() {
		reads := 0
		joiner := &weztermPaneJoiner{
			listPanes: func(context.Context) ([]paneclient.Pane, error) {
				reads++
				if reads == 1 {
					return nil, errors.New("pane route failed")
				}
				return []paneclient.Pane{{PaneID: 1, TTYName: "ttys001"}}, nil
			},
		}

		_, err := joiner.panes(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		panes, err := joiner.panes(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(panes).To(gomega.HaveKey("1"))
		gomega.Expect(reads).To(gomega.Equal(2))
	})
})
