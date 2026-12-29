// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const fleetScreenTestRender = `FLEET ROUND 1700000000.000000 — render (row 20)

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

## Next focus
Next focus: held — workers unknown

## Classification (non-progressing)
CLASSIFICATION  12 classified · progressing=8 · parked=1

## 📋 Open with the operator
  aaaa1111 · asked-of-me · Operator: example ask for the fleet round
  bbbb2222 · asked-of-you · Decide the rollout order

## Needs-input
(none blocked)

## Escalation report
(none)

## Drive leg
Sent: 2
nudges: drafted 4 · sent 2 · missing 0

## Read-only context sent this sweep
(none)

## Course-correction drafts awaiting approval
(none)

## Snapshot written
/var/state/fleet-snapshot.json · swept_at 2026-12-23T10:49:25Z

## The round's debt
debt: none
`

const fleetScreenTestScreen = `Fleet round 1700000000.000000 · render: /tmp/x/r.render
changed: 12 classified · progressing=8 · parked=1 · 0 non-progressing row(s)
done: sent 2 · nudges: drafted 4 · sent 2 · missing 0
operator: 2 item(s)
card: card0001 bbbb2222 — Decide the rollout order
uncarded: aaaa1111 — Operator: example ask for the fleet round
debt: none
`

func fleetScreenWrite(dir, name, body string) string {
	path := filepath.Join(dir, name)
	gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	return path
}

func fleetScreenCopyDocs(root string) {
	repoRoot, err := RepoRoot()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	seen := map[string]bool{}
	for _, rel := range append(append([]string{}, fleetScreenAllDocs...), fleetScreenManagerSteps...) {
		if seen[rel] {
			continue
		}
		seen[rel] = true
		b11CopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)), filepath.Join(root, filepath.FromSlash(rel)))
	}
}

var _ = ginkgo.Describe("check fleet-screen", func() {
	ginkgo.It("passes the static docs contract on the repository docs", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		stdout, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("fleet-screen ok"))
	})

	ginkgo.It("fails the static contract when a doc still prints the render verbatim", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		b11Mutate(root, "commands/steps/output-shape.md",
			"The manager prints `<round>.screen` verbatim", "The manager prints that file verbatim")
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("verbatim-print phrase"))
	})

	ginkgo.It("catches the inflected render-print phrases the pre-PR docs carried", func() {
		for _, sentence := range []string{
			"it must run before the manager prints the render file",
			"you do not print the render to chat",
			"still printing the render, then end the turn",
			"the manager printed the render after its tail",
			"the manager prints that file verbatim",
			"printed verbatim by the manager after its tail",
		} {
			gomega.Expect(fleetScreenVerbatimRe.MatchString(sentence)).To(gomega.BeTrue(), sentence)
		}
		gomega.Expect(fleetScreenVerbatimRe.MatchString("Read the attention endpoint and print the rendered feed:")).To(gomega.BeFalse())
	})

	ginkgo.It("fails the static contract on the old 'prints the render file' sentence", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		b11Mutate(root, "agents/fleet-round.md",
			"before the manager prints `<round>.screen`",
			"before the manager prints the render file")
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("verbatim-print phrase"))
	})

	ginkgo.It("fails the static contract when a doc drops the screen name", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		path := filepath.Join(root, "commands/steps/round-dispatch.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "<round>.screen", "the output")), 0o644)).
			To(gomega.Succeed())
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name <round>.screen"))
	})

	ginkgo.It("catches the pre-fix manager-facing render/parks instructions and not the fixed text", func() {
		for _, sentence := range []string{
			"add one\nline per row to the render: `flagged drive: opened <name>`",
			"read from the render file at `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.render`",
			"row 7's `parks-routed` parks (read at the `parks=` path the hand-back named)",
		} {
			gomega.Expect(fleetScreenDirectRenderRe.MatchString(sentence)).To(gomega.BeTrue(), sentence)
		}
		gomega.Expect(fleetScreenDirectRenderRe.MatchString(
			"never read `<round>.render` — the helper takes the round id")).To(gomega.BeFalse())
	})

	ginkgo.It("fails the static contract when a manager step tells the manager to read the render file", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		b11Mutate(root, "commands/steps/needs-input.md",
			"read them there, never from `<round>.render` or the `parks=` file",
			"read from the render file at `<round>.render`")
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("name or read the render/parks file directly"))
	})

	ginkgo.It("fails the static contract when the tail step drops the round-id --append-lines helper", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		path := filepath.Join(root, "commands/steps/fleet-round-tail.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(data)).To(gomega.ContainSubstring("--append-lines"))
		gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "--append-lines", "--append-tail")), 0o644)).
			To(gomega.Succeed())
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name the round-id --append-lines helper"))
	})

	ginkgo.It("passes a valid live screen against its render", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		stdout, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("fleet-screen ok"))
	})

	ginkgo.It("fails when a token line is dropped from the screen", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen",
			strings.ReplaceAll(fleetScreenTestScreen, "debt: none\n", ""))
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("seven-token count differs"))
	})

	ginkgo.It("fails when a render section-4 item is not represented in the screen", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen",
			strings.ReplaceAll(fleetScreenTestScreen, "uncarded: aaaa1111 — Operator: example ask for the fleet round\n", ""))
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("section-4 row aaaa1111 is not represented"))
	})

	ginkgo.It("fails a truncated screen that omitted a token line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen",
			fleetScreenTestScreen+"truncated: 44 debt omitted to fit\n")
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("screen was truncated"))
	})

	ginkgo.It("fails when the screen exceeds the line cap", func() {
		dir := ginkgo.GinkgoT().TempDir()
		extra := strings.Repeat("filler line\n", 45)
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen+extra)
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("lines (max 40)"))
	})

	ginkgo.It("checks printed card ids against the attention board", func() {
		board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"item_id":"card0001"}]`))
		}))
		defer board.Close()
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "",
			[]string{"--screen", screen, "--render", render, "--board", board.URL})
		gomega.Expect(code).To(gomega.Equal(0), stderr)

		closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"item_id":"card9999"}]`))
		}))
		defer closed.Close()
		_, stderr, code = b11RunArgs(runFleetScreen, "",
			[]string{"--screen", screen, "--render", render, "--board", closed.URL})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("card0001 is not an open card"))
	})

	ginkgo.It("refuses with exit 2 when the screen or board cannot be read", func() {
		dir := ginkgo.GinkgoT().TempDir()
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{
			"--screen", filepath.Join(dir, "missing.screen"), "--render", render})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("REFUSED"))
	})

	ginkgo.It("fails when the required changed: or done: line is missing", func() {
		dir := ginkgo.GinkgoT().TempDir()
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		screen := fleetScreenWrite(dir, "r.screen",
			strings.Replace(fleetScreenTestScreen, "changed: ", "chg: ", 1))
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no `changed: ` line"))

		screen2 := fleetScreenWrite(dir, "r2.screen",
			strings.Replace(fleetScreenTestScreen, "done: ", "dne: ", 1))
		_, stderr, code = b11RunArgs(runFleetScreen, "", []string{"--screen", screen2, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no `done: ` line"))
	})

	ginkgo.It("fails when the screen carries two operator: lines", func() {
		dir := ginkgo.GinkgoT().TempDir()
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen+"operator: (none)\n")
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`operator: ` lines"))
	})

	ginkgo.It("fails when the screen exceeds the byte cap within the line cap", func() {
		dir := ginkgo.GinkgoT().TempDir()
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		screen := fleetScreenWrite(dir, "r.screen",
			fleetScreenTestScreen+"note: "+strings.Repeat("x", 4200)+"\n")
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("bytes (max 4096)"))
	})

	ginkgo.It("fails when the screen does not name the render path", func() {
		dir := ginkgo.GinkgoT().TempDir()
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		screen := fleetScreenWrite(dir, "r.screen",
			strings.Replace(fleetScreenTestScreen, "r.render", "zzz.render", 1))
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name the render path"))
	})

	ginkgo.It("fails when the render lacks a canonical heading or carries it twice", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render",
			strings.Replace(fleetScreenTestRender, "## Next focus\n", "## 2. Next focus\n", 1))
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(`canonical heading "## Next focus"`))

		render2 := fleetScreenWrite(dir, "r2.render",
			fleetScreenTestRender+"\n## Next focus\ndup\n")
		_, stderr, code = b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render2})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(`canonical heading "## Next focus"`))
	})

	ginkgo.It("fails when the roster table is not before the first heading", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render",
			strings.Replace(fleetScreenTestRender, "┌────────────┬─────────────┐\n│ Fleet      │ 12 sessions │\n└────────────┴─────────────┘\n", "", 1))
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("roster table before the first"))
	})

	ginkgo.It("fails when the render does not start with the fleet round marker line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render",
			strings.Replace(fleetScreenTestRender, "FLEET ROUND 1700000000.000000 — render (row 20)", "render output", 1))
		_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fleet round marker line"))
	})

	ginkgo.It("checks the digest's DRIVE BLOCKED block against the hand-back's blocked count", func() {
		dir := ginkgo.GinkgoT().TempDir()
		screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
		render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
		run := func() (string, int) {
			_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
			return stderr, code
		}
		// No digest beside the render: the block check is skipped.
		_, code := run()
		gomega.Expect(code).To(gomega.Equal(0))
		// Hand-back blocked=1 with one row in the block: pass.
		fleetScreenWrite(dir, "r.round", "round=r · digest=…\nrevived=0 · blocked=1 · reaped=0\n")
		fleetScreenWrite(dir, "r.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+
			"  aaaa1111 · invented row · blocked\n"+
			"<!-- drive-blocked:end -->\n")
		stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		// Hand-back blocked=2 with one row: fail on the count.
		fleetScreenWrite(dir, "r.round", "round=r · digest=…\nrevived=0 · blocked=2 · reaped=0\n")
		stderr, code = run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("digest DRIVE BLOCKED has 1 blocked row(s), hand-back blocked=2"))
		// Hand-back blocked=0 with an empty block: fail — an explicit none is required.
		fleetScreenWrite(dir, "r.round", "round=r · digest=…\nrevived=0 · blocked=0 · reaped=0\n")
		fleetScreenWrite(dir, "r.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+
			"<!-- drive-blocked:end -->\n")
		stderr, code = run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no explicit none"))
		// Hand-back blocked=0 with an explicit none: pass.
		fleetScreenWrite(dir, "r.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+
			"  none\n"+
			"<!-- drive-blocked:end -->\n")
		stderr, code = run()
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		// Block missing: fail.
		fleetScreenWrite(dir, "r.round", "round=r · digest=…\nrevived=0 · blocked=1 · reaped=0\n")
		fleetScreenWrite(dir, "r.digest", "DIGEST 2026-12-29T00:00:00Z\nBLOCKED (feed, raised — not verified open)\n")
		stderr, code = run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("digest has no"))

		// A minimal round file (no blocked= line): the tally comes from the render's
		// Drive-leg header (the drive payload verbatim) — 2 blocked, 2 rows: pass.
		screen2 := fleetScreenWrite(dir, "r2.screen", strings.Replace(fleetScreenTestScreen, "r.render", "r2.render", 1))
		fleetScreenWrite(dir, "r2.round", "fleet round r — machine half summary\n")
		render2 := fleetScreenWrite(dir, "r2.render", strings.Replace(fleetScreenTestRender, "## Drive leg\nSent: 2\n",
			"## Drive leg\nfleet-drive — 3 candidates (0 retained from the ledger) · 0 finished (reaped) · 0 wrote-nothing · 0 revive (0 routine continue) · 0 stuck · 2 blocked · 0 closed · 0 unverifiable · headless=0 · channel=pane-free-close\nSent: 2\n", 1))
		fleetScreenWrite(dir, "r2.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+
			"  aaaa1111 · invented row one · blocked\n"+
			"  bbbb2222 · invented row two · blocked\n"+
			"<!-- drive-blocked:end -->\n")
		_, stderr, code = b11RunArgs(runFleetScreen, "", []string{"--screen", screen2, "--render", render2})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		fleetScreenWrite(dir, "r2.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+
			"  aaaa1111 · invented row one · blocked\n"+
			"<!-- drive-blocked:end -->\n")
		_, stderr, code = b11RunArgs(runFleetScreen, "", []string{"--screen", screen2, "--render", render2})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("digest DRIVE BLOCKED has 1 blocked row(s), hand-back blocked=2"))
	})

	ginkgo.DescribeTable("delimits the DRIVE BLOCKED block by its end marker, not by a blank line",
		func(block string, wantCode int, wantStderr string) {
			dir := ginkgo.GinkgoT().TempDir()
			screen := fleetScreenWrite(dir, "r.screen", fleetScreenTestScreen)
			render := fleetScreenWrite(dir, "r.render", fleetScreenTestRender)
			fleetScreenWrite(dir, "r.round", "round=r · digest=…\nrevived=0 · blocked=2 · reaped=0\n")
			fleetScreenWrite(dir, "r.digest", "DIGEST 2026-12-29T00:00:00Z\n"+
				"DRIVE BLOCKED (drive leg verdicts — not the feed gates)\n"+block)
			_, stderr, code := b11RunArgs(runFleetScreen, "", []string{"--screen", screen, "--render", render})
			gomega.Expect(code).To(gomega.Equal(wantCode), stderr)
			gomega.Expect(stderr).To(gomega.ContainSubstring(wantStderr))
		},
		ginkgo.Entry("blank lines around and between the rows",
			"\n  aaaa1111 · invented row one · blocked\n\n  bbbb2222 · invented row two · blocked\n\n<!-- drive-blocked:end -->\n",
			0, ""),
		ginkgo.Entry("no end marker, rows matching the count",
			"  aaaa1111 · invented row one · blocked\n  bbbb2222 · invented row two · blocked\n",
			1, "is not closed by"),
		ginkgo.Entry("no end marker, a following section",
			"  aaaa1111 · invented row one · blocked\n\nNEXT SECTION\n",
			1, "is not closed by"),
	)

	ginkgo.It("fails the static contract when a doc drops the DRIVE BLOCKED block name", func() {
		root := ginkgo.GinkgoT().TempDir()
		fleetScreenCopyDocs(root)
		path := filepath.Join(root, "commands/steps/needs-input.md")
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(string(data),
			"DRIVE BLOCKED (drive leg verdicts — not the feed gates)", "the drive block")), 0o644)).To(gomega.Succeed())
		_, stderr, code := b11RunArgs(runFleetScreen, root, nil)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not name the digest's"))
	})
})
