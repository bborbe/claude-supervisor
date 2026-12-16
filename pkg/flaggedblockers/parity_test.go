// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

var _ = Describe("flagged-blockers parity", func() {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	var fixture map[string]json.RawMessage

	BeforeEach(func() {
		data, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
		Expect(err).To(BeNil())
		Expect(json.Unmarshal(data, &fixture)).To(Succeed())
	})

	It("matches strip_link and normalise_goal_link", func() {
		var strip []struct {
			In  string `json:"in"`
			Out string `json:"out"`
		}
		Expect(json.Unmarshal(fixture["strip_link"], &strip)).To(Succeed())
		for _, c := range strip {
			Expect(flaggedblockers.StripLink(c.In)).To(Equal(c.Out), c.In)
		}
		var norm []struct {
			In  string `json:"in"`
			Out string `json:"out"`
		}
		Expect(json.Unmarshal(fixture["normalise_goal_link"], &norm)).To(Succeed())
		for _, c := range norm {
			Expect(flaggedblockers.NormaliseGoalLink(c.In)).To(Equal(c.Out), c.In)
		}
	})

	It("matches action_for on every captured case", func() {
		type caseRow struct {
			Name   string         `json:"name"`
			Action *string        `json:"action"`
			Why    string         `json:"why"`
			Error  string         `json:"error"`
			Page   map[string]any `json:"page"`
		}
		// The fixture carries only outputs; reconstruct the inputs from the capture script.
		cases := []struct {
			name      string
			page      map[string]any
			reason    string
			fm        map[string]any
			managerOf bool
			live      map[string]bool
		}{
			{"none", nil, "", nil, false, nil},
			{"goal", map[string]any{"kind": "goal", "status": "next"}, "", nil, false, nil},
			{"aborted", map[string]any{"kind": "task", "status": "aborted"}, "", nil, false, nil},
			{"hold", map[string]any{"kind": "task", "status": "hold"}, "", nil, false, nil},
			{"backlog", map[string]any{"kind": "task", "status": "backlog"}, "", nil, false, nil},
			{"next", map[string]any{"kind": "task", "status": "next"}, "", nil, false, nil},
			{"live", map[string]any{"kind": "task", "status": "in_progress", "phase": "execution", "claude_session_id": "s1"}, "", nil, false, nil},
			{"stalled", map[string]any{"kind": "task", "status": "in_progress", "phase": "execution"}, "progress-stalled", nil, false, nil},
			{"flag", map[string]any{"kind": "task", "status": "in_progress", "phase": "todo", "flag": true}, "", nil, false, nil},
			{"approved_todo", map[string]any{"kind": "task", "status": "in_progress", "phase": "todo"}, "", map[string]any{"approved_at": "2026-01-01"}, false, nil},
			{"approve", map[string]any{"kind": "task", "status": "in_progress", "phase": "todo", "vault": "v"}, "", nil, true, nil},
			{"needs_manager", map[string]any{"kind": "task", "status": "in_progress", "phase": "todo", "vault": "v"}, "", nil, true, nil},
			{"ai_review", map[string]any{"kind": "task", "status": "in_progress", "phase": "ai_review"}, "", nil, false, nil},
			{"human_review", map[string]any{"kind": "task", "status": "in_progress", "phase": "human_review"}, "", nil, false, nil},
			{"done", map[string]any{"kind": "task", "status": "in_progress", "phase": "done"}, "", nil, false, nil},
			{"open", map[string]any{"kind": "task", "status": "in_progress", "phase": "execution"}, "", nil, false, nil},
			{"parked_future", map[string]any{"kind": "task", "status": "in_progress", "phase": "execution", "defer_date": "2026-12-01"}, "", nil, false, nil},
			{"parked_invalid", map[string]any{"kind": "task", "status": "in_progress", "phase": "execution", "defer_date": "not-a-date"}, "", nil, false, nil},
		}
		var expected []caseRow
		Expect(json.Unmarshal(fixture["action_for"], &expected)).To(Succeed())
		Expect(expected).To(HaveLen(len(cases)))
		for i, c := range cases {
			var fmOf func(map[string]any) map[string]any
			if c.fm != nil {
				fm := c.fm
				fmOf = func(map[string]any) map[string]any { return fm }
			}
			var mgrOf func(string, string) bool
			if c.name == "approve" {
				mgrOf = func(string, string) bool { return true }
			}
			if c.name == "needs_manager" {
				mgrOf = func(string, string) bool { return false }
			}
			action, why := flaggedblockers.ActionFor(c.page, c.reason, c.live, fmOf, mgrOf, now)
			Expect(action).To(Equal(*expected[i].Action), c.name)
			Expect(why).To(Equal(expected[i].Why), c.name)
		}
	})

	It("matches row card options, slot helpers, payload and key", func() {
		var rows []flaggedblockers.Blocker
		Expect(json.Unmarshal(fixture["row_card_options"], &rows)).To(Succeed())
		_ = rows
		type optionsCase struct {
			Name        string   `json:"name"`
			Options     []string `json:"options"`
			Recommended string   `json:"recommended"`
		}
		var optionCases []optionsCase
		Expect(json.Unmarshal(fixture["row_card_options"], &optionCases)).To(Succeed())
		rowFixtures := []flaggedblockers.Blocker{
			{Vault: "v", Name: "A", Action: "approve", Status: "in_progress", Phase: "todo", Why: "w", Frees: []string{"B", "C"}, FreesLive: []string{"C"}, FreedManagers: []string{"s1"}},
			{Vault: "v", Name: "B", Action: "decide", Status: "hold", Why: "w", Frees: []string{"D"}},
			{Vault: "v", Name: "C", Action: "decide", Status: "in_progress", Phase: "ai_review", Why: "w"},
		}
		for i, c := range optionCases {
			options, rec := flaggedblockers.RowCardOptions(rowFixtures[i])
			Expect(options).To(Equal(c.Options), c.Name)
			Expect(rec).To(Equal(c.Recommended), c.Name)
		}
		var slotCases []struct {
			Slot map[string]any `json:"slot"`
			Out  bool           `json:"out"`
		}
		Expect(json.Unmarshal(fixture["slot_free"], &slotCases)).To(Succeed())
		for _, c := range slotCases {
			slot := decodeSlot(c.Slot)
			Expect(flaggedblockers.SlotFree(slot)).To(Equal(c.Out), c.Slot)
		}
		var lineCases []struct {
			Slot map[string]any `json:"slot"`
			Out  string         `json:"out"`
		}
		Expect(json.Unmarshal(fixture["slot_line"], &lineCases)).To(Succeed())
		for _, c := range lineCases {
			Expect(flaggedblockers.SlotLine(decodeSlot(c.Slot), "go")).To(Equal(c.Out), c.Slot)
		}
		var payloadCases []struct {
			Row flaggedblockers.Blocker `json:"row"`
			Out string                  `json:"out"`
		}
		Expect(json.Unmarshal(fixture["row_card_payload"], &payloadCases)).To(Succeed())
		for _, c := range payloadCases {
			Expect(flaggedblockers.RowCardPayload(c.Row, &flaggedblockers.Slot{Count: intPtr(1), Target: 2})).To(Equal(c.Out), c.Row.Name)
		}
		var keyCases []struct {
			Row flaggedblockers.Blocker `json:"row"`
			Out string                  `json:"out"`
		}
		Expect(json.Unmarshal(fixture["row_card_key"], &keyCases)).To(Succeed())
		for _, c := range keyCases {
			Expect(flaggedblockers.RowCardKey(c.Row)).To(Equal(c.Out), c.Row.Name)
		}
	})

	It("matches row_cards, routing, check_lines and render_lines", func() {
		plan := &flaggedblockers.Plan{
			Blockers: []flaggedblockers.Blocker{
				{Vault: "v", Name: "A", Action: "approve", Status: "in_progress", Phase: "todo", Why: "w", Frees: []string{"B", "C"}, FreesLive: []string{"C"}, FreedManagers: []string{"s1"}},
				{Vault: "v", Name: "B", Action: "decide", Status: "hold", Why: "w", Frees: []string{"D"}},
				{Vault: "v", Name: "C", Action: "decide", Status: "in_progress", Phase: "ai_review", Why: "w", Frees: []string{}},
			},
			Cycles: []flaggedblockers.Cycle{{Vault: "v", Loop: []string{"A", "B", "A"}}},
			Slot:   &flaggedblockers.Slot{Count: intPtr(1), Target: 2},
		}
		var cases []struct {
			Out json.RawMessage `json:"out"`
		}
		Expect(json.Unmarshal(fixture["row_cards"], &cases)).To(Succeed())
		Expect(cases).To(HaveLen(1))
		compareRawJSON(cases[0].Out, flaggedblockers.RowCards(plan))

		var routingCases []struct {
			Out json.RawMessage `json:"out"`
		}
		Expect(json.Unmarshal(fixture["routing"], &routingCases)).To(Succeed())
		compareRawJSON(routingCases[0].Out, flaggedblockers.Route(plan))

		var checkCases []struct {
			Out []string `json:"out"`
		}
		Expect(json.Unmarshal(fixture["check_lines"], &checkCases)).To(Succeed())
		Expect(flaggedblockers.CheckLines(plan)).To(Equal(checkCases[0].Out))

		var renderCases []struct {
			Out []string `json:"out"`
		}
		Expect(json.Unmarshal(fixture["render_lines"], &renderCases)).To(Succeed())
		Expect(flaggedblockers.RenderLines(plan)).To(Equal(renderCases[0].Out))
	})

	It("matches interpret, parse_poll and stale_reason", func() {
		actPlan := &flaggedblockers.Plan{Blockers: []flaggedblockers.Blocker{
			{Vault: "v", Name: "Alpha", Action: "approve", Status: "in_progress", Phase: "todo", Why: "w"},
			{Vault: "v", Name: "Beta", Action: "open", Status: "in_progress", Phase: "execution", Why: "w"},
			{Vault: "v", Name: "Gamma", Action: "check", Status: "in_progress", Why: "w"},
		}}
		cardPlan := &flaggedblockers.Plan{RowCard: true, Blockers: []flaggedblockers.Blocker{
			{Vault: "v", Name: "Alpha", Action: "approve", Status: "in_progress", Phase: "todo", Why: "w"},
		}}
		var interpretCases []struct {
			Plan    string   `json:"plan"`
			Answer  string   `json:"answer"`
			Verdict string   `json:"verdict"`
			Rows    []string `json:"rows"`
		}
		Expect(json.Unmarshal(fixture["interpret"], &interpretCases)).To(Succeed())
		for _, c := range interpretCases {
			plan := actPlan
			if c.Plan == "card" {
				plan = cardPlan
			}
			verdict, rows := flaggedblockers.Interpret(plan, c.Answer)
			names := []string{}
			for _, row := range rows {
				names = append(names, row.Name)
			}
			Expect(verdict).To(Equal(c.Verdict), c.Plan+" "+c.Answer)
			if c.Rows == nil {
				Expect(names).To(BeEmpty(), c.Plan+" "+c.Answer)
			} else {
				Expect(names).To(Equal(c.Rows), c.Plan+" "+c.Answer)
			}
		}
		var pollCases []struct {
			In     string `json:"in"`
			State  string `json:"state"`
			Answer string `json:"answer"`
		}
		Expect(json.Unmarshal(fixture["parse_poll"], &pollCases)).To(Succeed())
		for _, c := range pollCases {
			state, answer := flaggedblockers.ParsePoll(c.In)
			Expect(state).To(Equal(c.State), c.In)
			Expect(answer).To(Equal(c.Answer), c.In)
		}
		var staleCases []struct {
			Row  flaggedblockers.Blocker `json:"row"`
			Page map[string]any          `json:"page"`
			Live []string                `json:"live"`
			Out  string                  `json:"out"`
		}
		Expect(json.Unmarshal(fixture["stale_reason"], &staleCases)).To(Succeed())
		for _, c := range staleCases {
			live := map[string]bool{}
			for _, sid := range c.Live {
				live[sid] = true
			}
			Expect(flaggedblockers.StaleReason(c.Row, c.Page, live)).To(Equal(c.Out), c.Row.Name)
		}
	})
})

func intPtr(value int) *int { return &value }

func decodeSlot(raw map[string]any) *flaggedblockers.Slot {
	slot := &flaggedblockers.Slot{}
	if value, ok := raw["count"].(float64); ok {
		n := int(value)
		slot.Count = &n
	}
	slot.Target = raw["target"]
	return slot
}

func compareRawJSON(fixtureRaw json.RawMessage, got any) {
	var fixture any
	Expect(json.Unmarshal(fixtureRaw, &fixture)).To(Succeed())
	gotRaw, err := json.Marshal(got)
	Expect(err).To(BeNil())
	var gotAny any
	Expect(json.Unmarshal(gotRaw, &gotAny)).To(Succeed())
	Expect(gotAny).To(Equal(fixture))
}

var _ = testing.Short
