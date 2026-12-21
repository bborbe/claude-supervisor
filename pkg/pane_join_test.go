// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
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
