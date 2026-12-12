// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// This file is the port's parity gate: one fixture set replayed through
// `crashed-managers.py` (the reference, while it still exists) and through the Go
// scan, asserting the same `--json` output for each.
//
// ⚠️ **The Python leg is a REFERENCE, not a runtime dependency.** It runs from a
// sandbox copy of the script and its helpers, with the three instruments replaced
// by stubs that answer from the fixture, so the comparison exercises the carding
// decision — never the live fleet. When the script is deleted, the leg is skipped
// and the fixtures still pin the Go verdicts.

type crashedParityPage struct {
	dir     string
	name    string
	content string
}

type crashedParityFixture struct {
	name    string
	branch  string
	base    string
	pages   []crashedParityPage
	state   string
	detail  string
	verdict string
	expect  bool
}

var crashedParityFixtures = []crashedParityFixture{
	{
		name: "goal-in-progress-live-lapsed-carded", branch: "goal", base: "topicless-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Topicless Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\nstatus: in_progress\nphase: execution\n---\n\n# Impact\n"}},
		state: "STALE", detail: "age=100s limit=50s", verdict: "LIVE", expect: true,
	},
	{
		name: "goal-lapsed-live-carded", branch: "goal", base: "lapsed-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Lapsed Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\nstatus: in_progress\nphase: execution\n---\n"}},
		state: "LAPSED", verdict: "LIVE", expect: true,
	},
	{
		name: "goal-with-no-status-not-carded", branch: "goal", base: "lonely-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Lonely Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\n---\n"}},
		state: "STALE", verdict: "LIVE", expect: false,
	},
	{
		name: "goal-backlog-not-carded", branch: "goal", base: "backlog-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Backlog Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\nstatus: backlog\nphase: execution\n---\n"}},
		state: "STALE", verdict: "LIVE", expect: false,
	},
	{
		name: "goal-absent-session-not-carded", branch: "goal", base: "gone-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Gone Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\nstatus: in_progress\nphase: execution\n---\n"}},
		state: "STALE", verdict: "ABSENT", expect: false,
	},
	{
		name: "goal-stopped-not-carded", branch: "goal", base: "stopped-goal",
		pages: []crashedParityPage{{CrashedGoalsDir, "Stopped Goal.md",
			"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\nstatus: in_progress\nphase: execution\n---\n"}},
		state: "STOPPED", verdict: "LIVE", expect: false,
	},
	{
		name: "topic-live-lapsed-carded", branch: "topic", base: "lapsed-topic",
		pages: []crashedParityPage{{CrashedTopicsDir, "Lapsed Topic.md",
			"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n\n# Goals\n"}},
		state: "STALE", verdict: "LIVE", expect: true,
	},
	{
		name: "topic-absent-session-not-carded", branch: "topic", base: "abandoned",
		pages: []crashedParityPage{{CrashedTopicsDir, "Abandoned.md",
			"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n"}},
		state: "STALE", verdict: "ABSENT", expect: false,
	},
	{
		name: "topic-undecidable-not-carded", branch: "topic", base: "undecidable",
		pages: []crashedParityPage{{CrashedTopicsDir, "Undecidable.md",
			"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n"}},
		state: "STALE", verdict: "UNKNOWN", expect: false,
	},
	{
		name: "topic-no-session-id-not-carded", branch: "topic", base: "no-sid",
		pages: []crashedParityPage{{CrashedTopicsDir, "No Sid.md", "---\npage_type: topic\n---\n"}},
		state: "STALE", verdict: "LIVE", expect: false,
	},
	{
		name: "topic-no-page-abandoned", branch: "topic", base: "no-such-topic",
		state: "STALE", verdict: "LIVE", expect: false,
	},
	{
		name: "fleet-never-carded", branch: "fleet", base: "fleet-manager",
		state: "STALE", verdict: "LIVE", expect: false,
	},
}

const crashedParityStubSession = `#!/usr/bin/env python3
import os, sys
verdict = os.environ.get("FIXTURE_SESSION", "LIVE")
codes = {"LIVE": 0, "ABSENT": 1, "UNKNOWN": 2, "AMBIGUOUS": 3, "MALFORMED": 4}
if verdict == "LIVE":
    print("LIVE")
elif verdict == "ABSENT":
    print("ABSENT — fixture", file=sys.stderr)
sys.exit(codes.get(verdict, 2))
`

const crashedParityStubLoop = `#!/usr/bin/env python3
import os, sys
sys.stdout.write(os.environ.get("FIXTURE_LOOP", "OK") + "\tfixture\t" + os.environ.get("FIXTURE_LOOP_DETAIL", "") + "\n")
`

const crashedParityStubAsk = `#!/usr/bin/env python3
print("posted fixture")
`

