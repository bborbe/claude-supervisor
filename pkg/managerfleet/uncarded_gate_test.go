// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// Ported from `scripts/tests/test_close_worker_uncarded_gate.py` (deleted with
// the Python loader). Every fixture the Python file carried is kept — the
// negative controls especially, because a guard that refuses everything passes
// the positive cases alone.

const (
	uncardedSID  = "cccccccc-3333-4333-8333-333333333333"
	uncardedCard = "beb1c931e202057fe343f841ff2ff9a4"

	// The 2026-11-26 wording, with the phrase the guard matches kept verbatim.
	realWording = "Remaining: the launchd-reload step, which restarts the controller and is " +
		"production-touching, so it is held for the operator's explicit go-ahead " +
		"rather than run."

	gateTaskLine = "- [ ] ⚠️ production-touching — `launchctl kickstart -k …`"
)

// uncardedAnchor is a VaultAnchor over one task page, with the clock pinned to
// the Python fixture's TODAY so a future `defer_date` stays in the future.
func uncardedAnchor(
	status, deferDate string, frontmatter map[string]any, body string,
) *managerfleet.VaultAnchor {
	cardID, _ := frontmatter["card_id"].(string)
	return &managerfleet.VaultAnchor{
		Client: fakeVault{
			rows: map[string][]pkg.VaultAPIRow{
				"task": {{
					ID: "t1", SessionID: uncardedSID, Status: status,
					DeferDate: deferDate, CardID: cardID,
				}},
			},
			pages: map[string]pkg.VaultAPIPage{
				"t1": {Body: body},
			},
		},
		Now: func() time.Time { return time.Date(2026, 11, 26, 12, 0, 0, 0, time.Local) },
	}
}

// uncardedVerdict composes the anchor's answers in the same precedence as the
// close path's task guards: a permitted close, else the specific gate-uncarded
// refusal, else the generic non-terminal refusal.
func uncardedVerdict(anchor *managerfleet.VaultAnchor) string {
	ctx := context.Background()
	if !anchor.Open(ctx, uncardedSID) {
		return ""
	}
	if anchor.GateUncarded(ctx, uncardedSID) {
		return managerfleet.TokenGateUncarded
	}
	return managerfleet.TokenTaskNotTerminal
}

