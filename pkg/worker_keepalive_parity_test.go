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

// This file is the worker port's parity gate: one fixture set replayed through
// `scripts/worker-keepalive.py` (the reference, while it still exists) and through
// the Go decider, asserting the same verdict for each.
//
// ⚠️ **The Python leg is a REFERENCE, not a runtime dependency.** It runs from a
// sandbox copy of the script with its two probes replaced by stubs that answer
// from the fixture, so the comparison exercises the ladder, the stand-down
// marker, the defer guard, the owner ladder and the resume cap — never the live
// fleet. When the script is deleted, the leg is skipped and the fixtures still
// pin the Go verdicts.
//
// The probes are stubbed rather than reimplemented because they are separate
// ports under the same goal (`liveness-oracle.py`, `manager-liveness.py`); this
// task owns the decision, not the instruments.

// workerParityFixture is one replayable case: a task page, an optional topic page,
// the probe answers, the ledger a previous tick left behind, and the verdict both
// implementations must reach.
type workerParityFixture struct {
	Name string
	// Task is the task page name; "" means no page on disk.
	Task string
	// Body is the task page text (frontmatter + body). Ignored when Task is "".
	Body string
	// TopicPage is a topic page written at `23 Topics/My Topic.md` when non-empty.
	TopicPage string
	// Session is the liveness probe's answer.
	Session string
	// Roster is the live-session names the roster probe answers with.
	Roster []string
	// SeedResumes is how many resume stamps inside the window the ledger holds.
	SeedResumes int
	// Expect is the verdict both implementations must answer.
	Expect string
}

const workerParityTaskBody = `---
status: in_progress
phase: execution
claude_session_id: s1
---

# Tasks

- [ ] one open box
`

// workerParityFixtures is the fixture set. Every rung of the ladder has at least
// one row.
var workerParityFixtures = []workerParityFixture{
	{
		Name: "jump-terminal", Task: "My Task",
		Body:    "---\nstatus: completed\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-aborted", Task: "My Task",
		Body:    "---\nstatus: aborted\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-stopped", Task: "My Task",
		Body:    "---\nstatus: in_progress\nstopped: true\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-parked-status", Task: "My Task",
		Body:    "---\nstatus: hold\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-parked-phase", Task: "My Task",
		Body:    "---\nstatus: in_progress\nphase: human_review\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-deferred", Task: "My Task",
		Body:    "---\nstatus: in_progress\ndefer_date: \"2099-01-01\"\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-no-boxes", Task: "My Task",
		Body:    "---\nstatus: in_progress\nclaude_session_id: s1\n---\n\n# Tasks\n\n- [x] done\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "jump-topic-owner", Task: "My Task",
		Body:      "---\nstatus: in_progress\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		TopicPage: "---\nclaude_session_id: s-topic\n---\n\n## Goals\n\n- [[My Task]]\n",
		Session:   SessionVerdictLive, Roster: []string{"My Topic Topic Manager"}, Expect: "jump",
	},
	{
		Name: "cannot-tell-no-page", Task: "",
		Session: SessionVerdictAbsent, Expect: "cannot-tell",
	},
	{
		Name: "cannot-tell-no-id", Task: "My Task",
		Body:    "---\nstatus: in_progress\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "cannot-tell",
	},
	{
		Name: "jump-live", Task: "My Task", Body: workerParityTaskBody,
		Session: SessionVerdictLive, Expect: "jump",
	},
	{
		Name: "cannot-tell-undecidable", Task: "My Task", Body: workerParityTaskBody,
		Session: SessionVerdictUnknown, Expect: "cannot-tell",
	},
	{
		Name: "jump-defer-unreadable", Task: "My Task",
		Body:    "---\nstatus: in_progress\ndefer_date: \"not-a-date\"\nclaude_session_id: s1\n---\n\n- [ ] box\n",
		Session: SessionVerdictAbsent, Expect: "jump",
	},
	{
		Name: "resume", Task: "My Task", Body: workerParityTaskBody,
		Session: SessionVerdictAbsent, Expect: "resume",
	},
	{
		Name: "crash-loop", Task: "My Task", Body: workerParityTaskBody,
		Session: SessionVerdictAbsent, SeedResumes: WorkerResumeCap, Expect: "crash-loop",
	},
}

