// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// ages mimics transcriptage.Reader.Age: the bool is `failed`, so an id the map does
// not carry is an unreadable read, not a successful one.
func ages(m map[string]float64) func(string) (float64, bool) {
	return func(sid string) (float64, bool) {
		v, ok := m[sid]
		return v, !ok
	}
}

var _ = ginkgo.Describe("QuietSessionIDs", func() {
	rec := func(sid string, vouched bool) fleetboard.FeedRecord {
		return fleetboard.FeedRecord{SessionID: sid, StoreVouched: vouched}
	}

	ginkgo.It("proves nothing dead when the registry is unreadable", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", false)}, nil, ages(nil))
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a session the registry still lists", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", false)},
			map[string]bool{"s1": true}, ages(map[string]float64{"s1": 9999}))
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("marks an absent session with a stale transcript quiet", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", false)},
			map[string]bool{}, ages(map[string]float64{"s1": fleetboard.LiveWindow + 1}))
		gomega.Expect(got).To(gomega.HaveKey("s1"))
	})

	ginkgo.It("keeps an absent session whose transcript is still fresh", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", false)},
			map[string]bool{}, ages(map[string]float64{"s1": 10}))
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("never marks a store-vouched session quiet", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", true)},
			map[string]bool{}, ages(map[string]float64{"s1": 9999}))
		gomega.Expect(got).To(gomega.BeEmpty())
	})

	ginkgo.It("treats an unreadable transcript as the maximal stale reading", func() {
		got := fleetboard.QuietSessionIDs(
			[]fleetboard.FeedRecord{rec("s1", false)}, map[string]bool{}, ages(nil))
		gomega.Expect(got).To(gomega.HaveKey("s1"))
	})
})

var _ = ginkgo.Describe("IsLive", func() {
	rec := func(sid, pane string, vouched bool) fleetboard.FeedRecord {
		return fleetboard.FeedRecord{SessionID: sid, Pane: pane, StoreVouched: vouched}
	}

	ginkgo.It("keeps a row when the pane map is unreadable", func() {
		gomega.Expect(fleetboard.IsLive(rec("s1", "7", false), nil, nil)).To(gomega.BeTrue())
	})

	ginkgo.It("keeps a row whose pane still exists", func() {
		gomega.Expect(fleetboard.IsLive(rec("s1", "7", false), map[string]bool{"7": true}, nil)).
			To(gomega.BeTrue())
	})

	ginkgo.It("drops an unvouched row whose pane is gone", func() {
		gomega.Expect(fleetboard.IsLive(rec("s1", "7", false), map[string]bool{}, nil)).
			To(gomega.BeFalse())
	})

	ginkgo.It("keeps a store-vouched pane-less row, but not an unvouched one", func() {
		gomega.Expect(fleetboard.IsLive(rec("s1", "", true), map[string]bool{}, nil)).
			To(gomega.BeTrue(), "a headless worker owns no pane by construction")
		gomega.Expect(fleetboard.IsLive(rec("s1", "", false), map[string]bool{}, nil)).
			To(gomega.BeFalse(), "an unvouched pane-less row follows the orphan rule")
	})

	ginkgo.It("drops a row whose session is quiet", func() {
		gomega.Expect(fleetboard.IsLive(rec("s1", "7", false), nil, map[string]bool{"s1": true})).
			To(gomega.BeFalse())
	})
})
