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
	"testing"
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
func loadFixture(t *testing.T, name string, target interface{}) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	if err := json.Unmarshal(body, target); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
}

// materialise writes a captured file tree under root and returns root.
func materialise(t *testing.T, root string, tree map[string]string) string {
	t.Helper()
	for relative, body := range tree {
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", relative, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	return root
}

// substitute replaces the fixture's `<DIR>` placeholder with the test's root.
func substitute(args []string, root string) []string {
	out := make([]string, len(args))
	for index, arg := range args {
		out[index] = strings.ReplaceAll(arg, "<DIR>", root)
	}
	return out
}

// assertRun compares one invocation's output and exit code with the fixture.
func assertRun(t *testing.T, label string, want recordedRun, stdout, stderr string, exit int) {
	t.Helper()
	if exit != want.Exit {
		t.Errorf("%s: exit = %d, want %d (stderr: %s)", label, exit, want.Exit, stderr)
	}
	if stdout != want.Stdout {
		t.Errorf("%s: stdout =\n%q\nwant\n%q", label, stdout, want.Stdout)
	}
	if want.Stderr == "" && stderr != "" {
		t.Errorf("%s: unexpected stderr %q", label, stderr)
	}
	if want.Stderr != "" && stderr != want.Stderr {
		t.Errorf("%s: stderr =\n%q\nwant\n%q", label, stderr, want.Stderr)
	}
}

func TestClosureNameSafeParity(t *testing.T) {
	var cases []recordedRun
	loadFixture(t, "closure_name_safe.json", &cases)
	if len(cases) == 0 {
		t.Fatal("no closure-name-safe cases in the fixture")
	}
	for _, want := range cases {
		var stdout, stderr bytes.Buffer
		exit := runClosureNameSafe([]string{want.Args[0]}, &stdout, &stderr)
		assertRun(t, "closure-name-safe "+want.Args[0], want, stdout.String(), stderr.String(), exit)
	}
}

// paneLessFixture is the pane-less-report capture: the round plan, each round's
// output, and the final on-disk counter.
type paneLessFixture struct {
	Rounds     []recordedRun `json:"rounds"`
	FinalState struct {
		Count int `json:"count"`
	} `json:"final_state"`
}

func TestPaneLessReportParity(t *testing.T) {
	var fixture paneLessFixture
	loadFixture(t, "pane_less_report.json", &fixture)
	root := t.TempDir()
	for index, want := range fixture.Rounds {
		var stdout, stderr bytes.Buffer
		exit := runPaneLessReport(substitute(want.Args, root), &stdout, &stderr)
		assertRun(t, "pane-less-report round "+strconv.Itoa(index+1),
			want, stdout.String(), stderr.String(), exit)
	}
	body, err := os.ReadFile(filepath.Join(root, "pane-less-state", "sess-1.json"))
	if err != nil {
		t.Fatalf("read final state: %v", err)
	}
	var state struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(body, &state); err != nil {
		t.Fatalf("decode final state: %v", err)
	}
	if state.Count != fixture.FinalState.Count {
		t.Errorf("final count = %d, want %d", state.Count, fixture.FinalState.Count)
	}
}

// stampCheckFixture is the stamp-check capture: the task tree plus three runs.
type stampCheckFixture struct {
	Tree     map[string]string `json:"tree"`
	TreeRoot string            `json:"tree_root"`
	Text     recordedRun       `json:"text"`
	JSON     recordedRun       `json:"json"`
	Missing  recordedRun       `json:"missing"`
	Empty    recordedRun       `json:"empty"`
}

func TestStampCheckParity(t *testing.T) {
	var fixture stampCheckFixture
	loadFixture(t, "stamp_check.json", &fixture)
	root := t.TempDir()
	materialise(t, filepath.Join(root, fixture.TreeRoot), fixture.Tree)
	if err := os.MkdirAll(filepath.Join(root, "empty-tasks"), 0o755); err != nil {
		t.Fatalf("create the empty task dir: %v", err)
	}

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
		assertRun(t, "stamp-check "+test.label, test.want, stdout.String(),
			strings.ReplaceAll(stderr.String(), root, "<DIR>"), exit)
	}
}

// wakeMissesFixture is the wake-misses capture.
type wakeMissesFixture struct {
	recordedRun
	Tree        map[string]string `json:"tree"`
	NowEpoch    float64           `json:"now_epoch"`
	MaxAgeHours float64           `json:"max_age_hours"`
	StateSubdir string            `json:"state_subdir"`
}

func TestWakeMissesParity(t *testing.T) {
	var fixture wakeMissesFixture
	loadFixture(t, "wake_misses.json", &fixture)
	root := t.TempDir()
	materialise(t, filepath.Join(root, fixture.StateSubdir), fixture.Tree)

	var stdout, stderr bytes.Buffer
	exit := runWakeMisses(substitute(fixture.Args, root), &stdout, &stderr)
	assertRun(t, "wake-misses", fixture.recordedRun, stdout.String(), stderr.String(), exit)
}

// undrivenCase is one undriven-plan payload and its expected decision.
type undrivenCase struct {
	Payload json.RawMessage `json:"payload"`
	Run     recordedRun     `json:"run"`
}

func TestUndrivenPlanParity(t *testing.T) {
	var cases map[string]undrivenCase
	loadFixture(t, "undriven_plan.json", &cases)
	if len(cases) == 0 {
		t.Fatal("no undriven-plan cases in the fixture")
	}
	for name, test := range cases {
		var stdout, stderr bytes.Buffer
		exit := runUndrivenPlan([]string{"decide"}, bytes.NewReader(test.Payload), &stdout, &stderr)
		// A malformed-entry refusal names a Python exception class in the capture
		// ("AttributeError: 'str' object has no attribute 'get'"); the Go names the
		// shape it refused. Both are exit 2 with no stdout, so the shared prefix is
		// the parity that matters.
		if strings.HasPrefix(test.Run.Stderr, "undriven-plan: malformed payload entry") {
			if !strings.HasPrefix(stderr.String(), "undriven-plan: malformed payload entry") {
				t.Errorf("undriven-plan %s: stderr = %q, want a malformed-payload refusal",
					name, stderr.String())
			}
			test.Run.Stderr = stderr.String()
		}
		assertRun(t, "undriven-plan "+name, test.Run, stdout.String(), stderr.String(), exit)
	}
}

func TestSubcommandsAreRegistered(t *testing.T) {
	want := []string{
		"closure-name-safe", "pane-less-report", "stamp-check", "undriven-plan", "wake-misses",
	}
	got := subcommandNames()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("registered subcommands = %v, want %v", got, want)
	}
}

func TestDispatchSubcommandHandlesOnlyRegisteredNames(t *testing.T) {
	if _, handled := dispatchSubcommand([]string{"claude-wrapper", "--listen", "x"}); handled {
		t.Error("a flag must not dispatch a subcommand")
	}
	if _, handled := dispatchSubcommand([]string{"claude-wrapper"}); handled {
		t.Error("a bare invocation must not dispatch a subcommand")
	}
	code, handled := dispatchSubcommand([]string{"claude-wrapper", "closure-name-safe"})
	if !handled {
		t.Fatal("a registered name must dispatch")
	}
	if code != 2 {
		t.Errorf("closure-name-safe with no argument: exit = %d, want 2", code)
	}
}
