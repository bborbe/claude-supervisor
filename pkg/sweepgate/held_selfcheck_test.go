// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("HeldSelfCheck", func() {
	ginkgo.It("reports zero rendered and zero held when nothing is held", func() {
		prepared := Prepared{
			Holds: map[string]Hold{},
			Tasks: []Task{{Name: "A", Session: "s-a", Status: "completed"}},
		}

		gomega.Expect(HeldSelfCheck("│ A │ ✅ done │", prepared)).
			To(gomega.Equal("HELD: 0 rendered · 0 held in store"))
	})

	ginkgo.It("reconciles a rendered HELD cell against the store's held tracked session", func() {
		prepared := Prepared{
			Holds: map[string]Hold{"s-a": {HeldAt: "2026-12-28T00:00:00Z", Reason: "operator hand-resume"}},
			Tasks: []Task{{Name: "A", Session: "s-a", Status: "completed"}},
		}
		table := "│ A │ " + HeldLabelForTest() + " │"

		gomega.Expect(HeldSelfCheck(table, prepared)).
			To(gomega.Equal("HELD: 1 rendered · 1 held in store"))
	})

	// THE INVARIANT: a dropped overlay must be named, not silent. A table with no
	// HELD cell while the store holds a tracked session is a discrepancy.
	ginkgo.It("names a mismatch when a held tracked row renders without the HELD cell", func() {
		prepared := Prepared{
			Holds: map[string]Hold{"s-a": {HeldAt: "2026-12-28T00:00:00Z", Reason: "operator hand-resume"}},
			Tasks: []Task{{Name: "A", Session: "s-a", Status: "completed"}},
		}

		gomega.Expect(HeldSelfCheck("│ A │ ✅ done │", prepared)).
			To(gomega.Equal("⚠️ HELD mismatch: 0 rendered · 1 held in store"))
	})

	ginkgo.It("does not count a store hold whose session matches no tracked task", func() {
		prepared := Prepared{
			Holds: map[string]Hold{"other-session": {HeldAt: "2026-12-28T00:00:00Z", Reason: "operator hand-resume"}},
			Tasks: []Task{{Name: "A", Session: "s-a", Status: "completed"}},
		}

		gomega.Expect(HeldSelfCheck("│ A │ ✅ done │", prepared)).
			To(gomega.Equal("HELD: 0 rendered · 0 held in store"))
	})
})

// HeldLabelForTest renders the HELD label for a held session at fixedNow, the
// same cell Bucket draws.
func HeldLabelForTest() string {
	label, ok := HeldLabel(fixedNow, map[string]Hold{
		"s-a": {HeldAt: "2026-12-28T00:00:00Z", Reason: "operator hand-resume"},
	}, "s-a")
	gomega.Expect(ok).To(gomega.BeTrue())
	return label
}
