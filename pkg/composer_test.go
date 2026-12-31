// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"math/rand/v2"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// composerNBSP is the padding the live composer draws after the glyph. Built from
// the code point: an invisible U+00A0 in a source file cannot be reviewed.
var composerNBSP = string(rune(0x00a0))

const composerPanel = "─────────────────────────────\n" +
	"  model ████\n" +
	"  ⏵⏵ auto mode on · 5 background tasks\n"

// composerListPanel is the slash-command list Claude Code draws under the input
// box, captured from pane 244 on 2026-12-31 while `/compact` stood in the box
// unsent (23 rows under the rule, more than the 12 a status panel may have).
const composerListPanel = "───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────" + "\n" +
	"  ❯ /compact                                       Free up context by summarizing the conversation so far" + "\n" +
	"    /vault-cli:prepare-compact                     (vault-cli) Pre-compaction checkpoint — sync vault progress," + "\n" +
	"                                                   surface live background state, write a resume block" + "\n" +
	"    /vault-cli:post-compact                        (vault-cli) Post-compaction verification — read the session" + "\n" +
	"                                                   checkpoint, verify carry-over items, re-arm watchers, surface nex…" + "\n" +
	"    /vault-cli:complete-task                       (vault-cli) Mark task as complete (normal or recurring)" + "\n" +
	"    /vault-cli:complete-goal                       (vault-cli) Mark a goal as complete — the vault-cli verb is the" + "\n" +
	"                                                   single gate" + "\n" +
	"    /complete-week                                 Complete current week summary (review only) (project)" + "\n" +
	"    /anthropic-skills:computer-use                 Read this skill before the first step of any request to do" + "\n" +
	"                                                   something in an app on the person's own computer (Notes, Finder, …" + "\n" +
	"    /autocompact                                   Set how full the context gets before auto-summarizing" + "\n" +
	"    /complete-day                                  Complete the current day with evening reset, reflection, and" + "\n" +
	"                                                   tomorrow planning (project)" + "\n" +
	"    /complete-month                                Complete last month summary (review only) (project)" + "\n" +
	"    /complete-quarter                              Complete last quarter summary (review only) (project)" + "\n" +
	"    /complete-year                                 Complete last year summary (review only) (project)" + "\n" +
	"    /strategy-hypo-complete                        Mark hypothesis complete after verifying signal finder and config" + "\n" +
	"                                                   are committed (user)" + "\n" +
	"    /supervisor:slash                              (supervisor) Run one allowlisted slash command in other sessions —" + "\n" +
	"                                                   `/reload-plugins`, `/compact`, `/mcp reconnect &lt;server&gt;`, `…" + "\n" +
	"    /trading-daily-summary                         Get compact daily trading summary for live accounts with P/L and" + "\n"

