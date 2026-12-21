// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import "sync"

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
type eventIndex struct {
	byItem  map[string]FeedRecord
	once    sync.Once
	ordered []FeedRecord
}

// sorted returns the records in item-id order, building the slice on first call.
func (i *eventIndex) sorted() []FeedRecord {
	i.once.Do(func() { i.ordered = sortedEvents(i.byItem) })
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
	byItem := make(map[string]FeedRecord, len(records))
	for _, rec := range records {
		if rec.ItemID == "" {
			continue
		}
		byItem[rec.ItemID] = rec
	}
	m.records = records
	m.index = &eventIndex{byItem: byItem}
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
