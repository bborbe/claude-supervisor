// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// This file is the port's parity gate: one fixture set replayed through
// `topic-keepalive.py` (the reference, while it still exists) and through the Go
// decider, asserting the same verdict for each.
//
// ⚠️ **The Python leg is a REFERENCE, not a runtime dependency.** It runs from a
// sandbox copy of the script with both probes replaced by stubs that answer from
// the fixture, so the comparison exercises the ladder, the flag predicate, the
// claim and the resume cap — never the live fleet. When the script is deleted,
// the leg is skipped and the fixtures still pin the Go verdicts.
//
// The two probes are stubbed rather than reimplemented because they are separate
// ports under the same goal (`session-liveness.py`, `manager-liveness.py`); this
// task owns the decision, not the instruments.

// topicParityFixture is one replayable case: a page, two probe answers, the state
// a previous tick left behind, and the verdict both implementations must reach.
type topicParityFixture struct {
	Name       string
	Page       string // frontmatter body; "" means no page on disk
	Session    string
	Loop       string
	LoopDetail string
	// SeedResumes is how many resume stamps inside the window the ledger holds.
	SeedResumes int
	// ClaimHeld pre-creates a fresh resume claim for the session.
	ClaimHeld bool
	// Marker pre-creates the "flagged while running" marker.
	Marker bool
	// Roster is the live-session names the roster probe answers with.
	Roster []string
	// RosterUnreadable makes the roster probe fail, which must never read as
	// "nobody is home".
	RosterUnreadable bool
	// Expect is the verdict both implementations must answer.
	Expect string
}