// The captured screens in this table come from live Claude Code panes; the
// comments name the failure each one produced before its rule existed.
var _ = ginkgo.Describe("observeComposer", func() {
	ginkgo.DescribeTable("classifies the input box",
		func(screen string, state composerState, line string) {
			got := observeComposer(screen)
			gomega.Expect(got.State).To(gomega.Equal(state))
			gomega.Expect(strings.Join(got.Rows, "")).To(gomega.Equal(line))
		},
		ginkgo.Entry("empty", "output\n❯ \n", composerEmpty, ""),
		ginkgo.Entry("empty, padded with a non-breaking space",
			"output\n❯"+composerNBSP+"\n", composerEmpty, ""),
		ginkgo.Entry("a draft of one space is a draft", "output\n❯  \n", composerText, " "),
		ginkgo.Entry("typed text", "output\n❯"+composerNBSP+"hello world\n", composerText, "hello world"),
		ginkgo.Entry("typed text drops the row's own padding",
			"output\n❯"+composerNBSP+"hello world   "+composerNBSP+"\n", composerText, "hello world"),
		ginkgo.Entry("a dim suggestion is not a draft",
			"output\n\x1b[39m❯"+composerNBSP+"\x1b(B\x1b[0;2m/compact\x1b(B\x1b[0m\r\n", composerEmpty, ""),
		ginkgo.Entry("a dim suggestion whose spaces are not dim is not a draft",
			"output\n❯"+composerNBSP+"\x1b[0;2mapprove\x1b[0m \x1b[0;2mthis\x1b[0m\n", composerEmpty, ""),
		ginkgo.Entry("typed text followed by a dim completion is the typed text",
			"output\n❯"+composerNBSP+"\x1b[0mhel\x1b[2mlo world\x1b[22m\n", composerText, "hel"),
		ginkgo.Entry("a colour component 2 is not dim",
			"output\n❯"+composerNBSP+"\x1b[38;2;2;2;2mhello\x1b[0m\n", composerText, "hello"),
		ginkgo.Entry("an underline colour component 2 is not dim",
			"output\n❯"+composerNBSP+"\x1b[58;2;2;2;2mhello\x1b[0m\n", composerText, "hello"),
		ginkgo.Entry("a hyperlink around a draft does not hide it",
			"output\n❯"+composerNBSP+"\x1b]8;;https://x\x1b\\link\x1b]8;;\x07\n", composerText, "link"),
		ginkgo.Entry("the queued-messages hint is not a draft",
			"output\n❯"+composerNBSP+"Press up to edit queued messages\n", composerEmpty, ""),
		ginkgo.Entry("a draft that starts like the hint is a draft",
			"output\n❯"+composerNBSP+"Press up to edit queued messages please\n",
			composerText, "Press up to edit queued messages please"),
		ginkgo.Entry("the start hint drawn with cursor-column escapes is not a draft",
			"output\n❯"+composerNBSP+"Try\x1b[7G\"edit\x1b[13G<filepath>\x1b[24Gto…\"\n", composerEmpty, ""),
		ginkgo.Entry("cursor-column escapes are spaces",
			"output\n❯"+composerNBSP+"Operator\x1b[12Ganswer,\x1b[20Gvia\n", composerText, "Operator answer, via"),
		ginkgo.Entry("a cursor-forward escape is that many spaces",
			"output\n❯"+composerNBSP+"hello\x1b[2Cworld\n", composerText, "hello  world"),
		ginkgo.Entry("a wide rune fills two cells before a cursor-column escape",
			"output\n❯"+composerNBSP+"中\x1b[7Gb\n", composerText, "中  b"),
		ginkgo.Entry("two-byte escapes of a raw capture are not text",
			"output\n\x1b7❯"+composerNBSP+"hi\x1b8\n", composerText, "hi"),
		ginkgo.Entry("a wrapped draft is read whole",
			"output\n❯"+composerNBSP+"first row\n  second row\n"+composerPanel, composerText, "first rowsecond row"),
		ginkgo.Entry("a row at column 0 is not part of the draft",
			"output\n❯"+composerNBSP+"hello world\nsome status row\n", composerText, "hello world"),
		ginkgo.Entry("the mode hint under the box is not part of the draft",
			"output\n❯"+composerNBSP+"hello world\n  ⏵⏵ auto mode on (shift+tab to cycle)\n"+composerPanel,
			composerText, "hello world"),
		ginkgo.Entry("a permission prompt is a dialog",
			"Do you want to proceed?\n❯ 1. Yes\n  2. No\n", composerDialog, ""),
		ginkgo.Entry("a menu with a lower-case footer is a dialog",
			"Pick one\n❯ Rebase\n  Merge\n↑/↓ to navigate · enter to select · esc to cancel\n", composerDialog, ""),
		ginkgo.Entry("a multi-select menu is a dialog",
			"Pick one\n❯ 1. Yes\n  2. No\n↑/↓ to navigate · space to toggle · esc to cancel\n", composerDialog, ""),
		ginkgo.Entry("a numbered draft alone is not a dialog",
			"output\n❯ 1. Rebase\n", composerText, "1. Rebase"),
		ginkgo.Entry("a wrapped draft quoting a menu footer is not a dialog",
			"output\n❯ press\n  enter to select the option\n"+composerPanel,
			composerText, "pressenter to select the option"),
		ginkgo.Entry("a menu footer above the box is not a dialog",
			"Enter to select\noutput\n❯ \n", composerEmpty, ""),
		ginkgo.Entry("no box on the screen", "just output\n", composerUnknown, ""),
		ginkgo.Entry("an old prompt far above the bottom is not the box",
			"❯ an old prompt\n"+strings.Repeat("line\n", 45), composerUnknown, ""),
	)

	ginkgo.DescribeTable("is live only when the box is drawn at the bottom",
		func(screen string, live bool) {
			gomega.Expect(observeComposer(screen).Live).To(gomega.Equal(live))
		},
		ginkgo.Entry("a dim suggestion over two rows",
			"❯"+composerNBSP+"\x1b[2mfix the test that\n  fails on Mondays\x1b[0m\n"+composerPanel, true),
		ginkgo.Entry("a draft with a dim completion over two rows",
			"❯ fix\x1b[2m the test that\n  fails on Mondays\x1b[0m\n"+composerPanel, true),
		ginkgo.Entry("a dim suggestion over two rows without the box's rule",
			"❯"+composerNBSP+"\x1b[2mfix the test that\n  fails on Mondays\x1b[0m\noutput\n", false),
		ginkgo.Entry("the slash-command list under the box",
			"output\n❯ /compact\n"+composerListPanel, true),
		ginkgo.Entry("a command list whose descriptions wrap",
			"output\n❯ /vault-cli:prepare-compact\n"+composerListPanel, true),
		ginkgo.Entry("above the status panel", "output\n❯ \n"+composerPanel, true),
		ginkgo.Entry("a long wrapped draft above the status panel",
			"output\n❯ one\n"+strings.Repeat("  more\n", 14)+composerPanel, true),
		ginkgo.Entry("above a panel longer than any real one",
			"output\n❯ \n"+composerPanel+strings.Repeat("  ◯ task\n", 14), false),
		ginkgo.Entry("an echoed prompt with no rule under it", "output\n❯ hi\n  transcript row\n", false),
		ginkgo.Entry("nothing under it", "output\n❯ \n", false),
	)

	ginkgo.DescribeTable("holds exactly the text",
		func(drawn string, text string, want bool) {
			gomega.Expect(observeComposer("output\n" + drawn + composerPanel).holds(text)).To(gomega.Equal(want))
		},
		ginkgo.Entry("the same text", "❯ hello world\n", "hello world", true),
		ginkgo.Entry("wrapped at a space the terminal dropped", "❯ hello\n  world\n", "hello world", true),
		ginkgo.Entry("wrapped inside a word", "❯ hel\n  lo\n", "hello", true),
		ginkgo.Entry("trailing spaces are not drawn", "❯ hello\n", "hello  ", true),
		ginkgo.Entry("a prefix is not the text", "❯ hello\n", "hello world", false),
		ginkgo.Entry("the text with more behind it", "❯ hello world and\n", "hello world", false),
		ginkgo.Entry("a missing inner space", "❯ donotrun\n", "do not run", false),
		ginkgo.Entry("another text", "❯ bye\n", "hello", false),
		ginkgo.Entry("an empty box", "❯ \n", "hello", false),
		ginkgo.Entry("a numbered list, which is no menu", "❯ 1. Rebase\n  2. Test\n", "1. Rebase\n2. Test", true),
		// Drawn by Claude Code 2.1.358 for these drafts.
		ginkgo.Entry("an emoji of two parts", "❯\u00a0\x1b[4G \x1b[3G\u26a0\ufe0f\r\x1b[6Gstop\x1b[11Gnow\r\r\n", "\u26a0\ufe0f stop now", true),
		ginkgo.Entry("the same character as text", "❯\u00a0\u26a0\x1b[5Gstop\x1b[10Gnow\r\r\n", "\u26a0 stop now", true),
		ginkgo.Entry("a wide emoji", "❯\u00a0\u2705\x1b[6Gstop\x1b[11Gnow\r\r\n", "\u2705 stop now", true),
		ginkgo.Entry("a keycap", "❯\u00a0\x1b[4G \x1b[3G1\ufe0f\u20e3\r\x1b[5G a b\r\r\n", "1\ufe0f\u20e3 a b", true),
		ginkgo.Entry("joined emoji", "❯\u00a0\x1b[4G \x1b[3G\U0001f468\u200d\U0001f469\u200d\U0001f467\r\x1b[5G a b\x1b[K\r\r\n",
			"\U0001f468\u200d\U0001f469\u200d\U0001f467 a b", true),
		ginkgo.Entry("a flag", "❯\u00a0\x1b[4G \x1b[3G\U0001f1e9\U0001f1ea\r\x1b[5G a\x1b[8Gb\r\r\n", "\U0001f1e9\U0001f1ea a b", true),
		ginkgo.Entry("an emoji with a skin tone", "❯\u00a0\x1b[4G \x1b[3G\U0001f44d\U0001f3fd\r\x1b[5G stop\x1b[11Gnow\r\r\n",
			"\U0001f44d\U0001f3fd stop now", true),
		ginkgo.Entry("wide letters", "❯\u00a0\u65e5\u672c\x1b[8Ga\x1b[10Gb\r\r\n", "\u65e5\u672c a b", true),
		ginkgo.Entry("text drawn over by a person's", "❯\u00a0hello\r\x1b[8G and mine\r\n", "hello", false),
		ginkgo.Entry("several lines, one empty and one indented", "❯ one\n\n    two\n  three\n", "one\n\n  two\nthree", true),
		ginkgo.Entry("a missing line", "❯ one\n  three\n", "one\ntwo\nthree", false),
		ginkgo.Entry("a line more than the text", "❯ one\n  two\n  mine\n", "one\ntwo", false),
		ginkgo.Entry("one line where the text has two", "❯ one two\n", "one\ntwo", false),
		ginkgo.Entry("an empty line the text does not have", "❯ one\n\n  two\n", "one\ntwo", false),
	)

	ginkgo.It("reads rows with wide gaps quickly", func() {
		started := time.Now()
		observeComposer(strings.Repeat("\x1b[4096Gx\n", 5000))
		gomega.Expect(time.Since(started)).To(gomega.BeNumerically("<", 5*time.Second))
	})

	ginkgo.It("reads any screen without failing", func() {
		pieces := []string{"a", "❯", "\u00a0", "─", "\n", "\r", "\t", "\x1b", "\x1b[", "\x1b[3G", "\x1b[99999999G", "\x1b[9D",
			"\x1b[5C", "\x1b[0G", "\x1b[2m", "\x1b[0m", "\ufe0f", "\u200d", "\u20e3", "\U0001f1e9", "\u65e5", "\xff", "1. ", "  "}
		random := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a repeatable test input
		for range 20000 {
			var screen strings.Builder
			for range random.IntN(30) {
				screen.WriteString(pieces[random.IntN(len(pieces))])
			}
			observeComposer(screen.String()).holds("a")
		}
	})

	ginkgo.It("sees a menu the TUI draws under an input box that is still shown", func() {
		// Captured from Claude Code 2.1.358. The box is empty and has its rule below
		// it, so without the menu's own signs a message would be typed into the menu.
		screen := strings.Join([]string{
			"⏺ OK",
			"",
			strings.Repeat("─", 80),
			"❯\u00a0",
			strings.Repeat("─", 80),
			"  ⏵⏵ auto mode on (shift+tab to cycle)",
			strings.Repeat("─", 80),
			"  Teach auto mode about your environment?",
			"",
			"  Auto mode works better when it knows your environment. Takes about a minute.",
			"",
			"  ❯ 1. Yes",
			"    2. Not now",
			"    3. Don't show again",
			"",
			"  enter to confirm · esc to cancel",
		}, "\n")
		gomega.Expect(observeComposer(screen).State).To(gomega.Equal(composerDialog))
		withoutFooter := strings.Join(strings.Split(screen, "\n")[:14], "\n")
		gomega.Expect(observeComposer(withoutFooter).State).To(gomega.Equal(composerDialog))
	})
})
