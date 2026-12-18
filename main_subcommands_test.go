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
	"sort"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// stampCheckFixtureLister serves the fixture's task pages as typed vault-api
// rows, so the captured stamp-check runs read the same values through the
// client the production command uses.
type stampCheckFixtureLister struct {
	rows []pkg.VaultAPIRow
}

func (l stampCheckFixtureLister) ListVault(
	context.Context, string, string,
) ([]pkg.VaultAPIRow, error) {
	return l.rows, nil
}

func (l stampCheckFixtureLister) Page(
	context.Context, string, string, string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

// stampRowsFromTree projects the captured fixture's task pages onto typed rows.
func stampRowsFromTree(tree map[string]string) []pkg.VaultAPIRow {
	names := make([]string, 0, len(tree))
	for name := range tree {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]pkg.VaultAPIRow, 0, len(names))
	for _, name := range names {
		row := pkg.VaultAPIRow{Title: strings.TrimSuffix(name, ".md"), Path: "tasks/" + name}
		inMetrics := false
		for _, line := range strings.Split(tree[name], "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "claude_session_id:"):
				row.SessionID = strings.Trim(
					strings.TrimSpace(strings.TrimPrefix(line, "claude_session_id:")), `"'`)
				inMetrics = false
			case strings.HasPrefix(line, "status:"):
				row.Status = strings.Trim(
					strings.TrimSpace(strings.TrimPrefix(line, "status:")), `"'`)
				inMetrics = false
			case strings.HasPrefix(trimmed, "metrics_sessions:"):
				inMetrics = true
			case inMetrics && strings.HasPrefix(trimmed, "- session_id:"):
				value := strings.TrimSpace(strings.TrimPrefix(trimmed, "- session_id:"))
				row.MetricsSessions = append(row.MetricsSessions, strings.Trim(value, `"'`))
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Parity tests for the `claude-wrapper <name>` helpers against fixtures captured
// from the Python before it was deleted (`testdata/cmdhelpers/capture.py`). The
// oracle is the Python's own output; these tests never regenerate the expectation
// from the Go's, which would make the comparison self-referential.

// recordedRun is one captured invocation's observable surface.
type recordedRun struct {
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// loadFixture decodes one fixture file.
func loadFixture(name string, target interface{}) {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(json.Unmarshal(body, target)).To(gomega.Succeed())
}

// assertRun compares one invocation's output and exit code with the fixture.
func assertRun(label string, want recordedRun, stdout, stderr string, exit int) {
	ginkgo.GinkgoHelper()
	gomega.Expect(exit).To(gomega.Equal(want.Exit), label+": exit (stderr: "+stderr+")")
	gomega.Expect(stdout).To(gomega.Equal(want.Stdout), label+": stdout")
	if want.Stderr == "" {
		gomega.Expect(stderr).To(gomega.BeEmpty(), label+": unexpected stderr")
		return
	}
	gomega.Expect(stderr).To(gomega.Equal(want.Stderr), label+": stderr")
}

// materialise writes a captured file tree under root.
func materialise(root string, tree map[string]string) {
	for relative, body := range tree {
		path := filepath.Join(root, relative)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	}
}

var _ = ginkgo.Describe("command helper parity", func() {
	ginkgo.It("closure-name-safe matches the captured Python output", func() {
		var cases []recordedRun
		loadFixture("closure_name_safe.json", &cases)
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, want := range cases {
			var stdout, stderr bytes.Buffer
			exit := runClosureNameSafe([]string{want.Args[0]}, &stdout, &stderr)
			assertRun("closure-name-safe "+want.Args[0], want, stdout.String(), stderr.String(), exit)
		}
	})

	ginkgo.It("pane-less-report counts rounds and resets on a pane", func() {
		var fixture struct {
			Rounds     []recordedRun `json:"rounds"`
			FinalState struct {
				Count int `json:"count"`
			} `json:"final_state"`
		}
		loadFixture("pane_less_report.json", &fixture)
		root := ginkgo.GinkgoT().TempDir()
		for index, want := range fixture.Rounds {
			args := make([]string, len(want.Args))
			for position, arg := range want.Args {
				if arg == "<DIR>/pane-less-state" {
					args[position] = filepath.Join(root, "pane-less-state")
					continue
				}
				args[position] = arg
			}
			var stdout, stderr bytes.Buffer
			exit := runPaneLessReport(args, &stdout, &stderr)
			assertRun("pane-less-report round "+strconv.Itoa(index+1),
				want, stdout.String(), stderr.String(), exit)
		}
		body, err := os.ReadFile(filepath.Join(root, "pane-less-state", "sess-1.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var state struct {
			Count int `json:"count"`
		}
		gomega.Expect(json.Unmarshal(body, &state)).To(gomega.Succeed())
		gomega.Expect(state.Count).To(gomega.Equal(fixture.FinalState.Count))
	})

	ginkgo.It("stamp-check matches the captured report, document and error exits", func() {
		var fixture struct {
			Tree     map[string]string `json:"tree"`
			TreeRoot string            `json:"tree_root"`
			Text     recordedRun       `json:"text"`
			JSON     recordedRun       `json:"json"`
			Missing  recordedRun       `json:"missing"`
			Empty    recordedRun       `json:"empty"`
		}
		loadFixture("stamp_check.json", &fixture)
		root := ginkgo.GinkgoT().TempDir()
		materialise(filepath.Join(root, fixture.TreeRoot), fixture.Tree)
		gomega.Expect(os.MkdirAll(filepath.Join(root, "empty-tasks"), 0o750)).To(gomega.Succeed())
		rows := stampRowsFromTree(fixture.Tree)
		originalLister := stampCheckLister
		ginkgo.DeferCleanup(func() { stampCheckLister = originalLister })
		originalVaultName := stampCheckVaultName
		ginkgo.DeferCleanup(func() { stampCheckVaultName = originalVaultName })
		stampCheckVaultName = func(context.Context, string) (string, error) {
			return "private-personal", nil
		}

		for _, test := range []struct {
			label string
			want  recordedRun
			rows  []pkg.VaultAPIRow
		}{
			{"text", fixture.Text, rows},
			{"json", fixture.JSON, rows},
			{"missing", fixture.Missing, rows},
			{"empty", fixture.Empty, nil},
		} {
			testRows := test.rows
			stampCheckLister = func() pkg.VaultScopedTaskLister {
				return stampCheckFixtureLister{rows: testRows}
			}
			var stdout, stderr bytes.Buffer
			exit := runStampCheck(substitute(test.want.Args, root), &stdout, &stderr)
			assertRun("stamp-check "+test.label, test.want, stdout.String(),
				strings.ReplaceAll(stderr.String(), root, "<DIR>"), exit)
		}
	})

	ginkgo.It("wake-misses matches the captured scan", func() {
		var fixture struct {
			recordedRun
			Tree        map[string]string `json:"tree"`
			NowEpoch    float64           `json:"now_epoch"`
			MaxAgeHours float64           `json:"max_age_hours"`
			StateSubdir string            `json:"state_subdir"`
		}
		loadFixture("wake_misses.json", &fixture)
		root := ginkgo.GinkgoT().TempDir()
		materialise(filepath.Join(root, fixture.StateSubdir), fixture.Tree)

		var stdout, stderr bytes.Buffer
		exit := runWakeMisses(substitute(fixture.Args, root), &stdout, &stderr)
		assertRun("wake-misses", fixture.recordedRun, stdout.String(), stderr.String(), exit)
	})

	ginkgo.It("undriven-plan matches the captured decision for every branch", func() {
		var cases map[string]struct {
			Payload json.RawMessage `json:"payload"`
			Run     recordedRun     `json:"run"`
		}
		loadFixture("undriven_plan.json", &cases)
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for name, test := range cases {
			var stdout, stderr bytes.Buffer
			exit := runUndrivenPlan([]string{"decide"}, bytes.NewReader(test.Payload), &stdout, &stderr)
			// A malformed-entry refusal names a Python exception class in the capture; the
			// Go names the shape it refused. Both are exit 2 with no stdout, so the shared
			// prefix is the parity that matters.
			if strings.HasPrefix(test.Run.Stderr, "undriven-plan: malformed payload entry") {
				gomega.Expect(stderr.String()).To(gomega.HavePrefix(
					"undriven-plan: malformed payload entry"), name)
				test.Run.Stderr = stderr.String()
			}
			assertRun("undriven-plan "+name, test.Run, stdout.String(), stderr.String(), exit)
		}
	})
})

// substitute replaces the fixture's `<DIR>` placeholder with the test's root.
func substitute(args []string, root string) []string {
	out := make([]string, len(args))
	for index, arg := range args {
		out[index] = strings.ReplaceAll(arg, "<DIR>", root)
	}
	return out
}

var _ = ginkgo.Describe("subcommand dispatch", func() {
	ginkgo.It("registers this batch's helpers", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElements(
			"closure-name-safe", "pane-less-report", "stamp-check", "undriven-plan", "wake-misses",
		))
	})

	ginkgo.It("dispatches only registered names, and never a flag", func() {
		_, handled := dispatchSubcommand([]string{"claude-wrapper", "--listen", "x"})
		gomega.Expect(handled).To(gomega.BeFalse())
		_, handled = dispatchSubcommand([]string{"claude-wrapper"})
		gomega.Expect(handled).To(gomega.BeFalse())

		code, handled := dispatchSubcommand([]string{"claude-wrapper", "closure-name-safe"})
		gomega.Expect(handled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(2), "a missing argument is a usage error")
	})
})

var _ = ginkgo.Describe("unknown subcommand guard", func() {
	refuse := func(args ...string) (int, string, bool) {
		ginkgo.GinkgoHelper()
		var stderr bytes.Buffer
		code, refused := refuseUnknownSubcommand(args, &stderr)
		return code, stderr.String(), refused
	}

	ginkgo.It("refuses a mistyped subcommand with exit 2 and a usage line", func() {
		code, stderr, refused := refuse("not-a-subcommand")
		gomega.Expect(refused).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(unknownSubcommandExit))
		gomega.Expect(stderr).To(gomega.ContainSubstring(`unknown subcommand "not-a-subcommand"`))
		gomega.Expect(stderr).To(gomega.ContainSubstring("usage: claude-wrapper <command>"))
	})

	ginkgo.It("names every registered command so the typo is recoverable", func() {
		_, stderr, _ := refuse("not-a-subcommand")
		for _, name := range subcommandNames() {
			gomega.Expect(stderr).To(gomega.ContainSubstring(name), "usage must list %q", name)
		}
	})

	ginkgo.It("never refuses an empty argv, a flag, or a registered name", func() {
		for _, args := range [][]string{nil, {}, {"-listen"}, {"--mcp-stdio"}, {"manager-liveness"}} {
			code, stderr, refused := refuse(args...)
			gomega.Expect(refused).To(gomega.BeFalse(), "args: %v", args)
			gomega.Expect(code).To(gomega.Equal(0), "args: %v", args)
			gomega.Expect(stderr).To(gomega.BeEmpty(), "args: %v", args)
		}
	})

	// Every word another handler owns must survive the guard. The registries are the
	// population, so a newly ported helper is covered without touching this test —
	// and a handler added as an inline `if` rather than a registry entry is exactly
	// the drift this catches.
	ginkgo.It("never refuses a word another handler owns", func() {
		for _, name := range subcommandNames() {
			_, _, refused := refuse(name)
			gomega.Expect(refused).To(gomega.BeFalse(), "registered subcommand %q", name)
		}
		for name := range preFlagCommands {
			_, _, refused := refuse(name)
			gomega.Expect(refused).To(gomega.BeFalse(), "pre-flag command %q", name)
		}
		for name := range helperCommands {
			_, _, refused := refuse(name)
			gomega.Expect(refused).To(gomega.BeFalse(), "positional helper %q", name)
		}
	})

	ginkgo.It("keeps the three pre-flag commands and four positional helpers registered", func() {
		// Dropping an entry is a behaviour change — the word becomes a refusal — so
		// the names are asserted literally rather than through the map's length.
		gomega.Expect(preFlagCommands).To(gomega.HaveKey("asked-ledger"))
		gomega.Expect(preFlagCommands).To(gomega.HaveKey("check"))
		gomega.Expect(preFlagCommands).To(gomega.HaveKey("send-delivery-drill"))
		gomega.Expect(helperCommands).To(gomega.HaveKey("criterion-gate"))
		gomega.Expect(helperCommands).To(gomega.HaveKey("stuck-idle"))
		gomega.Expect(helperCommands).To(gomega.HaveKey("reap-line"))
		gomega.Expect(helperCommands).To(gomega.HaveKey("keepalive-resumes"))
	})
})
