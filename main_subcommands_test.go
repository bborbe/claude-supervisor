// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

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

		for _, test := range []struct {
			label string
			want  recordedRun
		}{
			{"text", fixture.Text},
			{"json", fixture.JSON},
			{"missing", fixture.Missing},
			{"empty", fixture.Empty},
		} {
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