var _ = ginkgo.Describe("the uncarded operator gate", func() {
	ginkgo.It("test_real_wording_without_card_is_refused: the real 2026-11-26 wording with no card is refused as gate-uncarded", func() {
		anchor := uncardedAnchor("in_progress", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Progress\n\n- 2026-11-25 10:22 — "+realWording+"\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenGateUncarded))
	})

	ginkgo.It("test_declared_marker_without_card_is_refused: a declared marker line with no card is refused as gate-uncarded", func() {
		anchor := uncardedAnchor("in_progress", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+"\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenGateUncarded))
	})

	ginkgo.It("test_gate_with_future_defer_is_allowed: a gate with a future defer_date permits the close", func() {
		anchor := uncardedAnchor("in_progress", "2026-12-01", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+"\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.BeEmpty())
	})

	ginkgo.It("test_no_gate_falls_back_to_the_generic_refusal: a page with no gate falls back to task-not-terminal", func() {
		anchor := uncardedAnchor("in_progress", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Progress\n\n- 2026-11-25 10:22 — wrote something\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))
	})

	ginkgo.It("test_gate_with_recorded_card_suppresses_the_gate_refusal: a recorded card id in # Progress suppresses gate-uncarded", func() {
		anchor := uncardedAnchor("in_progress", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+
				"\n\n# Progress\n\n- 2026-11-26 11:28 — carded on card `"+uncardedCard+"`\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))
	})

	ginkgo.It("test_gate_with_card_id_frontmatter_suppresses_the_gate_refusal: a card_id frontmatter key suppresses gate-uncarded", func() {
		anchor := uncardedAnchor("in_progress", "", map[string]any{"card_id": uncardedCard},
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+"\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenTaskNotTerminal))
	})

	ginkgo.It("test_terminal_task_with_a_gate_is_allowed: a terminal task with a gate permits the close", func() {
		anchor := uncardedAnchor("completed", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+"\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.BeEmpty())
	})

	// The last-line scope: a card id earlier in the body (not in the last
	// progress line) is not a recorded card, so the gate refusal still fires.
	// Python's `card_recorded` reads only the last progress line.
	ginkgo.It("a card id outside the last progress line is not a recorded card", func() {
		anchor := uncardedAnchor("in_progress", "", nil,
			"# Success Criteria\n\n- [ ] one\n\n# Tasks\n\n"+gateTaskLine+
				"\n\n# Progress\n\n- 2026-11-26 11:28 — carded on card `"+uncardedCard+"`\n"+
				"- 2026-11-26 11:30 — still waiting\n")
		gomega.Expect(uncardedVerdict(anchor)).To(gomega.Equal(managerfleet.TokenGateUncarded))
	})
})

var _ = ginkgo.Describe("the gate detection helpers", func() {
	ginkgo.It("test_last_progress_line_ignores_trailing_blank_lines: trailing blank lines do not hide the last progress line", func() {
		gomega.Expect(managerfleet.LastProgressLine("# Progress\n\n- first\n- second\n\n\n")).
			To(gomega.Equal("- second"))
	})

	ginkgo.It("test_last_progress_line_stops_at_the_next_heading: the progress section stops at the next heading", func() {
		gomega.Expect(managerfleet.LastProgressLine("# Progress\n\n- last\n\n# Other\n\n- not this\n")).
			To(gomega.Equal("- last"))
	})

	ginkgo.It("test_h2_progress_heading_is_recognised: an H2 ## Progress heading is recognised", func() {
		gomega.Expect(managerfleet.LastProgressLine("## Progress\n\n- first\n- last\n")).
			To(gomega.Equal("- last"))
	})

	ginkgo.It("test_h2_progress_stops_at_the_next_h2: an H2 progress section stops at the next H2", func() {
		gomega.Expect(managerfleet.LastProgressLine("## Progress\n\n- last\n\n## Other\n\n- not this\n")).
			To(gomega.Equal("- last"))
	})

	ginkgo.It("test_absent_progress_section_is_none: an absent progress section returns no line", func() {
		gomega.Expect(managerfleet.LastProgressLine("# Success Criteria\n\n- [ ] one\n")).
			To(gomega.BeEmpty())
	})

	ginkgo.It("test_phrase_arm_does_not_match_the_primary_arm_text: a prose mention without the marker declares no gate", func() {
		gomega.Expect(managerfleet.GateDeclared("- [ ] something is production-touching\n")).
			To(gomega.BeFalse())
	})

	ginkgo.It("test_checked_box_is_not_a_declared_gate: a checked box does not declare a gate", func() {
		gomega.Expect(managerfleet.GateDeclared("- [x] ⚠️ production-touching — done\n")).
			To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the live task refusal tokens", func() {
	ginkgo.It("test_both_live_task_tokens_are_in_the_set: the set holds exactly task-not-terminal and gate-uncarded", func() {
		gomega.Expect(managerfleet.LiveTaskRefusals).To(gomega.Equal(map[string]bool{
			managerfleet.TokenTaskNotTerminal: true,
			managerfleet.TokenGateUncarded:    true,
		}))
	})

	ginkgo.It("test_gate_uncarded_is_a_live_task_refusal: gate-uncarded is a live-task refusal", func() {
		gomega.Expect(managerfleet.LiveTaskRefusals[managerfleet.TokenGateUncarded]).To(gomega.BeTrue())
	})

	ginkgo.It("test_reap_reads_the_set_not_a_literal: reap-idle-headless reads the shared refusal set rather than a literal", func() {
		text, err := os.ReadFile("../../scripts/reap-idle-headless.py")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		source := string(text)
		gomega.Expect(strings.Contains(source, "close_worker.LIVE_TASK_REFUSALS")).To(gomega.BeTrue())
		gomega.Expect(regexp.MustCompile(regexp.QuoteMeta(`bad[0] != "task-not-terminal"`)).MatchString(source)).
			To(gomega.BeFalse())
	})
})
