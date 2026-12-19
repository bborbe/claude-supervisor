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

// This file is the record-resume parity gate: one ledger fixture set replayed
// through `b92cd90a9:scripts/worker-keepalive.py --record-resume` and through
// `RecordWorkerResume`, asserting the same ledger for each.
//
// ⚠️ **The Python reference is read from git history**, because the script is
// deleted on master (PR #1394). The reference is materialised from the
// pre-deletion commit with its siblings and the two probes stubbed, so the
// comparison exercises the ledger shape, the progress-reset rule and the LIVE
// gate — never the live fleet.

const workerRecordParityRef = "b92cd90a9"

type workerRecordParityFixture struct {
	Name string
	// Task is the task page name; "" means no page on disk.
	Task string
	// Body is the task page text.
	Body string
	// Prior is the ledger the previous tick left behind (nil = none).
	Prior map[string]any
	// ExpectResumes is how many resume stamps the resulting ledger holds.
	ExpectResumes int
	// ExpectProgress is whether the resulting ledger carries a progress marker.
	ExpectProgress bool
}

const workerRecordParityBody = `---
status: in_progress
phase: execution
claude_session_id: s1
---

# Tasks

- [ ] one open box
`

const workerRecordParityBodyTwoBoxes = `---
status: in_progress
phase: execution
claude_session_id: s1
---

# Tasks

- [ ] one open box
- [ ] another open box
`

var workerRecordParityFixtures = []workerRecordParityFixture{
	{
		Name: "no-page-appends-without-progress",
		Task: "My Task",
		Prior: map[string]any{
			"resumes": []float64{1},
		},
		ExpectResumes:  2,
		ExpectProgress: false,
	},
	{
		Name: "first-record-writes-progress-and-appends",
		Task: "My Task", Body: workerRecordParityBodyTwoBoxes,
		Prior: map[string]any{
			"resumes": []float64{1},
		},
		ExpectResumes:  2,
		ExpectProgress: true,
	},
	{
		Name: "progress-reset-when-open-boxes-drop",
		Task: "My Task", Body: workerRecordParityBody,
		Prior: map[string]any{
			"resumes": []float64{1, 2, 3},
			"progress": map[string]any{
				"open_boxes": float64(2), "progress_hash": "old", "head_sha": "", "recorded_at": float64(1),
			},
		},
		ExpectResumes:  1,
		ExpectProgress: true,
	},
	{
		Name: "no-progress-appends",
		Task: "My Task", Body: workerRecordParityBody,
		Prior: map[string]any{
			"resumes": []float64{1, 2},
			"progress": map[string]any{
				// sha256("") — the page has no `# Progress` section, so the
				// signature is (1, e3b0c442…) and nothing advanced.
				"open_boxes": float64(1), "progress_hash": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "head_sha": "", "recorded_at": float64(1),
			},
		},
		ExpectResumes:  3,
		ExpectProgress: true,
	},
	{
		Name: "progress-reset-when-progress-hash-changes",
		Task: "My Task", Body: workerRecordParityBody,
		Prior: map[string]any{
			"resumes": []float64{1, 2},
			"progress": map[string]any{
				"open_boxes": float64(1), "progress_hash": "old", "head_sha": "", "recorded_at": float64(1),
			},
		},
		ExpectResumes:  1,
		ExpectProgress: true,
	},
}

