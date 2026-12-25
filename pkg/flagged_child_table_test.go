// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the child table listing", func() {
	ginkgo.It("builds the liveness map and the spawn-time merge from one listing", func() {
		alive := SessionRecord{ID: "live", ChildPID: os.Getpid(), StartedAt: time.Unix(100, 0)}
		gone := SessionRecord{ID: "gone", ChildPID: 999999, StartedAt: time.Unix(200, 0)}
		noPID := SessionRecord{ID: "nopid", ChildPID: 0, StartedAt: time.Unix(300, 0)}
		records := []SessionRecord{alive, gone, noPID}

		live := childLivenessFrom(records)
		gomega.Expect(live).To(gomega.Equal(map[string]bool{"live": true, "gone": false}))

		recent := map[string]time.Time{}
		mergeChildSpawnTimesFrom(records, recent)
		gomega.Expect(recent).To(gomega.Equal(map[string]time.Time{"live": alive.StartedAt}))
	})

	ginkgo.It("keeps the newest spawn time when a session has two live records", func() {
		older := SessionRecord{ID: "s1", ChildPID: os.Getpid(), StartedAt: time.Unix(100, 0)}
		newer := SessionRecord{ID: "s1", ChildPID: os.Getpid(), StartedAt: time.Unix(200, 0)}
		recent := map[string]time.Time{"s1": time.Unix(150, 0)}
		mergeChildSpawnTimesFrom([]SessionRecord{older, newer}, recent)
		gomega.Expect(recent["s1"]).To(gomega.Equal(time.Unix(200, 0)))
	})
})
