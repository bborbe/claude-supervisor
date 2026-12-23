// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetscreen"
)

func TestFleetScreen(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Fleet Screen Suite")
}

func mustRender(in fleetscreen.Input) string {
	out, err := fleetscreen.Render(in)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return out
}

// fixtureRender is a small round render carrying a change, an action, one carded and one
// uncarded operator item, a refusal line and the debt line.
func fixtureRender(skipped bool) string {
	debt := "debt: none"
	if skipped {
		debt = "debt: digest"
	}
	return strings.Join([]string{
		"FLEET ROUND 1700000000.000000 — render (row 20)",
		"",
		"1. Roster",
		"FLEET · 12 sessions",
		"",
		"2. Next focus",
		"Next focus: held — workers unknown",
		"  1. A ranked row",
		"  4. A Prototype Task Runs Repeatedly Inside One Window",
		"",
		"3. Classification",
		"CLASSIFICATION  12 classified · progressing=8 · parked=1 · finished=2 · held=1",
		"  A Parked Row [cccc3333] · idle · 14m ago · parked",
		"",
		"4. 📋 Open with the operator",
		"  aaaa1111 · asked-of-me · Operator: example ask for the fleet round",
		"  bbbb2222 · asked-of-you · Decide the rollout order",
		"",
		"5. Needs-input",
		"(none blocked)",
		"",
		"6. Escalation report",
		"(none)",
		"",
		"7. Drive leg",
		"Sent: 2",
		"Skipped: 1 — Some Task (held-session)",
		"Closed: 1 — Some Task (pid 1)",
		"nudges: drafted 4 · sent 2 · missing 0",
		"freeable-tabs: rows 4 · closed 2 · refused 2 · skipped 0",
		"freeable-tabs: rows 4 · linkable 0 · acted 1 · missing 0 · refused: held-session=1",
		"next-focus consume: refused — store unreadable: HTTP Error 503",
		"",
		"8. Read-only context sent this sweep",
		"(none)",
		"",
		"9. Course-correction drafts awaiting approval",
		"(none)",
		"",
		"10. Snapshot written",
		"/var/state/fleet-snapshot.json · swept_at 2026-12-23T10:49:25Z",
		"",
		"11. The round's debt",
		debt,
	}, "\n") + "\n"
}

func ledger() []fleetscreen.LedgerItem {
	return []fleetscreen.LedgerItem{
		{ID: "aaaa1111", Kind: "asked-of-me", Text: "Operator: example ask for the fleet round", State: "open", CardItemID: ""},
		{ID: "bbbb2222", Kind: "asked-of-you", Text: "Decide the rollout order", State: "open", CardItemID: "card0000000000000000000000000001"},
	}
}

