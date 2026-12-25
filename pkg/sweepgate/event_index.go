// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"sort"
	"sync"
)

// eventIndex is one pass's view of the event-log snapshot: the item-id map and,
// on first use, the sorted slice, shared by OpenCards and ReadFeedRecords.
//
// Both readers used to build their own map over the same ~160k-record snapshot
// and OpenCards also sorted a copy of it: measured 2026-12-21 on pid 20119
// (v0.573.0), readOpenCards built a 33 MB map and a 27 MB sorted slice and
// ReadFeedRecords built a second 40 MB map, every pass.
//
// The sorted slice is built lazily: ReadFeedRecords never reads it, so a
// one-shot caller (which builds a fresh index per call) does not pay for a sort
// it does not use.
//
// byItem holds each item's position in records, not a copy of the record: a
// map[string]FeedRecord over the same snapshot retained 32.67 MB of the v0.599.0
// inuse heap at 17:50 (the map copied every 144-byte record into its buckets),
// while a map[string]int32 holds the same item ids at a fraction of that.
type eventIndex struct {
	records []FeedRecord
	byItem  map[string]int32
	once    sync.Once
	ordered []FeedRecord
}

// lookup returns the record an item id names, or false when the index holds no
// record for it.
func (i *eventIndex) lookup(itemID string) (FeedRecord, bool) {
	pos, ok := i.byItem[itemID]
	if !ok || pos < 0 || int(pos) >= len(i.records) {
		return FeedRecord{}, false
	}
	return i.records[pos], true
}

// sorted returns the records in item-id order, building the slice on first call.
//
// A pre-set ordered slice (the event-log cache's merged snapshot, which is
// already item-id ordered with unique ids) is returned as is.
func (i *eventIndex) sorted() []FeedRecord {
	if i.ordered != nil {
		return i.ordered
	}
	i.once.Do(func() {
		ids := make([]string, 0, len(i.byItem))
		for id := range i.byItem {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out := make([]FeedRecord, 0, len(ids))
		for _, id := range ids {
			out = append(out, i.records[i.byItem[id]])
		}
		i.ordered = out
	})
	return i.ordered
}

// eventIndexMemo is one pass's memo of the event index, keyed by the snapshot
// slice it was built from. The event-log cache swaps in a new snapshot slice
// only when a log changed, so the same slice keeps the same index.
type eventIndexMemo struct {
	records []FeedRecord
	index   *eventIndex
}

// get returns the index for records, building it on first use or when the
// snapshot slice was replaced.
func (m *eventIndexMemo) get(records []FeedRecord) *eventIndex {
	if m.index != nil && sameRecordSlice(m.records, records) {
		return m.index
	}
	byItem := make(map[string]int32, len(records))
	// The event-log cache publishes its merged slice sorted by ItemID with
	// unique ids; when that holds, the snapshot IS the sorted slice sorted()
	// would build, so reuse it instead of allocating and sorting a copy — the
	// duplicate slice was 28.4 MB of the v0.597.8 inuse heap at 03:05
	// (`/tmp/h5978-inuse-0305.pb.gz`, `sweepgate.sortedEvents`).
	alreadyOrdered := len(records) > 0
	prev := ""
	for pos, rec := range records {
		if rec.ItemID == "" {
			alreadyOrdered = false
			continue
		}
		if rec.ItemID <= prev {
			alreadyOrdered = false
		}
		byItem[rec.ItemID] = int32(pos)
		prev = rec.ItemID
	}
	m.records = records
	idx := &eventIndex{records: records, byItem: byItem}
	if alreadyOrdered {
		idx.ordered = records
	}
	m.index = idx
	return m.index
}

// sameRecordSlice reports whether two slices share the same backing array.
// A zero-length slice has no element to compare, so two empty slices count as
// the same snapshot (an empty index is the same index).
func sameRecordSlice(a, b []FeedRecord) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// eventIndexFor returns the index for records: the pass memo when TickRunner
// set one, a fresh index otherwise (the one-shot modes). It takes the records
// the caller already read, so a one-shot caller does not fold the event logs a
// second time.
func (c Config) eventIndexFor(records []FeedRecord) *eventIndex {
	if c.eventIdx != nil {
		return c.eventIdx.get(records)
	}
	return (&eventIndexMemo{}).get(records)
}
