// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const b12Start = "2026-11-30T17:43:34Z"

// b12At renders a stamp `seconds` after b12Start, in UTC.
func b12At(seconds int) string {
	base, err := time.Parse(time.RFC3339, b12Start)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return base.Add(time.Duration(seconds) * time.Second).Format("2006-01-02T15:04:05-07:00")
}

// b12Std builds the arguments a leg would pass, with named overrides.
func b12Std(kv ...string) []string {
	values := map[string]string{
		"started-at": b12Start,
		"swept":      "14",
		"total":      "14",
		"now":        b12At(60),
	}
	for i := 0; i+1 < len(kv); i += 2 {
		values[kv[i]] = kv[i+1]
	}
	args := []string{}
	for _, key := range []string{"started-at", "swept", "total", "now", "budget-seconds", "dispatch-seconds"} {
		if value, ok := values[key]; ok {
			args = append(args, "--"+key, value)
		}
	}
	return args
}

var _ = ginkgo.Describe("topic-sweep-budget static", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "agents/topic-drive-act.md",
			"Step 1 reads `claude-wrapper check topic-sweep-budget --value` before dispatching.\n\n"+
				"The bound is the `topicSweepBudgetDefaultSeconds` constant in "+
				"`pkg/check/topic_sweep_budget_value.go`, read through "+
				"`claude-wrapper check topic-sweep-budget --value`.\n\n"+
				"Then dispatch one `supervisor:goal-sweep-reader` per goal.\n\n"+
				"Every branch survives: CONTINUE, TERMINAL: and REFUSED.\n\n"+
				"Pass --dispatch-seconds <n>.\n\n"+
				"Sweep\n  dispatched=3 verdict=CONTINUE\n\n"+
				"Not swept (budget)\n  overshoot=12 last-dispatch=340\n")
	})

	ginkgo.It("passes when the clause wires the command and restates no value", func() {
		stdout, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"topic-sweep-budget ok: `check topic-sweep-budget --value` is the bound's one home, " +
				"agents/topic-drive-act.md names it 2 time(s) before the dispatch, all 3 branch " +
				"tokens survive, it passes --dispatch-seconds, its output carries " +
				"overshoot=/last-dispatch=, and the bound's value is stated nowhere in the prose\n"))
	})

	ginkgo.It("fails when the Python script is still present", func() {
		writeFixture(root, "scripts/topic-sweep-budget.py", "DEFAULT_BUDGET_SECONDS = 600\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("still runs the Python tool"))
	})

	ginkgo.It("fails when the bound's value is restated in the prose", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"`claude-wrapper check topic-sweep-budget --value` bounds the sweep at 600 seconds.\n"+
				"`check topic-sweep-budget` CONTINUE TERMINAL: REFUSED.\n"+
				"`supervisor:goal-sweep-reader` --dispatch-seconds\n"+
				"Sweep\nNot swept (budget)\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the bound's value `600` appears in agents/topic-drive-act.md"))
	})

	ginkgo.It("fails when the verdict read comes after the dispatch", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"Dispatch one `supervisor:goal-sweep-reader`, then read "+
				"`claude-wrapper check topic-sweep-budget --value`.\n"+
				"`check topic-sweep-budget` CONTINUE TERMINAL: REFUSED --dispatch-seconds\n"+
				"Sweep\nNot swept (budget)\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("BEFORE it names"))
	})

	ginkgo.It("fails when the output format drops a header", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"`claude-wrapper check topic-sweep-budget --value` then `check topic-sweep-budget` then "+
				"`supervisor:goal-sweep-reader` CONTINUE TERMINAL: REFUSED --dispatch-seconds\n"+
				"Sweep\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("Not swept (budget)` header"))
	})

	ginkgo.It("fails when the command is named fewer than twice", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"`claude-wrapper check topic-sweep-budget --value` CONTINUE TERMINAL: REFUSED "+
				"--dispatch-seconds `supervisor:goal-sweep-reader`\n"+
				"Sweep\nNot swept (budget)\novershoot=1 last-dispatch=2\n")
		_, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("fewer than the 2"))
	})
})

var _ = ginkgo.Describe("topic-sweep-budget --value", func() {
	b12Run := func(args []string) (string, string, int) {
		var stdout, stderr strings.Builder
		full := append([]string{"--value"}, args...)
		code := runTopicSweepBudget(ginkgo.GinkgoT().TempDir(), full, &stdout, &stderr)
		return stdout.String(), stderr.String(), code
	}
	b12RefusedHint := "  a refused read is not a measurement: take neither the CONTINUE nor the " +
		"TERMINAL branch on it\n"

	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"continues below the bound", b12Std("swept", "3"), 0,
			"CONTINUE elapsed=60s remaining=540s swept=3/14\n", ""},
		{"continues one second under the bound", b12Std("now", b12At(599)), 0,
			"CONTINUE elapsed=599s remaining=1s swept=14/14\n", ""},
		{"stops at the bound", b12Std("now", b12At(600)), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 600s >= budget 600s; overshoot=0s last-dispatch=none; swept 14/14 goals, 0 left unswept: none named -- reported as a failure, never a hold\n", ""},
		{"stops past the bound", b12Std("now", b12At(1100)), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 1100s >= budget 600s; overshoot=500s last-dispatch=none; swept 14/14 goals, 0 left unswept: none named -- reported as a failure, never a hold\n", ""},
		{"names the remainder", append(b12Std("now", b12At(1000), "swept", "2", "total", "3"), "--remaining", "Move the Tick"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 1000s >= budget 600s; overshoot=400s last-dispatch=none; swept 2/3 goals, 1 left unswept: Move the Tick -- reported as a failure, never a hold\n", ""},
		{"names every remaining goal", append(b12Std("now", b12At(600), "swept", "1", "total", "3"), "--remaining", "An Observed Defect", "--remaining", "A2A k8s"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 600s >= budget 600s; overshoot=0s last-dispatch=none; swept 1/3 goals, 2 left unswept: An Observed Defect, A2A k8s -- reported as a failure, never a hold\n", ""},
		{"refuses a remainder with no names", b12Std("now", b12At(600), "swept", "3"), 2, "",
			"topic-sweep-budget: REFUSED -- 11 goal(s) left unswept but 0 `--remaining` name(s) given; pass exactly one per unswept goal, and none when none are left (a name count that does not match the remainder hides goals while the count stays correct)\n"},
		{"stops cleanly with no remainder", b12Std("now", b12At(600), "swept", "14"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 600s >= budget 600s; overshoot=0s last-dispatch=none; swept 14/14 goals, 0 left unswept: none named -- reported as a failure, never a hold\n", ""},
		{"refuses an under-reported remainder", append(b12Std("now", b12At(600), "swept", "3"), "--remaining", "An Observed Defect"), 2, "",
			"topic-sweep-budget: REFUSED -- 11 goal(s) left unswept but 1 `--remaining` name(s) given; pass exactly one per unswept goal, and none when none are left (a name count that does not match the remainder hides goals while the count stays correct)\n"},
		{"refuses a zero budget", b12Std("now", b12At(0), "budget-seconds", "0"), 2, "",
			"topic-sweep-budget: REFUSED -- --budget-seconds must be positive: 0\n" + b12RefusedHint},
		{"a custom budget moves the boundary", b12Std("now", b12At(120), "budget-seconds", "60"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 120s >= budget 60s; overshoot=60s last-dispatch=none; swept 14/14 goals, 0 left unswept: none named -- reported as a failure, never a hold\n", ""},
		{"a dispatch that would cross the bound is terminal", append(b12Std("now", b12At(500), "swept", "1", "total", "3", "dispatch-seconds", "200"), "--remaining", "A", "--remaining", "B"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 500s + last dispatch 200s >= budget 600s; overshoot=0s last-dispatch=200s; swept 1/3 goals, 2 left unswept: A, B -- reported as a failure, never a hold\n", ""},
		{"a dispatch that fits continues", b12Std("now", b12At(300), "swept", "1", "total", "3", "dispatch-seconds", "200"), 0,
			"CONTINUE elapsed=300s remaining=300s swept=1/3\n", ""},
		{"the first dispatch crossing the budget stops the loop", append(b12Std("now", b12At(700), "swept", "1", "total", "3"), "--remaining", "A", "--remaining", "B"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 700s >= budget 600s; overshoot=100s last-dispatch=none; swept 1/3 goals, 2 left unswept: A, B -- reported as a failure, never a hold\n", ""},
		{"an absent total renders a question mark", []string{"--started-at", b12Start, "--now", b12At(60)}, 0,
			"CONTINUE elapsed=60s remaining=540s swept=0/?\n", ""},
		{"the remainder never goes negative", b12Std("now", b12At(1000), "swept", "99"), 3,
			"TERMINAL: topic sweep budget exhausted -- elapsed 1000s >= budget 600s; overshoot=400s last-dispatch=none; swept 99/14 goals, 0 left unswept: none named -- reported as a failure, never a hold\n", ""},
		{"refuses an unparseable start", []string{"--started-at", "yesterday", "--now", b12At(10)}, 2, "",
			"topic-sweep-budget: REFUSED -- --started-at is not an ISO8601 timestamp: 'yesterday'\n" + b12RefusedHint},
		{"refuses a future start", []string{"--started-at", b12Start, "--now", b12At(-3600)}, 2, "",
			"topic-sweep-budget: REFUSED -- --started-at is 3600s in the future (clock skew, or the wrong stamp); an unreadable elapsed time is not a budget verdict\n"},
		{"refuses a negative budget", b12Std("now", b12At(10), "budget-seconds", "-5"), 2, "",
			"topic-sweep-budget: REFUSED -- --budget-seconds must be positive: -5\n" + b12RefusedHint},
		{"refuses a negative swept count", b12Std("now", b12At(10), "swept", "-1"), 2, "",
			"topic-sweep-budget: REFUSED -- --swept is negative: -1\n" + b12RefusedHint},
		{"refuses a negative total", b12Std("now", b12At(10), "total", "-1"), 2, "",
			"topic-sweep-budget: REFUSED -- --total is negative: -1\n" + b12RefusedHint},
		{"refuses a non-integer count", b12Std("now", b12At(10), "swept", "three"), 2, "",
			"topic-sweep-budget: REFUSED -- --swept is not an integer: 'three'\n" + b12RefusedHint},
		{"refuses a negative dispatch duration", append(b12Std("now", b12At(10)), "--dispatch-seconds", "-5"), 2, "",
			"topic-sweep-budget: REFUSED -- --dispatch-seconds is negative: -5\n" + b12RefusedHint},
		{"refuses a non-integer dispatch duration", append(b12Std("now", b12At(10)), "--dispatch-seconds", "slow"), 2, "",
			"topic-sweep-budget: REFUSED -- --dispatch-seconds is not an integer: 'slow'\n" + b12RefusedHint},
	}

	for _, tc := range cases {
		tc := tc
		ginkgo.It(tc.name, func() {
			stdout, stderr, code := b12Run(tc.args)
			gomega.Expect(code).To(gomega.Equal(tc.wantCode), stdout+stderr)
			gomega.Expect(stdout).To(gomega.Equal(tc.wantStdout))
			gomega.Expect(stderr).To(gomega.Equal(tc.wantStderr))
		})
	}

	ginkgo.It("refuses a missing start", func() {
		stdout, stderr, code := b12Run([]string{"--now", b12At(10)})
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("REFUSED"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--started-at"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		stdout, stderr, code := b12Run(append(b12Std("now", b12At(10)), "--nope", "1"))
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized argument"))
	})

	ginkgo.It("reads a naive stamp as local time", func() {
		base, err := time.Parse(time.RFC3339, b12Start)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		naive := base.Local().Format("2006-01-02T15:04:05")
		stdout, stderr, code := b12Run([]string{"--started-at", naive, "--now", b12At(10)})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("CONTINUE "))
	})

	ginkgo.It("uses the documented default budget", func() {
		gomega.Expect(topicSweepBudgetDefaultSeconds).To(gomega.Equal(600))
		_, _, code := b12Run(b12Std("now", b12At(600)))
		gomega.Expect(code).To(gomega.Equal(3))
		_, _, code = b12Run(b12Std("now", b12At(599)))
		gomega.Expect(code).To(gomega.Equal(0))
	})
})

var _ = ginkgo.Describe("topic-sweep-budget rootless tool mode", func() {
	ginkgo.It("exempts only the topic-sweep-budget --value mode from the repository root", func() {
		gomega.Expect(rootlessInvocation([]string{"topic-sweep-budget", "--value"})).To(gomega.BeTrue())
		gomega.Expect(rootlessInvocation([]string{"topic-sweep-budget",
			"--value", "--started-at", "x"})).To(gomega.BeTrue())
		gomega.Expect(rootlessInvocation([]string{"topic-sweep-budget"})).To(gomega.BeFalse())
		gomega.Expect(rootlessInvocation([]string{"topic-sweep-budget", "--started-at", "x"})).To(gomega.BeFalse())
		gomega.Expect(rootlessInvocation([]string{"budget", "--value"})).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("batch-7a checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes topic-sweep-budget", func() {
		stdout, stderr, code := runCheck(runTopicSweepBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring(
			"topic-sweep-budget ok: `check topic-sweep-budget --value` is the bound's one home"))
	})

	ginkgo.It("has no scripts/topic-sweep-budget.py left to run", func() {
		_, err := os.Stat(filepath.Join(root, "scripts", "topic-sweep-budget.py"))
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})
})