var _ = ginkgo.Describe("the worker keep-alive parity", func() {
	ctx := context.Background()

	// repoRoot is the checkout this test runs from, so the Python reference is read
	// from the repo's own scripts/ dir — the same files the port replaces.
	repoRoot := func() string {
		wd, err := os.Getwd()
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		return filepath.Dir(wd)
	}()

	// pythonHarness copies the reference script and its helpers into `<tmp>/scripts`
	// and replaces both probes with fixture-driven stubs. The layout matters: the
	// script derives REPO as the parent of its own dir and loads its siblings from
	// there. A missing script (the post-deletion state) returns "", and the Python
	// leg is skipped.
	var pythonHarnessPath string
	var pythonHarnessBin string
	var pythonHarnessBuilt bool
	pythonHarness := func() string {
		if pythonHarnessBuilt {
			return pythonHarnessPath
		}
		pythonHarnessBuilt = true
		scripts := filepath.Join(repoRoot, "scripts")
		reference := filepath.Join(scripts, "worker-keepalive.py")
		if _, err := os.Stat(reference); err != nil {
			return ""
		}
		pythonBin := PythonBin
		if _, err := os.Stat(pythonBin); err != nil {
			found, lookErr := exec.LookPath("python3")
			if lookErr != nil {
				return ""
			}
			pythonBin = found
		}
		dir := filepath.Join(ginkgo.GinkgoT().TempDir(), "scripts")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		for _, name := range []string{
			"worker-keepalive.py", "defer-date.py", "standdown-order.py",
			"topic-keepalive.py", "owner.py", "flag_provenance.py",
		} {
			raw, err := os.ReadFile(filepath.Join(scripts, name))
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), raw, 0o700)).To(gomega.Succeed())
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "liveness-oracle.py"), []byte(`#!/usr/bin/env python3
import json, os, sys
if "--list" in sys.argv:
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
import sys
sys.stdout.write("OK\tfixture\t\n")
`), 0o700)).To(gomega.Succeed())
		pythonHarnessBin = pythonBin
		pythonHarnessPath = filepath.Join(dir, "worker-keepalive.py")
		return pythonHarnessPath
	}

	// seedLedger writes the fixture's prior-tick resume stamps at the SAME path both
	// implementations derive, so the cap is measured over one ledger.
	seedLedger := func(vault, task string, fixture workerParityFixture) {
		if fixture.SeedResumes == 0 {
			return
		}
		now := float64(time.Now().UnixNano()) / float64(time.Second)
		stamps := make([]float64, 0, fixture.SeedResumes)
		for i := range fixture.SeedResumes {
			stamps = append(stamps, now-float64(i))
		}
		raw, err := json.Marshal(map[string]any{"resumes": stamps})
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		path := workerResumePath(vault, task)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, raw, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("answers the same verdict as the Python reference, fixture by fixture", func() {
		harness := pythonHarness()
		compared := 0
		// The ledger root is process-global; restore it so a sibling spec that seeds
		// a ledger cannot inherit this one's temp dir.
		originalResumes, hadResumes := os.LookupEnv("MANAGER_RESUMES_STATE_DIR")
		ginkgo.DeferCleanup(func() {
			if hadResumes {
				_ = os.Setenv("MANAGER_RESUMES_STATE_DIR", originalResumes)
				return
			}
			_ = os.Unsetenv("MANAGER_RESUMES_STATE_DIR")
		})
		for _, fixture := range workerParityFixtures {
			vault := ginkgo.GinkgoT().TempDir()
			resolved, err := filepath.EvalSymlinks(vault)
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			vault = resolved
			if fixture.Task != "" {
				dir := filepath.Join(vault, "25 Tasks")
				gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, fixture.Task+".md"), []byte(fixture.Body), 0o600,
				)).To(gomega.Succeed())
			}
			if fixture.TopicPage != "" {
				dir := filepath.Join(vault, "23 Topics")
				gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, "My Topic.md"), []byte(fixture.TopicPage), 0o600,
				)).To(gomega.Succeed())
			}

			// Go first, over its own ledger root.
			goRoots := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", goRoots)).To(gomega.Succeed())
			if fixture.Task != "" {
				seedLedger(vault, fixture.Task, fixture)
			}
			topicOf, topicErr := WorkerTopicOf(ctx, vault)
			gomega.Expect(topicErr).To(gomega.Not(gomega.HaveOccurred()))
			ownerCtx := NewWorkerOwnerContext(ctx, vault, topicOf, nil)
			// The Python harness stubs `manager-liveness.py --state` to `OK`, so a
			// live roster name is a definite owner there. Mirror that here: the real
			// loop probe reads the host's state dir, where these fixture subjects have
			// no cadence file (UNARMED), which would diverge from the stubbed reference.
			ownerCtx.SubjectOwnership = func(kind, name string) Ownership {
				if _, live := liveManagerName(fixture.Roster, name); live {
					return Ownership{
						Verdict: OwnershipOwner, Reason: "live-armed",
						Session: SessionVerdictLive, Loop: LoopStateOK,
					}
				}
				return Ownership{
					Verdict: OwnershipNotOwner, Reason: "session-absent",
					Session: SessionVerdictAbsent, Loop: LoopStateOK,
				}
			}
			decider := NewWorkerKeepaliveDecider(
				vault, fixture.Task,
				func(context.Context, string) (string, error) { return fixture.Session, nil },
				ownerCtx,
			)
			if fixture.Task != "" && fixture.Body != "" {
				decider.Page = fixtureWorkerPageProbe(fixture.Body)
			} else {
				decider.Page = func(context.Context) (WorkerKeepalivePage, bool, error) {
					return WorkerKeepalivePage{}, false, nil
				}
			}
			decision, decideErr := decider.Decide(ctx)
			gomega.Expect(decideErr).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(decision.Verdict).To(gomega.Equal(fixture.Expect), "fixture=%s", fixture.Name)

			if harness == "" {
				continue
			}

			// The reference over a second, identically seeded ledger root.
			pyRoots := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", pyRoots)).To(gomega.Succeed())
			if fixture.Task != "" {
				seedLedger(vault, fixture.Task, fixture)
			}
			args := []string{harness, "--vault", vault, "--task", fixture.Task}
			cmd := exec.CommandContext(ctx, pythonHarnessBin, args...)
			roster := fixture.Roster
			if roster == nil {
				roster = []string{}
			}
			rosterJSON, marshalErr := json.Marshal(roster)
			gomega.Expect(marshalErr).To(gomega.Not(gomega.HaveOccurred()))
			cmd.Env = append(os.Environ(),
				"FIXTURE_SESSION="+fixture.Session,
				"FIXTURE_ROSTER="+string(rosterJSON),
				"MANAGER_RESUMES_STATE_DIR="+pyRoots,
			)
			// The script exits 1 for `cannot-tell`, and that is an answer, not a
			// failure — so stdout is captured and the exit code ignored.
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			runErr := cmd.Run()
			pythonVerdict := workerFirstLine(strings.TrimSpace(stdout.String()))
			gomega.Expect(pythonVerdict).To(gomega.Equal(decision.Verdict),
				"fixture=%s: the Go decider and worker-keepalive.py disagree (go detail: %s; py stdout=%q stderr=%q err=%v)",
				fixture.Name, decision.Detail, stdout.String(), stderr.String(), runErr)
			compared++
		}
		if harness == "" {
			ginkgo.GinkgoWriter.Printf("worker-keepalive.py is gone; %d fixtures pinned against the recorded verdicts\n",
				len(workerParityFixtures))
			return
		}
		gomega.Expect(compared).To(gomega.Equal(len(workerParityFixtures)))
	})
})

// workerFirstLine returns the first non-empty line, or "".
func workerFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