var _ = ginkgo.Describe("Render", func() {
	ginkgo.It("renders one screen with changed, done, operator and token lines", func() {
		board := map[string]bool{"card0000000000000000000000000001": true}
		out := mustRender(fleetscreen.Input{
			Round:      "1700000000.000000",
			RenderPath: "/tmp/fleet-handback/1700000000.000000.render",
			Render:     fixtureRender(false),
			Ledger:     ledger(),
			LedgerOK:   true,
			BoardIDs:   board,
		})
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len([]byte(out))).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("1700000000.000000.render"))
		gomega.Expect(out).To(gomega.MatchRegexp(`(?m)^changed: .*progressing=8.*1 non-progressing row\(s\)$`))
		gomega.Expect(out).To(gomega.MatchRegexp(`(?m)^done: sent 2.*freeable-tabs acted 1$`))
		gomega.Expect(strings.Count(out, "\noperator: ")).To(gomega.Equal(1))
		gomega.Expect(out).To(gomega.ContainSubstring("operator: 2 item(s)"))
		gomega.Expect(out).To(gomega.ContainSubstring("card: card0000000000000000000000000001 bbbb2222 — Decide the rollout order"))
		gomega.Expect(out).To(gomega.ContainSubstring("uncarded: aaaa1111 — Operator: example ask for the fleet round"))
		gomega.Expect(out).To(gomega.ContainSubstring("debt: none"))
		gomega.Expect(out).To(gomega.ContainSubstring("next-focus consume: refused — store unreadable: HTTP Error 503"))
	})

	ginkgo.It("reports every operator item uncarded when the board is unreadable", func() {
		out := mustRender(fleetscreen.Input{
			Round:      "r",
			RenderPath: "/tmp/x/r.render",
			Render:     fixtureRender(false),
			Ledger:     ledger(),
			LedgerOK:   true,
			BoardIDs:   nil,
		})
		gomega.Expect(out).NotTo(gomega.ContainSubstring("card: "))
		gomega.Expect(out).To(gomega.ContainSubstring("uncarded: bbbb2222"))
		gomega.Expect(out).To(gomega.ContainSubstring("uncarded: aaaa1111"))
	})

	ginkgo.It("reports section-4 rows uncarded when the ledger is missing", func() {
		out := mustRender(fleetscreen.Input{
			Round:      "r",
			RenderPath: "/tmp/x/r.render",
			Render:     fixtureRender(false),
			Ledger:     nil,
			LedgerOK:   false,
			BoardIDs:   map[string]bool{},
		})
		gomega.Expect(out).To(gomega.ContainSubstring("uncarded: aaaa1111"))
		gomega.Expect(out).To(gomega.ContainSubstring("uncarded: bbbb2222"))
	})

	ginkgo.It("makes a skipped round and a clean round differ on their skip and debt lines", func() {
		skipped := mustRender(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: fixtureRender(true), LedgerOK: true})
		clean := mustRender(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: fixtureRender(false), LedgerOK: true})
		gomega.Expect(skipped).NotTo(gomega.Equal(clean))
		gomega.Expect(skipped).To(gomega.ContainSubstring("debt: digest"))
		gomega.Expect(clean).To(gomega.ContainSubstring("debt: none"))
	})

	ginkgo.It("appends the tail verdict lines to both the screen and the render once", func() {
		screen := "Fleet round r · render: /tmp/x/r.render\nchanged: (none)\ndone: (none)\noperator: (none)\ndebt: none\n"
		render := "FLEET ROUND r — render (row 20)\n11. The round's debt\ndebt: none\n"
		tail := "INCOMPLETE ROUND — skipped: digest — no digest artifact this round\n"
		screen2, render2 := fleetscreen.AppendTail(screen, render, tail)
		gomega.Expect(screen2).To(gomega.ContainSubstring("INCOMPLETE ROUND — skipped: digest — no digest artifact this round"))
		gomega.Expect(render2).To(gomega.ContainSubstring("INCOMPLETE ROUND — skipped: digest — no digest artifact this round"))
		screen3, render3 := fleetscreen.AppendTail(screen2, render2, tail)
		gomega.Expect(screen3).To(gomega.Equal(screen2))
		gomega.Expect(render3).To(gomega.Equal(render2))
	})

	ginkgo.It("keeps every manager-receipt verdict family and drops unrelated lines", func() {
		screen := "Fleet round r · render: /tmp/x/r.render\nchanged: (none)\ndone: (none)\noperator: (none)\n"
		render := "FLEET ROUND r — render (row 20)\n"
		tail := strings.Join([]string{
			"INCOMPLETE ROUND — skipped: digest — why",
			"ROUND OVER BUDGET — ran 900s",
			"NO-ARTIFACT ROUND — nothing to render",
			"REFUSED LEG — reason",
			"debt: digest",
			"unrelated chatter line",
		}, "\n") + "\n"
		screen2, render2 := fleetscreen.AppendTail(screen, render, tail)
		for _, want := range []string{"INCOMPLETE ROUND", "ROUND OVER BUDGET", "NO-ARTIFACT ROUND", "REFUSED LEG", "debt: digest"} {
			gomega.Expect(screen2).To(gomega.ContainSubstring(want))
			gomega.Expect(render2).To(gomega.ContainSubstring(want))
		}
		gomega.Expect(screen2).NotTo(gomega.ContainSubstring("unrelated chatter line"))
		gomega.Expect(render2).NotTo(gomega.ContainSubstring("unrelated chatter line"))
	})

	ginkgo.It("guarantees the line and byte caps with multibyte text and essential lines", func() {
		longToken := "debt: " + strings.Repeat("ü", 3000)
		render := strings.Join([]string{
			"FLEET ROUND r — render (row 20)",
			"3. Classification",
			"CLASSIFICATION  9 classified · progressing=1",
			"4. 📋 Open with the operator",
			"  aaaa1111 · asked-of-me · " + strings.Repeat("é", 500),
			"5. Needs-input",
			"(none blocked)",
			longToken,
			"11. The round's debt",
			"debt: none",
		}, "\n") + "\n"
		out := mustRender(fleetscreen.Input{
			Round: "r", RenderPath: "/tmp/x/r.render", Render: render, LedgerOK: true,
		})
		gomega.Expect(len(out)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(out).To(gomega.ContainSubstring("truncated:"))
		gomega.Expect(fleetscreen.TokenCount(out)).To(gomega.Equal(fleetscreen.TokenCount(render)))
	})

	ginkgo.It("keeps a token match on a long token line and neutralizes tokens in summaries", func() {
		render := fixtureRender(false) + "note: " + strings.Repeat("x", 500) + " : refused — tail\n"
		items := []fleetscreen.LedgerItem{{
			ID: "aaaa1111", State: "open",
			Text: "item mentions not-run and debt: and : refused and INCOMPLETE ROUND and UNKNOWN (pass not run)",
		}}
		out := mustRender(fleetscreen.Input{
			Round: "r", RenderPath: "/tmp/x/r.render", Render: render, Ledger: items, LedgerOK: true,
		})
		gomega.Expect(fleetscreen.TokenCount(out)).To(gomega.Equal(fleetscreen.TokenCount(render)))
	})

	ginkgo.It("re-fits the screen after the tail append", func() {
		var b strings.Builder
		b.WriteString("Fleet round r · render: /tmp/x/r.render\n")
		for i := 0; i < 39; i++ {
			b.WriteString(fmt.Sprintf("uncarded: item-%d — filler\n", i))
		}
		render := "FLEET ROUND r — render (row 20)\n"
		tail := "INCOMPLETE ROUND — skipped: digest — why\nROUND OVER BUDGET — ran 900s\n"
		screen2, _ := fleetscreen.AppendTail(b.String(), render, tail)
		lines := strings.Split(strings.TrimRight(screen2, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(screen2)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		gomega.Expect(screen2).To(gomega.ContainSubstring("INCOMPLETE ROUND"))
		gomega.Expect(screen2).To(gomega.ContainSubstring("ROUND OVER BUDGET"))
	})

	ginkgo.It("keeps seven-token equality when the classification line carries a token", func() {
		render := strings.Join([]string{
			"FLEET ROUND r — render (row 20)",
			"3. Classification",
			"CLASSIFICATION  UNKNOWN (pass not run)",
			"4. 📋 Open with the operator",
			"(none open)",
			"11. The round's debt",
			"debt: none",
		}, "\n") + "\n"
		out := mustRender(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: render})
		gomega.Expect(fleetscreen.TokenCount(out)).To(gomega.Equal(fleetscreen.TokenCount(render)))
	})

	ginkgo.It("keeps changed: and done: and holds the cap when many token lines overflow it", func() {
		var b strings.Builder
		b.WriteString("FLEET ROUND r — render (row 20)\n")
		b.WriteString("3. Classification\n")
		b.WriteString("CLASSIFICATION  9 classified · progressing=1\n")
		b.WriteString("4. 📋 Open with the operator\n")
		b.WriteString("(none open)\n")
		for i := 0; i < 45; i++ {
			b.WriteString(fmt.Sprintf("debt: step-%d\n", i))
		}
		render := b.String()
		out := mustRender(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: render})
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(out)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		gomega.Expect(out).To(gomega.ContainSubstring("changed: "))
		gomega.Expect(out).To(gomega.ContainSubstring("done: "))
		gomega.Expect(out).To(gomega.ContainSubstring("44 debt omitted"))
	})

	ginkgo.It("packs 39 operator items and keeps both tail verdicts", func() {
		var rows strings.Builder
		rows.WriteString("4. 📋 Open with the operator\n")
		ids := []string{}
		for i := 0; i < 39; i++ {
			id := fmt.Sprintf("aaaa%04d", i)
			ids = append(ids, id)
			rows.WriteString(fmt.Sprintf("  %s · asked-of-me · Operator ask %d\n", id, i))
		}
		render := strings.Join([]string{
			"FLEET ROUND r — render (row 20)",
			"3. Classification",
			"CLASSIFICATION  9 classified · progressing=1",
			strings.TrimRight(rows.String(), "\n"),
			"5. Needs-input",
			"(none blocked)",
			"11. The round's debt",
			"debt: none",
		}, "\n") + "\n"
		screen := mustRender(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: render, LedgerOK: true})
		tail := "NO-ARTIFACT ROUND — nothing to render\nREFUSED LEG — reason\n"
		screen, _ = fleetscreen.AppendTail(screen, render, tail)
		lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(screen)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		for _, id := range ids {
			gomega.Expect(screen).To(gomega.ContainSubstring(id))
		}
		gomega.Expect(screen).To(gomega.ContainSubstring("NO-ARTIFACT ROUND"))
		gomega.Expect(screen).To(gomega.ContainSubstring("REFUSED LEG"))
		gomega.Expect(fleetscreen.ScreenOverflow(screen)).To(gomega.BeFalse())
	})

	ginkgo.It("reports overflow when the tail verdicts alone cannot fit", func() {
		var b strings.Builder
		b.WriteString("FLEET ROUND r — render (row 20)\n")
		b.WriteString("3. Classification\n")
		b.WriteString("CLASSIFICATION  9 classified · progressing=1\n")
		b.WriteString("4. 📋 Open with the operator\n")
		b.WriteString("(none open)\n")
		for i := 0; i < 45; i++ {
			b.WriteString(fmt.Sprintf("INCOMPLETE ROUND — skipped: step-%d — why\n", i))
		}
		render := b.String()
		screen, err := fleetscreen.Render(fleetscreen.Input{Round: "r", RenderPath: "/tmp/x/r.render", Render: render})
		gomega.Expect(err).To(gomega.MatchError(fleetscreen.ErrOverflow))
		gomega.Expect(fleetscreen.ScreenOverflow(screen)).To(gomega.BeTrue())
		gomega.Expect(screen).To(gomega.ContainSubstring("/tmp/x/r.render"))
	})

	ginkgo.It("keeps NO-ARTIFACT ROUND and REFUSED LEG when the appended screen overflows", func() {
		var b strings.Builder
		b.WriteString("Fleet round r · render: /tmp/x/r.render\n")
		b.WriteString("changed: 9 classified · progressing=1 · 0 non-progressing row(s)\n")
		b.WriteString("done: sent 0\n")
		for i := 0; i < 36; i++ {
			b.WriteString(fmt.Sprintf("debt: step-%d\n", i))
		}
		render := "FLEET ROUND r — render (row 20)\n"
		tail := "NO-ARTIFACT ROUND — nothing to render\nREFUSED LEG — reason\n"
		screen2, _ := fleetscreen.AppendTail(b.String(), render, tail)
		lines := strings.Split(strings.TrimRight(screen2, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(screen2)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		gomega.Expect(screen2).To(gomega.ContainSubstring("NO-ARTIFACT ROUND"))
		gomega.Expect(screen2).To(gomega.ContainSubstring("REFUSED LEG"))
		gomega.Expect(screen2).To(gomega.ContainSubstring("changed: "))
		gomega.Expect(screen2).To(gomega.ContainSubstring("done: "))
	})

	ginkgo.It("keeps every ledger id when an over-cap card screen is packed", func() {
		items := []fleetscreen.LedgerItem{}
		board := map[string]bool{}
		for i := 0; i < 39; i++ {
			card := fmt.Sprintf("%032x", i+1)
			board[card] = true
			items = append(items, fleetscreen.LedgerItem{
				ID:         fmt.Sprintf("aaaa%04d", i),
				State:      "open",
				CardItemID: card,
				Text:       fmt.Sprintf("Operator ask %d %s", i, strings.Repeat("x", 200)),
			})
		}
		screen := mustRender(fleetscreen.Input{
			Round: "r", RenderPath: "/tmp/x/r.render", Render: fixtureRender(false),
			Ledger: items, LedgerOK: true, BoardIDs: board,
		})
		lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(screen)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		for _, item := range items {
			gomega.Expect(screen).To(gomega.ContainSubstring(item.ID))
			gomega.Expect(screen).To(gomega.ContainSubstring(item.CardItemID))
		}
	})

	ginkgo.It("keeps an operator line interleaved between two card lines when packing", func() {
		items := []fleetscreen.LedgerItem{}
		board := map[string]bool{}
		for i := 0; i < 39; i++ {
			item := fleetscreen.LedgerItem{
				ID:    fmt.Sprintf("bbbb%04d", i),
				State: "open",
				Text:  fmt.Sprintf("ask %d %s", i, strings.Repeat("y", 200)),
			}
			if i%2 == 0 {
				card := fmt.Sprintf("%032x", 1000+i)
				board[card] = true
				item.CardItemID = card
			}
			items = append(items, item)
		}
		screen := mustRender(fleetscreen.Input{
			Round: "r", RenderPath: "/tmp/x/r.render", Render: fixtureRender(false),
			Ledger: items, LedgerOK: true, BoardIDs: board,
		})
		lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
		gomega.Expect(len(lines)).To(gomega.BeNumerically("<=", fleetscreen.MaxLines))
		gomega.Expect(len(screen)).To(gomega.BeNumerically("<=", fleetscreen.MaxBytes))
		for _, item := range items {
			gomega.Expect(screen).To(gomega.ContainSubstring(item.ID))
		}
	})
})