// topicParityFixtures is the fixture set. Every branch of the ladder has at least
// one row, and the rows that distinguish an action from a refusal (`claimed`,
// `crash-loop`, `stand-down`, `open-unflagged`) each have their own.
var topicParityFixtures = []topicParityFixture{
	{Name: "leave-stopped", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateStopped, Expect: "leave"},
	{Name: "leave-sleeping", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateSleeping, LoopDetail: "until 2026-12-09T10:00:00+01:00 (3600s remaining)", Expect: "leave"},
	{Name: "open-flagged", Page: "---\nflag: true\nflag_set_by: operator\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "open"},
	{Name: "open-unflagged", Page: "---\nstatus: in_progress\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "open-unflagged"},
	{Name: "open-agent-flag", Page: "---\nflag: true\nflag_set_by: agent\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "open-unflagged"},
	{Name: "null-sid", Page: "---\nclaude_session_id: null\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "open-unflagged"},
	{Name: "jump", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "jump"},
	{Name: "jump-working", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateWorking, Expect: "jump"},
	{Name: "jump-idle", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateIdle, Expect: "jump"},
	{Name: "jump-unarmed", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateUnarmed, Expect: "jump"},
	{Name: "restart-stale", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateStale, Expect: "restart"},
	{Name: "restart-invalid", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateInvalid, Expect: "restart"},
	{Name: "resume", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictAbsent, Loop: LoopStateOK, Expect: "resume"},
	{Name: "resume-after-invalid-loop", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictAbsent, Loop: LoopStateInvalid, Expect: "resume"},
	{Name: "crash-loop", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictAbsent, Loop: LoopStateOK, SeedResumes: TopicResumeCap, Expect: "crash-loop"},
	{Name: "claimed-resume", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictAbsent, Loop: LoopStateOK, ClaimHeld: true, Expect: "claimed"},
	{Name: "claimed-restart", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateStale, ClaimHeld: true, Expect: "claimed"},
	{Name: "cannot-tell-unknown", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictUnknown, Loop: LoopStateOK, Expect: "cannot-tell"},
	{Name: "cannot-tell-no-page", Page: "", Session: SessionVerdictLive, Loop: LoopStateOK, Expect: "cannot-tell"},
	{Name: "stand-down", Page: "---\nclaude_session_id: s1\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Marker: true, Expect: "stand-down"},
	{Name: "page-defect", Page: "---\nstatus: in_progress\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Roster: []string{"My Topic Topic Manager"}, Expect: "page-defect"},
	{Name: "page-defect-truncated", Page: "---\nstatus: in_progress\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, Roster: []string{"⚙ My Topic Topic Manage"}, Expect: "page-defect"},
	{Name: "open-roster-unreadable", Page: "---\nflag: true\nflag_set_by: operator\n---\n", Session: SessionVerdictLive, Loop: LoopStateOK, RosterUnreadable: true, Expect: "cannot-tell"},
}

var _ = ginkgo.Describe("the topic keep-alive parity", func() {
	ctx := context.Background()

	// repoRoot is the checkout this test runs from, so the Python reference is read
	// from the repo's own scripts/ dir — the same files the port replaces.
	repoRoot := func() string {
		wd, err := os.Getwd()
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		return filepath.Dir(wd)
	}()

	// pythonHarness copies the reference script and its two helpers into a temp
	// dir and replaces both probes with fixture-driven stubs. A missing script (the
	// post-deletion state) returns "", and the Python leg is skipped. It is built
	// lazily INSIDE the spec: a TempDir at container level is a DeferCleanup
	// outside a node, which Ginkgo refuses.
	var pythonHarnessPath string
	var pythonHarnessBin string
	var pythonHarnessWrapper string
	var pythonHarnessBuilt bool
	pythonHarness := func() string {
		if pythonHarnessBuilt {
			return pythonHarnessPath
		}
		pythonHarnessBuilt = true
		scripts := filepath.Join(repoRoot, "scripts")
		reference := filepath.Join(scripts, "topic-keepalive.py")
		if _, err := os.Stat(reference); err != nil {
			return ""
		}
		// The reference needs a working interpreter. `PythonBin` is the macOS
		// homebrew path the daemon uses; CI runs on Linux, where it does not exist,
		// so fall back to `python3` on PATH — and skip the leg entirely when neither
		// is there, rather than comparing against an empty stdout.
		pythonBin := PythonBin
		if _, err := os.Stat(pythonBin); err != nil {
			found, lookErr := exec.LookPath("python3")
			if lookErr != nil {
				return ""
			}
			pythonBin = found
		}
		dir := ginkgo.GinkgoT().TempDir()
		// `leaf-port.py` is the Python reference's route to the ported flag predicate;
		// without it in the temp dir the reference cannot import and the comparison
		// grades an empty stdout rather than a verdict.
		for _, name := range []string{"topic-keepalive.py", "owner.py", "leaf-port.py"} {
			raw, err := os.ReadFile(filepath.Join(scripts, name))
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), raw, 0o700)).To(gomega.Succeed())
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "liveness-oracle.py"), []byte(`#!/usr/bin/env python3
import json, os, sys
if "--list" in sys.argv:
    if os.environ.get("FIXTURE_ROSTER_UNREADABLE") == "1":
        sys.exit(2)
    names = json.loads(os.environ.get("FIXTURE_ROSTER", "[]"))
    print(json.dumps([{"alive": True, "name": n, "formerNames": []} for n in names]))
    sys.exit(0)
verdict = os.environ.get("FIXTURE_SESSION", "LIVE")
codes = {"LIVE": 0, "ABSENT": 1, "UNKNOWN": 2, "AMBIGUOUS": 3, "MALFORMED": 4}
if verdict == "LIVE":
    print("LIVE")
elif verdict == "ABSENT":
    print("ABSENT — fixture", file=sys.stderr)
sys.exit(codes.get(verdict, 2))
`), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "manager-liveness.py"), []byte(`#!/usr/bin/env python3
import os, sys
sys.stdout.write(os.environ.get("FIXTURE_LOOP", "OK") + "\tfixture\t" + os.environ.get("FIXTURE_LOOP_DETAIL", "") + "\n")
`), 0o700)).To(gomega.Succeed())
		// The copied `owner.py` reads the loop through the Go `claude-wrapper
		// manager-liveness` subcommand, so the harness supplies a fake binary that
		// prints the fixture's loop state in the `--state` shape.
		// The fixture binary answers `manager-liveness`; every OTHER subcommand is a ported
		// leaf verb, so it delegates to the real binary. Without that, `topic-keepalive`'s
		// flag read gets the loop line back and `json.loads` fails on it.
		gomega.Expect(os.WriteFile(filepath.Join(dir, "claude-wrapper"), []byte(`#!/usr/bin/env python3
import os, sys
if sys.argv[1:2] != ["manager-liveness"]:
    real = os.environ.get("LEAF_WRAPPER_BIN")
    if real:
        os.execv(real, [real] + sys.argv[1:])
    sys.exit(2)
sys.stdout.write(os.environ.get("FIXTURE_LOOP", "OK") + "\tfixture\t" + os.environ.get("FIXTURE_LOOP_DETAIL", "") + "\n")
`), 0o755)).To(gomega.Succeed())
		pythonHarnessBin = pythonBin
		pythonHarnessPath = filepath.Join(dir, "topic-keepalive.py")
		pythonHarnessWrapper = filepath.Join(dir, "claude-wrapper")
		return pythonHarnessPath
	}

	// seedState writes the fixture's prior-tick state under one pair of roots.
	seedState := func(resumesRoot, flaggedRoot, vaultBase string, fixture topicParityFixture) {
		ledgerDir := filepath.Join(resumesRoot, vaultBase)
		gomega.Expect(os.MkdirAll(ledgerDir, 0o750)).To(gomega.Succeed())
		stamps := make([]float64, 0, fixture.SeedResumes)
		now := float64(time.Now().UnixNano()) / float64(time.Second)
		for i := range fixture.SeedResumes {
			stamps = append(stamps, now-float64(i))
		}
		raw, err := json.Marshal(map[string]any{"resumes": stamps, "sessions": []any{}})
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		ledger := filepath.Join(ledgerDir, "topic--my-topic.json")
		gomega.Expect(os.WriteFile(ledger, raw, 0o600)).To(gomega.Succeed())
		if fixture.ClaimHeld {
			gomega.Expect(os.WriteFile(ledger+".s1.claim", nil, 0o644)).To(gomega.Succeed())
		}
		if fixture.Marker {
			markerDir := filepath.Join(flaggedRoot, vaultBase)
			gomega.Expect(os.MkdirAll(markerDir, 0o750)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(markerDir, "topic--my-topic.flagged"), []byte("2026-12-08T12:00:00+0100\n"), 0o644,
			)).To(gomega.Succeed())
		}
	}

	ginkgo.It("answers the same verdict as the Python reference, fixture by fixture", func() {
		harness := pythonHarness()
		compared := 0
		for _, fixture := range topicParityFixtures {
			vault := ginkgo.GinkgoT().TempDir()
			resolved, err := filepath.EvalSymlinks(vault)
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			vault = resolved
			if fixture.Page != "" {
				dir := filepath.Join(vault, "23 Topics")
				gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, "My Topic.md"), []byte(fixture.Page), 0o600,
				)).To(gomega.Succeed())
			}
			vaultBase := filepath.Base(vault)

			// Go first, over its own state copy.
			goRoots := ginkgo.GinkgoT().TempDir()
			seedState(filepath.Join(goRoots, "resumes"), filepath.Join(goRoots, "flagged"), vaultBase, fixture)
			store := &TopicKeepaliveStore{
				VaultPath:  vault,
				Subject:    "My Topic",
				Branch:     "topic",
				ResumesDir: filepath.Join(goRoots, "resumes"),
				FlaggedDir: filepath.Join(goRoots, "flagged"),
			}
			decider := topicDecider(vault, fixture.Session, fixture.Loop, fixture.LoopDetail, store)
			decider.Names = func(context.Context) ([]string, bool, error) {
				if fixture.RosterUnreadable {
					return nil, false, nil
				}
				return fixture.Roster, true, nil
			}
			decision, decideErr := decider.Decide(ctx)
			gomega.Expect(decideErr).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(decision.Verdict).To(gomega.Equal(fixture.Expect), "fixture=%s", fixture.Name)

			if harness == "" {
				continue
			}

			// The reference over a second, identically seeded copy.
			pyRoots := ginkgo.GinkgoT().TempDir()
			seedState(filepath.Join(pyRoots, "resumes"), filepath.Join(pyRoots, "flagged"), vaultBase, fixture)
			cmd := exec.CommandContext(ctx, pythonHarnessBin, harness,
				"--vault", vault, "--subject", "My Topic", "--branch", "topic")
			roster := fixture.Roster
			if roster == nil {
				roster = []string{}
			}
			rosterJSON, marshalErr := json.Marshal(roster)
			gomega.Expect(marshalErr).To(gomega.Not(gomega.HaveOccurred()))
			rosterUnreadable := "0"
			if fixture.RosterUnreadable {
				rosterUnreadable = "1"
			}
			cmd.Env = append(os.Environ(),
				"CLAUDE_WRAPPER_BIN="+pythonHarnessWrapper,
				"LEAF_WRAPPER_BIN="+os.Getenv("CLAUDE_WRAPPER_BIN"),
				"FIXTURE_SESSION="+fixture.Session,
				"FIXTURE_LOOP="+fixture.Loop,
				"FIXTURE_LOOP_DETAIL="+fixture.LoopDetail,
				"FIXTURE_ROSTER="+string(rosterJSON),
				"FIXTURE_ROSTER_UNREADABLE="+rosterUnreadable,
				"MANAGER_RESUMES_STATE_DIR="+filepath.Join(pyRoots, "resumes"),
				"MANAGER_FLAGGED_STATE_DIR="+filepath.Join(pyRoots, "flagged"),
			)
			// The script exits 1 for `cannot-tell`, and that is an answer, not a
			// failure — so stdout is captured and the exit code ignored.
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			runErr := cmd.Run()
			pythonVerdict := topicFirstLine(strings.TrimSpace(stdout.String()))
			gomega.Expect(pythonVerdict).To(gomega.Equal(decision.Verdict),
				"fixture=%s: the Go decider and topic-keepalive.py disagree (go detail: %s; py stdout=%q stderr=%q err=%v)",
				fixture.Name, decision.Detail, stdout.String(), stderr.String(), runErr)
			compared++
		}
		if harness == "" {
			ginkgo.GinkgoWriter.Printf("topic-keepalive.py is gone; %d fixtures pinned against the recorded verdicts\n",
				len(topicParityFixtures))
			return
		}
		gomega.Expect(compared).To(gomega.Equal(len(topicParityFixtures)))
	})
})
