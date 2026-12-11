// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the holder index", func() {
	// table carries the shapes HolderFromTable distinguishes: an exact target, a
	// shared prefix held by two processes, a command with no resume target, and
	// a row whose target is upper-cased so the lower-casing is exercised.
	table := PsTable{
		{"101", "claude --resume aaaaaaaa-0000-4000-8000-000000000001 --permission-mode auto"},
		{"202", "claude --session-id bbbbbbbb-0000-4000-8000-000000000001"},
		{"303", "claude --resume bbbbbbbb-0000-4000-8000-000000000002"},
		{"404", "claude --resume CCCCCCCC-0000-4000-8000-000000000001"},
		{"505", "/usr/bin/ps -A"},
	}

	ids := []string{
		"aaaaaaaa-0000-4000-8000-000000000001", // exact
		"bbbbbbbb",                             // shared prefix, two holders
		"bbbbbbbb-0000-4000-8000-000000000002", // exact, second of the prefix pair
		"cccccccc-0000-4000-8000-000000000001", // matched via lower-casing
		"dddddddd",                             // no holder
		"",                                     // refused
		"  AAAAAAAA-0000-4000-8000-000000000001  ",
	}

	ginkgo.It("answers every id exactly as HolderFromTable does", func() {
		index := NewHolderIndex(table)
		for _, sid := range ids {
			wantState, _ := HolderFromTable(table, sid)
			gotState, _ := index.Lookup(table, sid)
			gomega.Expect(gotState).To(gomega.Equal(wantState), "sid %q", sid)
		}
	})

	ginkgo.It("reports unreadable for a nil table, as HolderFromTable does", func() {
		index := NewHolderIndex(nil)
		wantState, wantMsg := HolderFromTable(nil, "aaaaaaaa")
		gotState, gotMsg := index.Lookup(nil, "aaaaaaaa")
		gomega.Expect(gotState).To(gomega.Equal(wantState))
		gomega.Expect(gotMsg).To(gomega.Equal(wantMsg))
	})

	ginkgo.It("names the holding pid for an exact match", func() {
		index := NewHolderIndex(table)
		state, message := index.Lookup(table, "aaaaaaaa-0000-4000-8000-000000000001")
		gomega.Expect(state).To(gomega.Equal(OracleHolderHeld))
		gomega.Expect(message).To(gomega.ContainSubstring("101"))
	})
})
