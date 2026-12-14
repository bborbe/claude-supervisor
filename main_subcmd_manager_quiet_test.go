// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
	"github.com/bborbe/claude-supervisor/pkg/sweepgatetest"
)

// The parity fixture: `testdata/managerquiet/fixtures.json`, captured from
// `scripts/manager-quiet.py` by `testdata/managerquiet/capture.py` before the
// port. Each row carries the argv the capture used and the stdout / stderr /
// exit code it recorded; this test rebuilds the same synthetic vault, replays
// the same warm ticks, and asserts all three byte-identically.
type managerQuietCase struct {
	Name   string   `json:"name"`
	Tasks  []string `json:"tasks"`
	Extra  []string `json:"extra"`
	Warm   int      `json:"warm"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// fixtureGoal and fixtureToday are `capture.py`'s GOAL and TODAY, verbatim.
const (
	fixtureGoal  = "Fixture Goal"
	fixtureToday = "2026-12-15"
)

// fixtureGoalPage is `capture.py`'s GOAL_PAGE, verbatim.
const fixtureGoalPage = `---
page_type: goal
status: in_progress
---
Tags: [[Goal]]

## Tasks
- [ ] [[Fixture Runnable]]
- [ ] [[Fixture Deferred]]
- [ ] [[Fixture Terminal]]
- [ ] [[Fixture Blocked]]
`

// fixtureTasks is `capture.py`'s TASKS map, verbatim. One task per row kind:
// `defer_date` is in the future so the row is quiet; the blocker task is named
// but absent, which is what makes `blocked_by` resolve.
var fixtureTasks = map[string]string{
	"Fixture Runnable": `---
page_type: task
status: in_progress
phase: execution
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A runnable row.
`,
	"Fixture Deferred": `---
page_type: task
status: in_progress
phase: execution
defer_date: "2026-12-20"
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row parked on a future date.
`,
	"Fixture Terminal": `---
page_type: task
status: completed
phase: done
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A closed row.
`,
	"Fixture Blocked": `---
page_type: task
status: in_progress
phase: execution
blocked_by:
    - '[[Fixture Absent Blocker]]'
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row waiting on something that does not exist.
`,
}

func loadManagerQuietCases() []managerQuietCase {
	body, err := os.ReadFile(filepath.Join("testdata", "managerquiet", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []managerQuietCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// buildFixtureVault materialises a vault holding exactly `taskNames`, plus the
// goal page — `capture.py`'s `build()`.
func buildFixtureVault(root string, taskNames []string) string {
	vault := filepath.Join(root, "vault")
	gomega.Expect(os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(
		filepath.Join(vault, "24 Goals", fixtureGoal+".md"),
		[]byte(fixtureGoalPage), 0o600,
	)).To(gomega.Succeed())
	for _, name := range taskNames {
		body, ok := fixtureTasks[name]
		gomega.Expect(ok).To(gomega.BeTrue(), "unknown fixture task %q", name)
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "25 Tasks", name+".md"), []byte(body), 0o600,
		)).To(gomega.Succeed())
	}
	return vault
}

// runFixtureCase replays one captured case and returns its (stdout, stderr, exit).
func runFixtureCase(test managerQuietCase) (string, string, int) {
	root := ginkgo.GinkgoT().TempDir()
	vault := buildFixtureVault(root, test.Tasks)
	state := filepath.Join(root, "state")
	gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())

	base := []string{"--subject", fixtureGoal, "--vault", vault, "--state-dir", state}
	tail := test.Extra
	if len(tail) == 0 {
		tail = []string{"--today", fixtureToday}
	}
	for range test.Warm {
		// Warm ticks RECORD the quiet counter; their output is not captured.
		var sinkOut, sinkErr bytes.Buffer
		runManagerQuiet(append(append(append([]string{}, base...), tail...)),
			&sinkOut, &sinkErr)
	}

	argv := append([]string{}, base...)
	argv = append(argv, "--read-only")
	argv = append(argv, tail...)
	var out, errOut bytes.Buffer
	code := runManagerQuiet(argv, &out, &errOut)
	// The temp path varies per run; normalise it out so the comparison is on the
	// message, not on where the fixture happened to land.
	return out.String(), strings.ReplaceAll(errOut.String(), root, "<tmp>"), code
}

// pinLiveWorkers replaces the live-worker reader with one that reports a
// READABLE, EMPTY ledger — the state the capture recorded for the
// `self-close-terminal` case.
//
// It is a seam rather than a fixture field because the count comes from outside
// the vault and the state dir: the Python capture inherited whatever ledger the
// machine held, and `self-close` is only reachable when that read SUCCEEDS and
// returns zero. An unreadable read is the different verdict `stood-down`.
func pinLiveWorkers() {
	// ⚠️ The capture inherited the ambient environment, which carried a session
	// id — and `_live_workers_of_this_session()` returns None when there is none,
	// so the `self-close` case is only reachable WITH one. CI has no
	// `CLAUDE_CODE_SESSION_ID`, so without this the case reads `stood-down` there
	// and passes locally only because the developer's shell had the var.
	ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "fixture-session")
	liveWorkerListerFor = func() managerliveness.LiveWorkerLister {
		return pinnedLiveWorkerLister{}
	}
	// The fixture vault is a temp directory with no index, so the two read seams
	// point at disk. `DiskSubjectSource` / `DiskTaskSource` parse with sweepgate's
	// own readers, so this compares the port against the fixture rather than
	// against a second opinion about what a task page is.
	sourcesFor = func() (sweepgate.SubjectSource, sweepgate.TaskSource) {
		return sweepgatetest.DiskSubjectSource{}, sweepgatetest.DiskTaskSource{}
	}
}

type pinnedLiveWorkerLister struct{}

func (pinnedLiveWorkerLister) LiveWorkers(
	context.Context, string,
) ([]string, bool) {
	return []string{}, true
}

var _ = ginkgo.Describe("manager-quiet subcommand", func() {
	ginkgo.BeforeEach(func() {
		pinLiveWorkers()
	})

	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("manager-quiet"))
	})

	ginkgo.It("exits 0 on --help", func() {
		// SC1's first clause. `flag.ContinueOnError` returns flag.ErrHelp from
		// Parse, and folding that into the unreadable arm (2) would make `--help`
		// indistinguishable from a bad vault — and would diverge from the Python,
		// whose argparse exits 0.
		var out, errOut bytes.Buffer
		gomega.Expect(runManagerQuiet([]string{"--help"}, &out, &errOut)).To(gomega.Equal(0))
		// argparse prints help to STDOUT; `flag` writes usage to the set's output,
		// which defaults to stderr. A caller capturing stdout would see nothing.
		gomega.Expect(out.String()).To(gomega.ContainSubstring("manager-quiet"))
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("reproduces every captured case byte for byte", func() {
		for _, test := range loadManagerQuietCases() {
			stdout, stderr, code := runFixtureCase(test)
			gomega.Expect(stdout).To(gomega.Equal(test.Stdout),
				"case %q stdout", test.Name)
			gomega.Expect(stderr).To(gomega.Equal(test.Stderr),
				"case %q stderr", test.Name)
			gomega.Expect(code).To(gomega.Equal(test.Exit),
				"case %q exit", test.Name)
		}
	})

	ginkgo.It("captures verdicts that actually disagree", func() {
		// A fixture where every case returns `armed` is decoration, not evidence.
		// The verdict is state-dependent, so the two warm ticks are what make the
		// disagreement reachable at all.
		verdicts := map[string]bool{}
		for _, test := range loadManagerQuietCases() {
			stdout, _, _ := runFixtureCase(test)
			verdicts[strings.SplitN(stdout, "\t", 2)[0]] = true
		}
		gomega.Expect(verdicts).To(gomega.HaveKey("armed"))
		gomega.Expect(len(verdicts)).To(gomega.BeNumerically(">", 1),
			"every case returned the same verdict: %v", verdicts)
	})

	ginkgo.It("answers stood-down, not self-close, when the live count is unreadable", func() {
		// `self-close` (live count reads zero) and `stood-down` (live count
		// unreadable) are different verdicts, and the unreadable arm must never
		// close a session that still has workers.
		liveWorkerListerFor = func() managerliveness.LiveWorkerLister {
			return unreadableLiveWorkerLister{}
		}
		for _, test := range loadManagerQuietCases() {
			if test.Name != "self-close-terminal" {
				continue
			}
			stdout, _, _ := runFixtureCase(test)
			gomega.Expect(stdout).To(gomega.HavePrefix("stood-down\t"),
				"an unreadable count must not self-close")
		}
	})

	ginkgo.It("counts a second read of the same tick as inert", func() {
		// The fixture has no cadence file, so it never exercises tick dedupe — the
		// one place the Python's filename was stale. manager-liveness writes
		// `<branch>--<slug>.cadence`; reading the flat legacy name means the mtime
		// never matches and every read counts as a new tick, standing a subject
		// down early.
		root := ginkgo.GinkgoT().TempDir()
		vault := buildFixtureVault(root, []string{"Fixture Deferred"})
		state := filepath.Join(root, "state")
		gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(state, "goal--fixture-goal.cadence"), []byte("900\n"), 0o600,
		)).To(gomega.Succeed())

		base := []string{
			"--subject", fixtureGoal, "--vault", vault,
			"--state-dir", state, "--today", fixtureToday,
		}
		var out, errOut bytes.Buffer
		gomega.Expect(runManagerQuiet(base, &out, &errOut)).To(gomega.Equal(0))
		first := out.String()

		out.Reset()
		errOut.Reset()
		gomega.Expect(runManagerQuiet(base, &out, &errOut)).To(gomega.Equal(0))
		second := out.String()

		gomega.Expect(first).To(gomega.HavePrefix("armed\t0\t1\t1\n"),
			"first tick of a quiet subject counts 1")
		gomega.Expect(second).To(gomega.Equal(first),
			"a second read of the SAME tick must not advance the counter")
	})

	ginkgo.It("turns sleep-until into armed when the subject page is exempt", func() {
		// The fixture goal page carries no `quiet_check_exempt`, so the marker path
		// had no spec at all. With the marker set, a date-gated subject must stay
		// `armed` rather than `sleep-until`, and the reason is echoed verbatim.
		root := ginkgo.GinkgoT().TempDir()
		vault := buildFixtureVault(root, []string{"Fixture Deferred"})
		state := filepath.Join(root, "state")
		gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())
		exemptGoal := strings.Replace(fixtureGoalPage,
			"status: in_progress",
			"status: in_progress\nquiet_check_exempt: \"wake-counted\"", 1)
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "24 Goals", fixtureGoal+".md"),
			[]byte(exemptGoal), 0o600,
		)).To(gomega.Succeed())

		base := []string{
			"--subject", fixtureGoal, "--vault", vault,
			"--state-dir", state, "--today", fixtureToday,
		}
		for range 2 {
			var sinkOut, sinkErr bytes.Buffer
			gomega.Expect(runManagerQuiet(base, &sinkOut, &sinkErr)).To(gomega.Equal(0))
		}
		var out, errOut bytes.Buffer
		gomega.Expect(runManagerQuiet(base, &out, &errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.HavePrefix("armed\t"),
			"an exempt subject must not sleep")
		gomega.Expect(out.String()).To(gomega.ContainSubstring(
			"Exempt: quiet_check_exempt — wake-counted"))
	})

	ginkgo.It("refuses a trailing positional instead of silently dropping later flags", func() {
		// `flag.Parse` stops at the first non-flag argument, so `… stray
		// --read-only` would drop `--read-only` and take a RECORDING tick —
		// writing the counter the caller meant only to read. argparse refuses the
		// same invocation with exit 2.
		root := ginkgo.GinkgoT().TempDir()
		vault := buildFixtureVault(root, []string{"Fixture Runnable"})
		state := filepath.Join(root, "state")
		gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())

		var out, errOut bytes.Buffer
		code := runManagerQuiet([]string{
			"--subject", fixtureGoal, "--vault", vault, "--state-dir", state,
			"stray", "--read-only",
		}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("unrecognized arguments"))
		after, ok := snapshotDir(state)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(after).To(gomega.BeEmpty(),
			"a refused invocation must not write the counter")
	})

	ginkgo.It("writes no state on a --read-only tick", func() {
		// SC1's contract: `pane-wake.py` reads with `--read-only`, and a read that
		// advanced the stand-down counter would stand a live manager down two wake
		// ticks after it last looked. Parity alone cannot catch that — the captured
		// cases assert stdout/stderr/exit, and a port that wrote state on every tick
		// would reproduce all five.
		//
		// The evidence is a NEGATIVE one, so it is taken twice: the state dir must be
		// identical across a read-only tick, and it must be non-empty first, or an
		// empty dir would satisfy "unchanged" while proving nothing.
		root := ginkgo.GinkgoT().TempDir()
		vault := buildFixtureVault(root, []string{"Fixture Deferred"})
		state := filepath.Join(root, "state")
		gomega.Expect(os.MkdirAll(state, 0o750)).To(gomega.Succeed())

		base := []string{
			"--subject", fixtureGoal, "--vault", vault,
			"--state-dir", state, "--today", fixtureToday,
		}
		var out, errOut bytes.Buffer
		gomega.Expect(runManagerQuiet(base, &out, &errOut)).To(gomega.Equal(0))

		before, ok := snapshotDir(state)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(before).NotTo(gomega.BeEmpty(),
			"a recording tick must have written the counter, else the negative is vacuous")

		readOnly := append(append([]string{}, base...), "--read-only")
		out.Reset()
		errOut.Reset()
		gomega.Expect(runManagerQuiet(readOnly, &out, &errOut)).To(gomega.Equal(0))

		after, ok := snapshotDir(state)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(after).To(gomega.Equal(before),
			"a --read-only tick must not write the state dir")
	})
})

// snapshotDir maps every file under dir to its bytes, so a tick that rewrites a
// counter with the same value is still detected as a write.
func snapshotDir(dir string) (map[string]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, false
		}
		out[entry.Name()] = string(body)
	}
	return out, true
}

type unreadableLiveWorkerLister struct{}

func (unreadableLiveWorkerLister) LiveWorkers(context.Context, string) ([]string, bool) {
	return nil, false
}
