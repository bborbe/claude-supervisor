// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the round's helper layer", func() {
	ginkgo.It("truncates on runes, not bytes", func() {
		gomega.Expect(notifygate.Truncate("abc", 5)).To(gomega.Equal("abc"))
		gomega.Expect(notifygate.Truncate("abcdef", 3)).To(gomega.Equal("abc"))
		// A multi-byte rune must not be cut in half.
		gomega.Expect(notifygate.Truncate("a—b—c", 3)).To(gomega.Equal("a—b"))
		gomega.Expect(notifygate.Truncate("abc", 0)).To(gomega.Equal(""))
	})

	ginkgo.It("renders the loss tail and the delivered join", func() {
		gomega.Expect(notifygate.LossTail(0, 0)).To(gomega.Equal(""))
		gomega.Expect(notifygate.LossTail(2, 0)).To(gomega.Equal(", 2 unresolved"))
		gomega.Expect(notifygate.LossTail(0, 1)).To(gomega.Equal(", 1 ambiguous"))
		gomega.Expect(notifygate.LossTail(2, 1)).To(gomega.Equal(", 2 unresolved, 1 ambiguous"))
		gomega.Expect(notifygate.JoinDelivered([]string{"a (1/3)", "b (2/3)"})).
			To(gomega.Equal("a (1/3); b (2/3)"))
		gomega.Expect(notifygate.OrUnknown("")).To(gomega.Equal("unknown"))
		gomega.Expect(notifygate.OrUnknown("abc")).To(gomega.Equal("abc"))
	})

	ginkgo.It("separates the two nil-item causes into ambiguous and unresolved", func() {
		// One gate whose session holds two items (ambiguous), one whose session holds none
		// (unresolved), one that resolves to a single item.
		current := map[string]notifygate.Gate{
			"k-amb": {Owner: "o1", Text: "t1", Session: "s-two"},
			"k-unr": {Owner: "o2", Text: "t2", Session: "s-none"},
			"k-ok":  {Owner: "o3", Text: "t3", Session: "s-one"},
		}
		items := []notifygate.Item{
			{"producer_id": "s-two", "item_id": "i1", "payload": "x"},
			{"producer_id": "s-two", "item_id": "i2", "payload": "y"},
			{"producer_id": "s-one", "item_id": "i3"},
		}
		buckets := notifygate.ClassifyGates(items, current, "me")
		gomega.Expect(buckets.Ambiguous).To(gomega.ConsistOf("k-amb"))
		gomega.Expect(buckets.AmbiguousCounts["k-amb"]).To(gomega.Equal(2))
		gomega.Expect(buckets.Unresolved).To(gomega.ConsistOf("k-unr"))
		gomega.Expect(buckets.ItemIDs["k-ok"]).To(gomega.Equal("i3"))
	})

	ginkgo.It("adapts the registry to the pane-lookup seam", func() {
		lookup := notifygate.RegistryLookup(map[string]string{"session-a": "sid-a"})
		listing := []notifygate.Pane{{PaneID: 7, Title: "✳ session-a"}}
		pane, found := lookup("sid-a", listing)
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(pane).To(gomega.Equal(7))
		_, missing := lookup("sid-z", listing)
		gomega.Expect(missing).To(gomega.BeFalse())
	})
})
