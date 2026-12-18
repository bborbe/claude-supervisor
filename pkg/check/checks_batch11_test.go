// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func b11RunArgs(fn Func, root string, args []string) (string, string, int) {
	var stdout, stderr strings.Builder
	code := fn(root, args, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

func b11CopyFile(src, dst string) {
	data, err := os.ReadFile(src)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.MkdirAll(filepath.Dir(dst), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(dst, data, 0o644)).To(gomega.Succeed())
}

func b11Mutate(root, rel, old, new string) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	text := string(data)
	gomega.Expect(text).To(gomega.ContainSubstring(old), rel+" anchor missing")
	gomega.Expect(os.WriteFile(path, []byte(strings.Replace(text, old, new, 1)), 0o644)).To(gomega.Succeed())
}

const b11DefectPayload = `fleet-drive — 17 candidates (296 retained from the ledger) · 3 finished (reaped) · 0 closed · headless=12

FREEABLE TABS (a slot the operator can free without a diagnosis)
  private-personal-c9 · Cleanup Email Inbox (Work) - 2026W46-thu · finished · no pane — live but no pane resolves
  Update All Service Repos Go Modules 2026-11 · Update All Service Repos' Go Modules for Go Mod Update 2026-11 · finished · http://127.0.0.1:1337/jump?pane=46&t=abc
  Start Day - 2026-11-12 · finished · no pane — not in this round's digest (session absent from the registry)

Waiting on your keystroke — re-read 2026-11-12T10:08:19Z
  1. **Answer** the question — Some Session · http://127.0.0.1:1337/jump?pane=99&t=zzz
`

const b11QuietPayload = `fleet-drive — 4 candidates (303 retained from the ledger) · 0 finished (reaped) · 0 closed

FREEABLE TABS (a slot the operator can free without a diagnosis)
  Every Session Records Its State and What It Waits On · deferred 2026-11-12T09:00 · no pane — digest carried —

Waiting on your keystroke — re-read 2026-11-12T11:01:30Z
`

const b11QuietRow = "  Every Session Records Its State and What It Waits On · deferred 2026-11-12T09:00 · no pane — digest carried —"

func b11QuietWith(row string) string {
	return strings.Replace(b11QuietPayload, b11QuietRow, row, 1)
}

// b11FreeableTree builds a temp root carrying the real round step and output shape.
func b11FreeableTree() string {
	repoRoot, err := RepoRoot()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	root := ginkgo.GinkgoT().TempDir()
	for _, rel := range []string{"commands/steps/drive.md", "commands/steps/output-shape.md"} {
		b11CopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)), filepath.Join(root, filepath.FromSlash(rel)))
	}
	return root
}

func b11FreeableOK(drivePath string) string {
	return "freeable-tabs-acted ok: the round step names this check and its line, output-shape " +
		"mandates the line, and no freeable row with a resolved link is unclosed " +
		"(static contract + payload " + drivePath + ")\n"
}

type b11FreeableCase struct {
	name       string
	payload    string
	record     string
	wantCode   int
	wantStdout string // exact when non-empty; a successful run also prints the ok line
	wantOK     bool
	contains   []string
	errHas     string
}