var _ = ginkgo.Describe("the worker keep-alive record-resume parity", func() {
	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	nowEpoch := "1700000000"

	repoRoot := func() string {
		wd, err := os.Getwd()
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		return filepath.Dir(wd)
	}()

	// recordHarness materialises the reference script and its siblings from git
	// history (`b92cd90a9`) into `<tmp>/scripts` and stubs the two probes. The
	// layout matters: the script derives REPO as the parent of its own dir and
	// loads its siblings from there.
	recordHarness := func() (string, string, bool) {
		pythonBin := PythonBin
		if _, err := os.Stat(pythonBin); err != nil {
			found, lookErr := exec.LookPath("python3")
			if lookErr != nil {
				return "", "", false
			}
			pythonBin = found
		}
		// ⚠️ The reference commit is not in a shallow clone (CI's default
		// fetch-depth=1), so the Python leg is skipped there — the fixtures still
		// pin the Go ledger. The leg runs wherever the pre-deletion commit exists.
		if _, err := exec.Command("git", "-C", repoRoot, "show",
			workerRecordParityRef+":scripts/worker-keepalive.py").Output(); err != nil {
			return "", "", false
		}
		dir := filepath.Join(ginkgo.GinkgoT().TempDir(), "scripts")
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
		for _, name := range []string{
			"worker-keepalive.py", "defer-date.py", "standdown-order.py",
			"topic-keepalive.py", "owner.py", "flag_provenance.py",
		} {
			out, err := exec.Command("git", "-C", repoRoot, "show",
				workerRecordParityRef+":scripts/"+name).Output()
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()), "git show %s", name)
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), out, 0o700)).To(gomega.Succeed())
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, "session-liveness.py"), []byte(`#!/usr/bin/env python3
import os, sys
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
		return pythonBin, filepath.Join(dir, "worker-keepalive.py"), true
	}

	seedLedger := func(root, vault, task string, prior map[string]any) {
		if prior == nil {
			return
		}
		raw, err := json.Marshal(prior)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		path := filepath.Join(root, vaultStoreName(vault), "worker--"+baseSlug(task)+".json")
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, raw, 0o600)).To(gomega.Succeed())
	}

	readLedger := func(root, vault, task string) map[string]any {
		path := filepath.Join(root, vaultStoreName(vault), "worker--"+baseSlug(task)+".json")
		raw, err := os.ReadFile(path)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		var doc map[string]any
		gomega.Expect(json.Unmarshal(raw, &doc)).To(gomega.Succeed())
		return doc
	}

	ginkgo.It("writes the same ledger as the Python reference, fixture by fixture", func() {
		pythonBin, harness, pythonOK := recordHarness()
		originalResumes, hadResumes := os.LookupEnv("MANAGER_RESUMES_STATE_DIR")
		ginkgo.DeferCleanup(func() {
			if hadResumes {
				_ = os.Setenv("MANAGER_RESUMES_STATE_DIR", originalResumes)
				return
			}
			_ = os.Unsetenv("MANAGER_RESUMES_STATE_DIR")
		})
		liveProbe := SessionLivenessProbe(func(context.Context, string) (string, error) {
			return SessionVerdictLive, nil
		})

		for _, fixture := range workerRecordParityFixtures {
			vault := ginkgo.GinkgoT().TempDir()
			resolved, err := filepath.EvalSymlinks(vault)
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			vault = resolved
			if fixture.Task != "" && fixture.Body != "" {
				dir := filepath.Join(vault, "25 Tasks")
				gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(
					filepath.Join(dir, fixture.Task+".md"), []byte(fixture.Body), 0o600,
				)).To(gomega.Succeed())
			}

			// Go over its own ledger root.
			goRoots := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", goRoots)).To(gomega.Succeed())
			seedLedger(goRoots, vault, fixture.Task, fixture.Prior)
			var pageProbe WorkerKeepalivePageProbe
			if fixture.Body != "" {
				pageProbe = fixtureWorkerPageProbe(fixture.Body)
			}
			goErr := RecordWorkerResume(ctx, vault, fixture.Task, "s1", liveProbe, pageProbe, now)
			gomega.Expect(goErr).To(gomega.Not(gomega.HaveOccurred()), "fixture=%s", fixture.Name)
			goLedger := readLedger(goRoots, vault, fixture.Task)

			if pythonOK {
				// Python over a second, identically seeded ledger root.
				pyRoots := ginkgo.GinkgoT().TempDir()
				gomega.Expect(os.Setenv("MANAGER_RESUMES_STATE_DIR", pyRoots)).To(gomega.Succeed())
				seedLedger(pyRoots, vault, fixture.Task, fixture.Prior)
				cmd := exec.Command(pythonBin, harness,
					"--vault", vault, "--task", fixture.Task,
					"--record-resume", "s1", "--now", nowEpoch)
				cmd.Env = append(os.Environ(),
					"FIXTURE_SESSION=LIVE",
					"MANAGER_RESUMES_STATE_DIR="+pyRoots,
				)
				var stdout, stderr strings.Builder
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr
				runErr := cmd.Run()
				gomega.Expect(runErr).To(gomega.Not(gomega.HaveOccurred()),
					"fixture=%s py stdout=%q stderr=%q", fixture.Name, stdout.String(), stderr.String())
				pyLedger := readLedger(pyRoots, vault, fixture.Task)

				gomega.Expect(goLedger).To(gomega.Equal(pyLedger), "fixture=%s", fixture.Name)
			}
			resumes, _ := goLedger["resumes"].([]any)
			gomega.Expect(resumes).To(gomega.HaveLen(fixture.ExpectResumes), "fixture=%s", fixture.Name)
			if fixture.ExpectProgress {
				gomega.Expect(goLedger["progress"]).NotTo(gomega.BeNil(), "fixture=%s", fixture.Name)
			} else {
				gomega.Expect(goLedger["progress"]).To(gomega.BeNil(), "fixture=%s", fixture.Name)
			}
		}
	})
})
