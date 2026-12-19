// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flag-provenance and stand-down predicates over typed rows", func() {
	ginkgo.It("answers the flag-provenance predicate from the row fields", func() {
		flagged := VaultAPIRow{Flag: true, FlagSetBy: "operator"}
		gomega.Expect(FlagSetRow(flagged)).To(gomega.BeTrue())
		gomega.Expect(FlagAdmitsRow(flagged)).To(gomega.BeTrue())
		gomega.Expect(FlagRefusalRow(flagged)).To(gomega.BeNil())
		gomega.Expect(IsApprovedRow(flagged)).To(gomega.BeTrue())

		unflagged := VaultAPIRow{Flag: false, FlagSetBy: "operator"}
		gomega.Expect(FlagSetRow(unflagged)).To(gomega.BeFalse())
		gomega.Expect(FlagAdmitsRow(unflagged)).To(gomega.BeFalse())
		gomega.Expect(*FlagRefusalRow(unflagged)).To(gomega.Equal("not flagged"))

		agentSet := VaultAPIRow{Flag: true, FlagSetBy: "agent"}
		gomega.Expect(FlagAdmitsRow(agentSet)).To(gomega.BeFalse())
		gomega.Expect(*FlagRefusalRow(agentSet)).To(gomega.Equal("agent-set-flag"))
		gomega.Expect(IsApprovedRow(agentSet)).To(gomega.BeFalse())
		gomega.Expect(ApprovalInstantRow(agentSet)).To(gomega.BeNil())
	})

	ginkgo.It("prefers approved_at and falls back to flag_set_at for the approval instant", func() {
		approved := VaultAPIRow{Flag: true, FlagSetBy: "operator", ApprovedAt: "2026-10-01T09:00:00+02:00"}
		gomega.Expect(IsApprovedRow(approved)).To(gomega.BeTrue())
		gomega.Expect(*ApprovalInstantRow(approved)).To(gomega.Equal("2026-10-01T09:00:00+02:00"))

		at := time.Date(2026, 10, 1, 7, 0, 0, 0, time.UTC)
		legacy := VaultAPIRow{Flag: true, FlagSetBy: "legacy", FlagSetAt: &at}
		gomega.Expect(*ApprovalInstantRow(legacy)).To(gomega.Equal("2026-10-01T07:00:00Z"))

		precise := time.Date(2026, 11, 24, 18, 36, 58, 408271000, time.FixedZone("CET", 3600))
		gomega.Expect(*ApprovalInstantRow(VaultAPIRow{
			Flag: true, FlagSetBy: "operator", FlagSetAt: &precise,
		})).To(gomega.Equal("2026-11-24T18:36:58.408271+01:00"),
			"sub-second precision survives the flag_set_at formatting")

		noInstant := VaultAPIRow{Flag: true, FlagSetBy: "operator"}
		gomega.Expect(*ApprovalInstantRow(noInstant)).To(gomega.Equal(""))
	})

	ginkgo.It("answers the stand-down ordering from the row timestamps", func() {
		stop := time.Date(2026, 11, 24, 18, 5, 33, 0, time.UTC)
		before := time.Date(2026, 11, 24, 17, 10, 0, 0, time.UTC)
		after := time.Date(2026, 11, 24, 19, 36, 58, 0, time.UTC)

		gomega.Expect(IsStoppedRow(VaultAPIRow{Stopped: false})).To(gomega.BeFalse())
		gomega.Expect(IsStoppedRow(VaultAPIRow{Stopped: true})).To(gomega.BeTrue(),
			"a stop with no readable instant stands")
		gomega.Expect(IsStoppedRow(VaultAPIRow{
			Stopped: true, StopDate: &stop, Flag: true, FlagSetBy: "operator", FlagSetAt: &before,
		})).To(gomega.BeTrue())
		gomega.Expect(IsStoppedRow(VaultAPIRow{
			Stopped: true, StopDate: &stop, Flag: true, FlagSetBy: "operator", FlagSetAt: &after,
		})).To(gomega.BeFalse(), "a re-flag newer than the stop reopens the row")
		gomega.Expect(IsStoppedRow(VaultAPIRow{
			Stopped: true, StopDate: &stop, Flag: true, FlagSetBy: "agent", FlagSetAt: &after,
		})).To(gomega.BeTrue(), "an agent-set flag opens nothing")
	})

	ginkgo.It("normalises raw goals entries to names", func() {
		gomega.Expect(GoalNamesFromRow([]string{
			"[[The Fleet''s Jobs]]", "'[[Goal A]]'", "Bare Goal", "[[Goal B|alias]]",
		})).To(gomega.Equal([]string{"The Fleet's Jobs", "Goal A", "Bare Goal", "Goal B"}))
		// The shared goalsdeclaration rule: a bare name keeps its #, the empty
		// spellings are dropped, and duplicates collapse.
		gomega.Expect(GoalNamesFromRow([]string{
			"C# Migration", "[]", "null", "~", "Bare Goal", "Bare Goal",
		})).To(gomega.Equal([]string{"C# Migration", "Bare Goal"}))
	})
})