var _ = ginkgo.Describe("freeable-tabs-acted", func() {
	b11Write := func(name, text string) string {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), name)
		gomega.Expect(os.WriteFile(path, []byte(text), 0o644)).To(gomega.Succeed())
		return path
	}

	cases := []b11FreeableCase{
		{name: "fails the measured round and names the row", payload: b11DefectPayload, wantCode: 1,
			wantStdout: "freeable-tabs: rows 3 · linkable 1 · acted 0 · missing 1 · refused: (none)\n",
			errHas:     "Update All Service Repos Go Modules 2026-11 -- the round listed them and neither closed nor refused them"},
		{name: "passes the same payload once the record carries a close", payload: b11DefectPayload,
			record:     "closed\tUpdate All Service Repos Go Modules 2026-11\nclosed\tprivate-personal-c9\n",
			wantCode:   0, wantStdout: "freeable-tabs: rows 3 · linkable 1 · acted 1 · missing 0 · refused: (none)\n", wantOK: true},
		{name: "passes a quiet round", payload: b11QuietPayload, wantCode: 0,
			wantStdout: "freeable-tabs: rows 1 · linkable 0 · acted 0 · missing 0 · refused: (none)\n", wantOK: true},
		{name: "never counts a long-wait row with a link as a deficit",
			payload:  b11QuietWith("  A Parked Worker Holding A Wait · long-wait 14h · http://127.0.0.1:1337/jump?pane=12&t=q"),
			wantCode: 0, contains: []string{"freeable-tabs: rows 1 · linkable 0 · acted 0 · missing 0 · refused: (none)"}},
		{name: "still excludes a long-wait row with a task column",
			payload:  b11QuietWith("  A Parked Worker · The Task It Holds · long-wait 14h · http://127.0.0.1:1337/jump?pane=12&t=q"),
			wantCode: 0, contains: []string{"freeable-tabs: rows 1 · linkable 0 · acted 0 · missing 0"}},
		{name: "counts a finished row with a task column as actionable",
			payload:  b11QuietWith("  A Worker · Its Task · finished · http://127.0.0.1:1337/jump?pane=12&t=q"),
			wantCode: 1, wantStdout: "freeable-tabs: rows 1 · linkable 1 · acted 0 · missing 1 · refused: (none)\n", errHas: "A Worker"},
		{name: "treats the jump-link fallback as a resolved link",
			payload:  b11QuietWith("  A Worker · Its Task · finished · /supervisor:jump 42"),
			wantCode: 1, wantStdout: "freeable-tabs: rows 1 · linkable 1 · acted 0 · missing 1 · refused: (none)\n"},
		{name: "does not let a task column beginning with a class word shadow the class",
			payload:  b11QuietWith("  A Worker · finished migration plan · long-wait 3h · http://127.0.0.1:1337/jump?pane=9&t=q"),
			wantCode: 0, contains: []string{"linkable 0"}},
		{name: "counts a refused entry as acted", payload: b11DefectPayload,
			record: "refused\tUpdate All Service Repos Go Modules 2026-11\n", wantCode: 0, contains: []string{"missing 0"}},
		{name: "joins a three-field refusal on the name alone", payload: b11DefectPayload,
			record:   "refused\tUpdate All Service Repos Go Modules 2026-11\tdeferred 2026-11-22T19:07+01:00\n",
			wantCode: 0, contains: []string{"acted 1", "missing 0"}},
		{name: "counts the refusal tokens it read", payload: b11DefectPayload,
			record: "refused\tUpdate All Service Repos Go Modules 2026-11\tdeferred 2026-11-22T19:07+01:00\n" +
				"refused\tCleanup Email Inbox (Work) - 2026W46-thu\tunknown-session-id\n",
			wantCode:   0,
			wantStdout: "freeable-tabs: rows 3 · linkable 1 · acted 1 · missing 0 · refused: deferred=1 · unknown-session-id=1\n",
			wantOK:     true},
		{name: "prints the tally none when no token was recorded", payload: b11DefectPayload,
			record: "closed\tUpdate All Service Repos Go Modules 2026-11\n", wantCode: 0, contains: []string{"refused: (none)"}},
		{name: "does not count a bare sent entry as an act", payload: b11DefectPayload,
			record: "Update All Service Repos Go Modules 2026-11\n", wantCode: 1, contains: []string{"missing 1"}},
		{name: "never counts a no-pane row as a deficit", payload: b11QuietPayload,
			wantCode: 0, contains: []string{"missing 0", "rows 1"}},
		{name: "ignores a decoration prefix in the join",
			payload: strings.Replace(strings.Replace(b11QuietPayload,
				"Every Session Records Its State and What It Waits On",
				"⚙ Every Session Records Its State and What It Waits On", 1),
				"no pane — digest carried —", "http://127.0.0.1:1337/jump?pane=5&t=q", 1),
			record:   "closed\tEvery Session Records Its State and What It Waits On\n",
			wantCode: 0, contains: []string{"missing 0"}},
	}

	for _, tc := range cases {
		tc := tc
		ginkgo.It(tc.name, func() {
			root := b11FreeableTree()
			drive := b11Write("round.drive", tc.payload)
			if tc.record != "" {
				gomega.Expect(os.WriteFile(strings.TrimSuffix(drive, ".drive")+".freeable",
					[]byte(tc.record), 0o644)).To(gomega.Succeed())
			}
			stdout, stderr, code := b11RunArgs(runFreeableTabsActed, root, []string{"--drive", drive})
			gomega.Expect(code).To(gomega.Equal(tc.wantCode), stdout+stderr)
			if tc.wantStdout != "" {
				want := tc.wantStdout
				if tc.wantOK {
					want += b11FreeableOK(drive)
				}
				gomega.Expect(stdout).To(gomega.Equal(want))
			}
			for _, needle := range tc.contains {
				gomega.Expect(stdout).To(gomega.ContainSubstring(needle))
			}
			if tc.errHas != "" {
				gomega.Expect(stderr).To(gomega.ContainSubstring(tc.errHas))
			}
		})
	}

	ginkgo.It("measures the production --drive --record form", func() {
		root := b11FreeableTree()
		drive := b11Write("2026-11-12T10-08-16Z.drive", b11DefectPayload)
		record := b11Write("2026-11-12T10-08-16Z.freeable", "")
		stdout, _, code := b11RunArgs(runFreeableTabsActed, root, []string{"--drive", drive, "--record", record})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("missing 1"))
	})

	ginkgo.It("refuses an unreadable record", func() {
		root := b11FreeableTree()
		drive := b11Write("d.drive", b11DefectPayload)
		blocked := filepath.Join(ginkgo.GinkgoT().TempDir(), "blocked.freeable")
		gomega.Expect(os.Mkdir(blocked, 0o755)).To(gomega.Succeed())
		stdout, stderr, code := b11RunArgs(runFreeableTabsActed, root, []string{"--drive", drive, "--record", blocked})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.Equal("freeable-tabs: refused -- see the failures below\n"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("check-freeable-tabs-acted: REFUSED"))
	})

	ginkgo.It("refuses an unreadable payload rather than reporting a deficit", func() {
		root := b11FreeableTree()
		absent := filepath.Join(ginkgo.GinkgoT().TempDir(), "absent.drive")
		stdout, stderr, code := b11RunArgs(runFreeableTabsActed, root, []string{"--drive", absent})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.Equal("freeable-tabs: refused -- see the failures below\n"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("check-freeable-tabs-acted: REFUSED"))
	})

	ginkgo.It("refuses --record without --drive", func() {
		root := b11FreeableTree()
		_, stderr, code := b11RunArgs(runFreeableTabsActed, root, []string{"--record", filepath.Join(ginkgo.GinkgoT().TempDir(), "x.freeable")})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.Equal(
			"check-freeable-tabs-acted: refused -- --record requires --drive: an action record " +
				"cannot be measured against a payload it was not given\n"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		root := b11FreeableTree()
		_, stderr, code := b11RunArgs(runFreeableTabsActed, root, []string{"--payload", "x"})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.Equal("check-freeable-tabs-acted: refused -- unknown flag --payload\n"))
	})

	ginkgo.It("passes the static contract on a clean tree", func() {
		root := b11FreeableTree()
		stdout, stderr, code := b11RunArgs(runFreeableTabsActed, root, nil)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"freeable-tabs-acted ok: the round step names this check and its line, output-shape " +
				"mandates the line, and no freeable row with a resolved link is unclosed (static contract)\n"))
	})

	staticCases := []struct {
		name    string
		rel     string
		old     string
		new     string
		wantErr string
	}{
		{"fails a round step without the required line", "commands/steps/drive.md", freeableTabsRoundLineMarker, "",
			"no longer requires `freeable-tabs: rows <N> · closed <M> · refused <K> · skipped <J>` -- the step would print nothing and a round that skipped it would look complete"},
		{"fails a round step that stops running the check", "commands/steps/drive.md", freeableTabsCheckName, "",
			"no longer runs `check freeable-tabs-acted` -- the 2026-11-12 round queued a reap for a freeable row and nothing would have reported it"},
		{"fails an output shape without the line", "commands/steps/output-shape.md", freeableTabsOutputShapeMarker, "",
			"no longer mandates `freeable-tabs: rows <N> · linkable <L> · acted <M> · missing <L-M> · refused: <token>=<n>` -- the round may compute the counts and render silence"},
	}
	for _, tc := range staticCases {
		tc := tc
		ginkgo.It(tc.name, func() {
			root := b11FreeableTree()
			path := filepath.Join(root, filepath.FromSlash(tc.rel))
			data, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(strings.ReplaceAll(string(data), tc.old, tc.new)).NotTo(gomega.Equal(string(data)))
			gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(string(data), tc.old, tc.new)), 0o644)).To(gomega.Succeed())
			_, stderr, code := b11RunArgs(runFreeableTabsActed, root, nil)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stderr).To(gomega.Equal(
				"check-freeable-tabs-acted: FAIL\n  - " + path + " " + tc.wantErr + "\n"))
		})
	}

	ginkgo.It("passes the shipped tree", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, stderr, code := b11RunArgs(runFreeableTabsActed, repoRoot, nil)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})
})