// crashedParityHarness copies the reference script and its helpers into a temp
// dir with the three instruments stubbed. A missing script (the post-deletion
// state) returns "", and the Python leg is skipped.
func crashedParityHarness(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	scripts := filepath.Join(filepath.Dir(wd), "scripts")
	if _, err := os.Stat(filepath.Join(scripts, "crashed-managers.py")); err != nil {
		return ""
	}
	dir := t.TempDir()
	scriptsDir := filepath.Join(dir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o750); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	// `leaf-port.py`, not `flag_provenance.py`: `topic-keepalive.py` reaches the flag
	// predicate through `claude-wrapper` now, and the Python module it used to load is
	// deleted by the stop/close switchover.
	for _, name := range []string{"crashed-managers.py", "topic-keepalive.py", "owner.py", "leaf-port.py"} {
		raw, err := os.ReadFile(filepath.Join(scripts, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(scriptsDir, name), raw, 0o700); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for name, body := range map[string]string{
		"liveness-oracle.py": crashedParityStubSession,
		"manager-liveness.py": crashedParityStubLoop,
		"attention-ask.py":    crashedParityStubAsk,
	} {
		if err := os.WriteFile(filepath.Join(scriptsDir, name), []byte(body), 0o700); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
	}
	return filepath.Join(scriptsDir, "crashed-managers.py")
}

func TestCrashedManagersParity(t *testing.T) {
	harness := crashedParityHarness(t)
	for _, fixture := range crashedParityFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			vault := t.TempDir()
			stateDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(vault, CrashedGoalsDir), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(vault, CrashedTopicsDir), 0o750); err != nil {
				t.Fatal(err)
			}
			for _, page := range fixture.pages {
				crashedWrite(t, filepath.Join(vault, page.dir, page.name), page.content)
			}
			crashedWrite(t, filepath.Join(stateDir, fixture.branch+"--"+fixture.base+".cadence"), "900\n")

			goOutput := crashedRunGoLeg(t, vault, stateDir, fixture)
			assertCrashedCard(t, goOutput, fixture)

			if harness == "" {
				return
			}
			pyOutput := crashedRunPythonLeg(t, harness, vault, stateDir, fixture)
			if !reflect.DeepEqual(goOutput, pyOutput) {
				t.Fatalf("Go and crashed-managers.py disagree:\n go=%+v\n py=%+v", goOutput, pyOutput)
			}
		})
	}
}

// crashedRunGoLeg runs the scan with injected probes and returns its decoded JSON.
func crashedRunGoLeg(
	t *testing.T,
	vault, stateDir string,
	fixture crashedParityFixture,
) crashedJSONOutput {
	t.Helper()
	probes := CrashedManagersProbes{
		CadenceState: func(context.Context, string, string) (string, string) {
			return fixture.state, fixture.detail
		},
		SessionState: func(context.Context, string) string { return fixture.verdict },
		Post:         func(context.Context, CrashedManagersRow) (string, error) { return "posted", nil },
	}
	var out, errOut bytes.Buffer
	code := RunCrashedManagers(context.Background(), CrashedManagersConfig{
		Vault: vault, StateDir: stateDir, Post: false, Probes: probes,
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("go leg exit %d: %s", code, errOut.String())
	}
	var decoded crashedJSONOutput
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("decode go output: %v (%q)", err, out.String())
	}
	return decoded
}

// crashedRunPythonLeg runs the reference script over the same vault and state dir.
func crashedRunPythonLeg(
	t *testing.T,
	harness, vault, stateDir string,
	fixture crashedParityFixture,
) crashedJSONOutput {
	t.Helper()
	cmd := exec.Command("python3", harness, "--json", "--vault", vault, "--state-dir", stateDir)
	cmd.Env = append(os.Environ(),
		"FIXTURE_SESSION="+fixture.verdict,
		"FIXTURE_LOOP="+fixture.state,
		"FIXTURE_LOOP_DETAIL="+fixture.detail,
	)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("python leg: %v (stderr=%q)", err, errOut.String())
	}
	var decoded crashedJSONOutput
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("decode python output: %v (%q)", err, out.String())
	}
	return decoded
}

// assertCrashedCard checks the Go row for the fixture's subject carries the
// expected card verdict.
func assertCrashedCard(t *testing.T, output crashedJSONOutput, fixture crashedParityFixture) {
	t.Helper()
	for _, row := range output.Rows {
		if row.Branch == fixture.branch && row.Base == fixture.base {
			if row.Card != fixture.expect {
				t.Fatalf("card=%v want %v (reason %q)", row.Card, fixture.expect, row.Reason)
			}
			return
		}
	}
	t.Fatalf("no row for %s--%s in %+v", fixture.branch, fixture.base, output.Rows)
}
