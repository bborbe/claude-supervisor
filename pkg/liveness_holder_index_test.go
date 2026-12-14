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
		{"606", "/bin/bash /Users/bborbe/Documents/workspaces/scripts/cc-private-deepseek --resume aaaaaaaa-0000-4000-8000-000000000001"},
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

	ginkgo.It("counts one target held by a launcher and its child as ONE holder", func() {
		// The exact shape this fleet runs: the cc-* launcher script is the parent of
		// the claude process and both carry the identical `--resume <id>`. Counting
		// pids reads one session as two holders and answers AMBIGUOUS — the one
		// verdict that withholds a takeover, so every resumed tab session's goal
		// manager read `cannot-tell` and the topic round dispatched nothing.
		shared := PsTable{
			{"101", "claude --resume aaaaaaaa-0000-4000-8000-000000000001 --permission-mode auto"},
			{"102", "/bin/bash /Users/x/scripts/cc-private-deepseek --resume aaaaaaaa-0000-4000-8000-000000000001"},
		}
		state, message := NewHolderIndex(shared).Lookup(shared, "aaaaaaaa-0000-4000-8000-000000000001")
		gomega.Expect(state).To(gomega.Equal(OracleHolderHeld), "two pids on one target are one holder")
		gomega.Expect(message).To(gomega.ContainSubstring("holds"))

		// The counter-assertion, so the fix cannot be "return HELD whenever more
		// than one pid": two DISTINCT targets under one prefix must stay AMBIGUOUS,
		// because that is a genuine guess the caller may not have licensed.
		distinct := PsTable{
			{"201", "claude --resume bbbbbbbb-0000-4000-8000-000000000001"},
			{"202", "claude --resume bbbbbbbb-0000-4000-8000-000000000002"},
		}
		dstate, _ := NewHolderIndex(distinct).Lookup(distinct, "bbbbbbbb")
		gomega.Expect(dstate).To(gomega.Equal(OracleHolderAmbiguous), "two distinct targets under one prefix stay ambiguous")
	})
})