var b11SWSCommands = []string{
	"commands/steps/goal-resolve.md", "commands/steps/topic-resolve.md",
	"commands/goal-drive.md", "commands/goal-status.md", "commands/goal-verify.md",
	"commands/topic-drive.md", "commands/topic-status.md", "commands/topic-verify.md",
	"commands/goal-loop.md", "commands/topic-loop.md",
}

func b11SWSTree() string {
	repoRoot, err := RepoRoot()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	root := ginkgo.GinkgoT().TempDir()
	b11CopyFile(filepath.Join(repoRoot, "docs", "subject-resolution.md"),
		filepath.Join(root, "docs", "subject-resolution.md"))
	for _, rel := range b11SWSCommands {
		b11CopyFile(filepath.Join(repoRoot, filepath.FromSlash(rel)), filepath.Join(root, filepath.FromSlash(rel)))
	}
	return root
}

const b11SWSFail = "check-subject-write-scope: FAIL\n"

var _ = ginkgo.Describe("subject-write-scope", func() {
	type swsCase struct {
		name    string
		mutate  func(root string)
		wantErr string
	}
	m := func(rel, old, new string) func(root string) {
		return func(root string) { b11Mutate(root, rel, old, new) }
	}
	two := func(a, b func(string)) func(string) {
		return func(root string) { a(root); b(root) }
	}
	cases := []swsCase{
		{"fails a writer losing its invocation",
			m("commands/steps/goal-resolve.md", "§ *Reconcile the subject's status* **now**", "§ *Reconcile the subject's status*"),
			b11SWSFail + "  - commands/steps/goal-resolve.md: the table calls it a writer, but its body carries no reconcile invocation — the rule would never fire\n  - commands/steps/goal-resolve.md: the table calls it a writer, but its body carries no reconcile invocation — the rule would never fire\n"},
		{"fails a non-writer carrying the imperative",
			m("commands/goal-status.md", "**⚠️ The subject's status is left exactly as found",
				"**⚠️ Reconcile the subject's status — a step to run, not a reference to follow.** Run § *Reconcile the subject's status* **now**, before the report.\n\n**⚠️ The subject's status is left exactly as found"),
			b11SWSFail + "  - commands/goal-status.md: the table calls it a non-writer, but its body carries the imperative reconcile invocation — the file would instruct a vault write it is not permitted to make\n"},
		{"fails a non-writer that never names the section",
			two(m("commands/goal-verify.md", "the recording block, and § *Reconcile the subject's status*.", "the recording block."),
				m("commands/goal-verify.md", "§ *Reconcile the subject's status*, which names this command and `/goal-status`", "the write-scope carve-out, which names this command and `/goal-status`")),
			b11SWSFail + "  - commands/goal-verify.md: a non-writer that never names the section — its silence reads as a missing step rather than a stated carve-out\n"},
		{"fails a removed table row",
			m("docs/subject-resolution.md", "| `/supervisor:goal-verify` | yes | **no** — holds no `Bash(vault-cli:*)` |\n", ""),
			b11SWSFail + "  - docs/subject-resolution.md: the write-scope table has 7 row(s) naming 7 distinct command(s), expected 8 of each (four per tier) — a table that does not enumerate every resolving command exactly once cannot be checked\n"},
		{"fails a duplicated table row",
			m("docs/subject-resolution.md", "| `/supervisor:goal-drive` | yes | **yes** |", "| `/supervisor:goal-loop` | yes | **yes** |"),
			b11SWSFail + "  - docs/subject-resolution.md: the write-scope table has 8 row(s) naming 7 distinct command(s), expected 8 of each (four per tier) — a table that does not enumerate every resolving command exactly once cannot be checked\n"},
		{"fails a missing command file", func(root string) {
			gomega.Expect(os.Remove(filepath.Join(root, "commands", "steps", "goal-resolve.md"))).To(gomega.Succeed())
		}, b11SWSFail + "  - commands/steps/goal-resolve.md: named in the table but missing\n  - commands/steps/goal-resolve.md: named in the table but missing\n"},
		{"fails closed on an unreadable non-writer frontmatter",
			m("commands/goal-verify.md", "---\n", "--- \n"),
			b11SWSFail + "  - commands/goal-verify.md: its frontmatter could not be read, so the table's claim about it was never checked — failing closed rather than passing vacuously\n"},
		{"fails a writer losing the paragraph marker",
			m("commands/steps/goal-resolve.md", "**⚠️ Reconcile the subject's status — a step to run, not a reference to follow.**", "**⚠️ Reconcile the subject's status.**"),
			b11SWSFail + "  - commands/steps/goal-resolve.md: carries the invocation but not the shared paragraph marker\n  - commands/steps/goal-resolve.md: carries the invocation but not the shared paragraph marker\n"},
		{"fails an unrecognised non-writer reason",
			m("docs/subject-resolution.md", "**no** — holds no `Bash(vault-cli:*)` |", "**no** — lacks the grant |"),
			b11SWSFail + "  - commands/goal-verify.md: the table calls it a non-writer, but its row does not state the reason its frontmatter implies — expected `holds no `Bash(vault-cli:*)``, since it holds no `Bash(vault-cli:*)`\n"},
		{"fails a writer missing a required grant",
			m("commands/goal-drive.md", "  - Bash(awk:*)\n", ""),
			b11SWSFail + "  - commands/goal-drive.md: the table calls it a writer, but its allowed-tools omits `Bash(awk:*)` — the section guarantees the writers are granted the binaries the rule needs, and a pipeline reaching for an ungranted one parks on an approval the command was never scoped for\n"},
		{"fails closed on an unreadable writer frontmatter",
			m("commands/goal-loop.md", "---\n", "--- \n"),
			b11SWSFail + "  - commands/goal-loop.md: the table calls it a writer, but its frontmatter could not be read, so its grants were never checked\n"},
		{"fails when the step word is missing",
			m("commands/steps/goal-resolve.md", "before the sweep", "before the pass"),
			b11SWSFail + "  - commands/steps/goal-resolve.md: its invocation paragraph carries no step word matching before the (sweep|gate)\\b — the fold never fired, so the two writers are being compared as literals\n  - commands/steps/goal-resolve.md: its invocation paragraph carries no step word matching before the (sweep|gate)\\b — the fold never fired, so the two writers are being compared as literals\n"},
		{"fails a writer paragraph losing its home",
			m("commands/steps/goal-resolve.md", "run `${CLAUDE_PLUGIN_ROOT}/docs/subject-resolution.md` § *Reconcile the subject's status*", "run § *Reconcile the subject's status*"),
			b11SWSFail + "  - commands/steps/goal-resolve.md: its invocation paragraph does not name its home (docs/subject-resolution.md) — the writers' paragraphs matching is not enough if they both stopped pointing at the rule\n  - commands/steps/goal-resolve.md: its invocation paragraph does not name its home (docs/subject-resolution.md) — the writers' paragraphs matching is not enough if they both stopped pointing at the rule\n"},
		{"fails a non-writer row reworded to the other reason",
			m("docs/subject-resolution.md", "**no** — holds no `Bash(vault-cli:*)` |", "**no** — read-only by its own contract |"),
			b11SWSFail + "  - commands/goal-verify.md: the table calls it a non-writer, but its row does not state the reason its frontmatter implies — expected `holds no `Bash(vault-cli:*)``, since it holds no `Bash(vault-cli:*)`\n"},
		{"fails a table demoted to one writer",
			m("docs/subject-resolution.md", "| `/supervisor:goal-drive` | yes | **yes** |", "| `/supervisor:goal-drive` | yes | **no** — read-only by its own contract |"),
			b11SWSFail + "  - docs/subject-resolution.md: the write-scope table names 3 writer(s), expected 4 (one loop and one drive per tier) — the cross-copy paragraph comparison is gated on more than one, so fewer means it compares nothing while this run reports green\n  - commands/steps/goal-resolve.md: the table calls it a non-writer, but its body carries the imperative reconcile invocation — the file would instruct a vault write it is not permitted to make\n"},
		{"fails a non-writer regaining the grant",
			m("commands/goal-verify.md", "  - Bash(find:*)", "  - Bash(vault-cli:*)\n  - Bash(find:*)"),
			b11SWSFail + "  - commands/goal-verify.md: the table calls it a non-writer, but its row does not state the reason its frontmatter implies — expected `read-only by its own contract`, since it holds `Bash(vault-cli:*)`\n"},
	}

	ginkgo.It("passes the shipped tree", func() {
		root := b11SWSTree()
		stdout, stderr, code := b11RunArgs(runSubjectWriteScope, root, nil)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(stdout).To(gomega.Equal(
			"subject-write-scope ok: the table names 8 command(s), 2 writer(s) carry the invocation, " +
				"the rest carry a stated carve-out, and the writers' paragraphs match outside the step slot\n"))
	})

	for _, tc := range cases {
		tc := tc
		ginkgo.It(tc.name, func() {
			root := b11SWSTree()
			tc.mutate(root)
			stdout, stderr, code := b11RunArgs(runSubjectWriteScope, root, nil)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stdout).To(gomega.BeEmpty())
			gomega.Expect(stderr).To(gomega.Equal(tc.wantErr))
		})
	}

	ginkgo.It("passes the shipped repo", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, stderr, code := b11RunArgs(runSubjectWriteScope, repoRoot, nil)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})
})
