// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers_test

import (
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

var _ = Describe("RowCardPayload first line", func() {
	slot := &flaggedblockers.Slot{Count: intPtr(1), Target: 2}

	It("leads a decide card with the rows it frees, not its status", func() {
		row := flaggedblockers.Blocker{
			Vault: "v", Name: "B", Action: "decide", Status: "hold", Why: "w", Frees: []string{"D"},
		}
		Expect(flaggedblockers.RowCardPayload(row, slot)).To(Equal(
			"Start B to unblock 1 row: D (flagged, waiting).\n" +
				"`start now` sets it in_progress and opens it — w.\n" +
				"`leave as hold` leaves the row and its 1 blocked row as they are.\n" +
				"A session slot is free (1 of 2 workers), so `start now` is recommended."))
	})

	It("leads an approve card with the rows it frees", func() {
		row := flaggedblockers.Blocker{
			Vault: "v", Name: "A", Action: "approve", Status: "in_progress", Phase: "todo",
			Why: "w", Frees: []string{"B", "C"}, FreesLive: []string{"C"},
		}
		Expect(flaggedblockers.RowCardPayload(row, slot)).To(Equal(
			"Approve A to unblock 2 rows: C (running, cannot continue without it), B (flagged, waiting).\n" +
				"`approve and open` approves it and opens it — w.\n" +
				"`not now` leaves the row and its 2 blocked rows as they are.\n" +
				"A session slot is free (1 of 2 workers), so `approve and open` is recommended."))
	})

	It("omits the colon when the row frees nothing", func() {
		row := flaggedblockers.Blocker{
			Vault: "v", Name: "C", Action: "decide", Status: "in_progress", Phase: "ai_review",
			Why: "w", Frees: []string{},
		}
		first := strings.Split(flaggedblockers.RowCardPayload(row, slot), "\n")[0]
		Expect(first).To(Equal("Start C to unblock 0 rows."))
		Expect(first).NotTo(ContainSubstring("scheduling it is yours"))
	})

	It("keeps the option pair unchanged", func() {
		options, recommended := flaggedblockers.RowCardOptions(
			flaggedblockers.Blocker{Action: "decide", Status: "next"},
		)
		Expect(options).To(Equal([]string{"start now", "leave as next"}))
		Expect(recommended).To(Equal("start now"))
	})
})

var _ = Describe("ActionFor decide reason", func() {
	It("no longer offers scheduling", func() {
		action, why := flaggedblockers.ActionFor(
			map[string]any{"kind": "task", "status": "next"}, "", nil, nil, time.Now(),
		)
		Expect(action).To(Equal("decide"))
		Expect(why).To(Equal("status next; nothing is running it"))
		Expect(why).NotTo(ContainSubstring("scheduling it is yours"))
	})
})
