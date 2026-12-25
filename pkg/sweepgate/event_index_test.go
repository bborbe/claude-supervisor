// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"reflect"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("eventIndexMemo", func() {
	records := []FeedRecord{
		{ItemID: "b", Kind: "gate", SessionID: "s1"},
		{ItemID: "a", Kind: "idle", SessionID: "s2"},
		{ItemID: "", Kind: "gate", SessionID: "s3"},
	}

	ginkgo.It("builds the item map once per snapshot and sorts on first use", func() {
		memo := &eventIndexMemo{}
		first := memo.get(records)
		second := memo.get(records)

		gomega.Expect(second).To(gomega.BeIdenticalTo(first),
			"the same snapshot slice must return the same index")
		gomega.Expect(first.byItem).To(gomega.HaveKey("a"))
		gomega.Expect(first.byItem).To(gomega.HaveKey("b"))
		gomega.Expect(first.byItem).NotTo(gomega.HaveKey(""),
			"a record with no item id is not indexed")
		gomega.Expect(first.ordered).To(gomega.BeNil(),
			"the sorted slice is built lazily, not by get")

		ordered := first.sorted()
		gomega.Expect(ordered).To(gomega.HaveLen(2))
		gomega.Expect(ordered[0].ItemID).To(gomega.Equal("a"))
		gomega.Expect(ordered[1].ItemID).To(gomega.Equal("b"))
		again := first.sorted()
		gomega.Expect(reflect.ValueOf(again).Pointer()).To(gomega.Equal(reflect.ValueOf(ordered).Pointer()),
			"a second call returns the same sorted slice")
	})

	ginkgo.It("looks up the record a snapshot position names", func() {
		memo := &eventIndexMemo{}
		index := memo.get(records)

		rec, ok := index.lookup("a")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(rec.ItemID).To(gomega.Equal("a"))
		gomega.Expect(rec.Kind).To(gomega.Equal("idle"))
		_, ok = index.lookup("")
		gomega.Expect(ok).To(gomega.BeFalse(), "a record with no item id is not looked up")
		_, ok = index.lookup("missing")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("rebuilds when the snapshot slice is replaced", func() {
		memo := &eventIndexMemo{}
		first := memo.get(records)
		replaced := append([]FeedRecord(nil), records...)

		second := memo.get(replaced)

		gomega.Expect(second).NotTo(gomega.BeIdenticalTo(first))
		gomega.Expect(second.byItem).To(gomega.HaveKey("a"))
	})

	ginkgo.It("reuses an already item-id-ordered snapshot as the sorted slice", func() {
		orderedRecords := []FeedRecord{
			{ItemID: "a", Kind: "idle", SessionID: "s1"},
			{ItemID: "b", Kind: "gate", SessionID: "s2"},
		}
		memo := &eventIndexMemo{}
		index := memo.get(orderedRecords)

		gomega.Expect(index.ordered).To(gomega.HaveLen(2))
		gomega.Expect(reflect.ValueOf(index.ordered).Pointer()).To(
			gomega.Equal(reflect.ValueOf(orderedRecords).Pointer()),
			"an already ordered snapshot is reused, not copied and sorted",
		)
		sorted := index.sorted()
		gomega.Expect(reflect.ValueOf(sorted).Pointer()).To(
			gomega.Equal(reflect.ValueOf(orderedRecords).Pointer()),
		)
	})

	ginkgo.It("does not reuse a snapshot with a duplicate item id", func() {
		duplicates := []FeedRecord{
			{ItemID: "a", Kind: "gate", SessionID: "s1"},
			{ItemID: "a", Kind: "gate", SessionID: "s2"},
			{ItemID: "b", Kind: "idle", SessionID: "s3"},
		}
		memo := &eventIndexMemo{}
		index := memo.get(duplicates)

		gomega.Expect(index.ordered).To(gomega.BeNil(),
			"the map collapses duplicates, so the snapshot is not the sorted slice")
		gomega.Expect(index.sorted()).To(gomega.HaveLen(2))
	})

	ginkgo.It("returns an empty index for an empty snapshot", func() {
		memo := &eventIndexMemo{}
		index := memo.get(nil)

		gomega.Expect(index.byItem).To(gomega.BeEmpty())
		gomega.Expect(index.sorted()).To(gomega.BeEmpty())
		gomega.Expect(memo.get(nil)).To(gomega.BeIdenticalTo(index))
	})
})
