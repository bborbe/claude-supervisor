// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// The gate decides whether the readings block renders differently: on NOCHANGE the step
// skips the block, on CHANGE it takes it. The load-bearing properties, in the order the
// criteria grade them:
//
//  1. An unrelated write does not move the digest — a `# Progress` append, a
//     `metrics_sessions` timestamp, a task `defer_date`, a cadence interval, a keeper
//     episode's `item`/`since`.
//  2. Every reading's input moves it — task fields, the approval age bucket, goal / topic
//     / objective pages, plan pages, manager records and sleeps, dismissals, plugin
//     installed and loaded versions, live membership, entrypoints, the alert firing set
//     and the calendar day. Service state and capacity are hashed by the script through
//     `claude-wrapper service-guard` and `next-focus --gate-capacity`; those two terms
//     are not moved by this suite (they need a service config / live fleet).
//  3. Fail-open — a missing, unreadable or non-object state file reports CHANGE; an
//     unreadable tasks dir is a failure with nothing on stdout; a refused collect clears
//     a leftover pending; an unwritable state dir is exit 2.
//  4. The frozen-file threshold rides beside the digest — `--frozen-crossing` forces
//     CHANGE on an otherwise unchanged tree; `--save` promotes the check-time digest,
//     ignores a stale pending, refuses with no pending, and the store is session-keyed.
//
// The subject is the Go subcommand `claude-wrapper fleet-readings-gate` (the port of the
// deleted Python script), driven through its real CLI in an isolated HOME and vault, so
// the test grades the command a manager round actually runs.

const (
	readingsGateCommand  = "fleet-readings-gate"
	readingsGateNow      = "2026-12-10T12:00:00Z"
	readingsGateSession  = "testsess"
	readingsGateExitOK   = 0
	readingsGateExitFail = 2
	readingsGateChange   = 10
)

type readingsGateFixture struct {
	wrapper    string
	root       string
	home       string
	vault      string
	tasks      string
	goals      string
	topics     string
	objectives string
	plans      string
}

var (
	testWrapperOnce sync.Once
	testWrapperPath string
	testWrapperErr  error
)

// testClaudeWrapperBinary resolves the built binary once per test process:
// CLAUDE_WRAPPER_BIN when set (make go-test exports it), else one build from this tree.
func testClaudeWrapperBinary() string {
	testWrapperOnce.Do(func() {
		if bin := os.Getenv("CLAUDE_WRAPPER_BIN"); bin != "" {
			testWrapperPath = bin
			return
		}
		dir, err := os.MkdirTemp("", "claude-wrapper-test-")
		if err != nil {
			testWrapperErr = err
			return
		}
		target := filepath.Join(dir, "claude-wrapper")
		build := exec.Command("go", "build", "-o", target, ".")
		build.Dir = ".."
		out, err := build.CombinedOutput()
		if err != nil {
			testWrapperErr = fmt.Errorf("go build failed: %s", string(out))
			return
		}
		testWrapperPath = target
	})
	gomega.Expect(testWrapperErr).NotTo(gomega.HaveOccurred())
	return testWrapperPath
}

func newReadingsGateFixture() *readingsGateFixture {
	root := ginkgo.GinkgoT().TempDir()
	f := &readingsGateFixture{
		wrapper:    testClaudeWrapperBinary(),
		root:       root,
		home:       filepath.Join(root, "home"),
		vault:      filepath.Join(root, "vault"),
		goals:      filepath.Join(root, "vault", "24 Goals"),
		topics:     filepath.Join(root, "vault", "23 Topics"),
		objectives: filepath.Join(root, "vault", "22 Objectives"),
		plans:      filepath.Join(root, "vault", "60 Periodic Notes"),
	}
	f.tasks = filepath.Join(f.vault, "25 Tasks")
	for _, dir := range []string{
		filepath.Join(f.home, ".claude", "sessions"),
		f.tasks, f.goals, f.topics, f.objectives, f.plans,
	} {
		gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	}
	f.writeTask("A Row", "status: in_progress\nphase: execution\n", "Body text.")
	f.writeInstalled("0.442.1")
	// One live registry session, so `liveness-oracle --list --json` answers a degraded
	// list instead of refusing UNKNOWN on a host with no claude-wrapper daemon (CI).
	f.writeSession("1.json", "11111111-2222-3333-4444-555555555555", "cli")
	return f
}

func (f *readingsGateFixture) writeSession(name, sessionID, entrypoint string) {
	path := filepath.Join(f.home, ".claude", "sessions", name)
	body := `{"sessionId":"` + sessionID + `","pid":` + strconv.Itoa(os.Getpid()) +
		`,"entrypoint":"` + entrypoint + `"}`
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
}

func (f *readingsGateFixture) writeTask(name, frontmatter, body string) {
	content := "---\n" + frontmatter + "---\n\n" + body + "\n"
	gomega.Expect(os.WriteFile(filepath.Join(f.tasks, name+".md"), []byte(content), 0o600)).To(gomega.Succeed())
}

func (f *readingsGateFixture) writePage(dir, name, frontmatter, body string) {
	content := "---\n" + frontmatter + "---\n\n" + body
	gomega.Expect(os.WriteFile(filepath.Join(dir, name+".md"), []byte(content), 0o600)).To(gomega.Succeed())
}

func (f *readingsGateFixture) writeInstalled(version string) {
	path := filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json")
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
	body := map[string]any{"plugins": map[string]any{
		"supervisor@claude-supervisor": []map[string]any{
			{"installPath": "/x/cache/claude-supervisor/supervisor/" + version},
		},
	}}
	encoded, err := json.Marshal(body)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(path, encoded, 0o600)).To(gomega.Succeed())
}

func (f *readingsGateFixture) env() []string {
	env := os.Environ()
	env = append(env,
		"HOME="+f.home,
		"XDG_STATE_HOME="+filepath.Join(f.home, ".local", "state"),
		"MANAGER_LIVENESS_STATE_DIR="+filepath.Join(f.home, ".claude", "state", "sweep-gate"),
		"KEEPER_CENSUS_DIR="+filepath.Join(f.home, ".claude", "state", "keeper-census"),
		"SUPERVISOR_SESSIONS_DIR="+filepath.Join(f.home, ".claude", "sessions"),
		"CLAUDE_WRAPPER_BIN="+f.wrapper,
		"CLAUDE_CODE_SESSION_ID=",
		// Unreachable on purpose: the liveness oracle reads its session-heartbeat
		// endpoint from ATTENTION_STORE_URL and degrades to the registry the test seeds,
		// identically on a Mac with a running daemon and on a bare CI runner.
		"ATTENTION_STORE_URL=http://127.0.0.1:1",
	)
	return env
}

// run executes the gate CLI. `now` empty means readingsGateNow.
func (f *readingsGateFixture) run(now string, extra ...string) (string, string, int) {
	if now == "" {
		now = readingsGateNow
	}
	args := []string{
		readingsGateCommand,
		"--tasks-dir", f.tasks,
		"--vault", f.vault,
		"--session", readingsGateSession,
		"--now", now,
	}
	args = append(args, extra...)
	command := exec.Command(f.wrapper, args...)
	command.Env = f.env()
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		gomega.Expect(ok).To(gomega.BeTrue(), "gate failed to run: %v stderr=%s", err, stderr.String())
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func (f *readingsGateFixture) check() (string, int) {
	stdout, _, code := f.run("")
	return stdout, code
}

// baseline records the current tree as the stored digest: check (CHANGE), save, check
// (NOCHANGE).
func (f *readingsGateFixture) baseline() {
	stdout, stderr, code := f.run("")
	gomega.Expect(code).To(gomega.Equal(readingsGateChange),
		"baseline check stdout=%s stderr=%s", stdout, stderr)
	stdout, stderr, code = f.run("", "--save")
	gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "save stderr=%s", stderr)
	gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal("saved"))
	stdout, _, code = f.run("")
	gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "unchanged check stdout=%s", stdout)
	gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal("NOCHANGE"))
}

func (f *readingsGateFixture) expectChangeAfter(mutate func()) {
	f.baseline()
	mutate()
	stdout, code := f.check()
	gomega.Expect(code).To(gomega.Equal(readingsGateChange), "expected CHANGE, stdout=%s", stdout)
	gomega.Expect(stdout).To(gomega.ContainSubstring("CHANGE"))
}

func (f *readingsGateFixture) expectNoChangeAfter(mutate func()) {
	f.baseline()
	mutate()
	stdout, code := f.check()
	gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "expected NOCHANGE, stdout=%s", stdout)
	gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal("NOCHANGE"))
}

func (f *readingsGateFixture) statePath() string {
	return filepath.Join(f.home, ".local", "state", "claude-supervisor", "fleet-readings",
		"fleet-"+readingsGateSession+".json")
}

var _ = ginkgo.Describe("claude-wrapper fleet-readings-gate contract", func() {
	ginkgo.It("reports CHANGE on the first run and NOCHANGE after save", func() {
		f := newReadingsGateFixture()
		stdout, stderr, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange))
		gomega.Expect(stdout).To(gomega.ContainSubstring("CHANGE no readable stored digest"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("park:"))
		f.baseline()
	})

	ginkgo.It("keeps the digest still on a body edit", func() {
		f := newReadingsGateFixture()
		f.expectNoChangeAfter(func() {
			f.writeTask("A Row", "status: in_progress\nphase: execution\n", "a worker appended progress text")
		})
	})

	ginkgo.It("keeps the digest still on a metrics_sessions timestamp", func() {
		f := newReadingsGateFixture()
		f.writeTask("A Row",
			"status: in_progress\nphase: execution\nclaude_session_id: \"sid\"\n", "Body text.")
		f.expectNoChangeAfter(func() {
			f.writeTask("A Row",
				"status: in_progress\nphase: execution\nclaude_session_id: \"sid\"\n"+
					"metrics_sessions:\n    - session_id: sid\n      started_at: \"2026-12-10\"\n",
				"Body text.")
		})
	})

	ginkgo.It("moves when a task's status moves", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeTask("A Row", "status: completed\nphase: done\n", "Body text.")
		})
	})

	ginkgo.It("moves when task membership moves", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeTask("A Second Row", "status: in_progress\nphase: execution\n", "Body.")
		})
	})

	ginkgo.It("moves when a task's session-id set moves", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeTask("A Row",
				"status: in_progress\nphase: execution\nclaude_session_id: \"11111111-2222-3333-4444-555555555555\"\n",
				"Body text.")
		})
	})

	ginkgo.It("keeps the digest still on a task defer_date", func() {
		f := newReadingsGateFixture()
		f.expectNoChangeAfter(func() {
			f.writeTask("A Row", "status: in_progress\nphase: execution\ndefer_date: 2026-12-20\n", "Body text.")
		})
	})

	ginkgo.It("moves when a goal page moves and when a goal defer moves", func() {
		f := newReadingsGateFixture()
		f.writePage(f.goals, "A Goal", "status: in_progress\n", "body\n")
		f.expectChangeAfter(func() {
			f.writePage(f.goals, "A Goal", "status: in_progress\ndefer_date: 2026-12-20\n", "body\n")
		})
	})

	ginkgo.It("moves when a topic's Goals section moves", func() {
		f := newReadingsGateFixture()
		f.writePage(f.topics, "A Topic", "status: in_progress\n", "## Goals\n[[A Goal]]\n")
		f.expectChangeAfter(func() {
			f.writePage(f.topics, "A Topic", "status: in_progress\n", "## Goals\n[[A Goal]]\n[[B Goal]]\n")
		})
	})

	ginkgo.It("moves when an objective page moves", func() {
		f := newReadingsGateFixture()
		f.writePage(f.objectives, "An Objective", "status: in_progress\n", "body\n")
		f.expectChangeAfter(func() {
			f.writePage(f.objectives, "An Objective", "status: completed\n", "body\n")
		})
	})

	ginkgo.It("moves when a plan page moves", func() {
		f := newReadingsGateFixture()
		weekDir := filepath.Join(f.plans, "Weekly")
		gomega.Expect(os.MkdirAll(weekDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(weekDir, "2026-W50.md"), []byte("plan\n"), 0o600)).To(gomega.Succeed())
		f.baseline()
		gomega.Expect(os.WriteFile(filepath.Join(weekDir, "2026-W50.md"), []byte("changed plan\n"), 0o600)).To(gomega.Succeed())
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("moves when a manager-liveness record appears", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			managerDir := filepath.Join(f.home, ".claude", "state", "sweep-gate")
			gomega.Expect(os.MkdirAll(managerDir, 0o750)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(managerDir, "some-goal.stopped"),
				[]byte("2026-12-10T00:00:00Z\n"), 0o600)).To(gomega.Succeed())
		})
	})

	ginkgo.It("moves when a dismissal file appears", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			dir := filepath.Join(f.home, ".claude", "state", "next-focus-dismissed")
			gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(dir, "row-1"), []byte("{}"), 0o600)).To(gomega.Succeed())
		})
	})

	ginkgo.It("moves when the installed plugin version moves", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeInstalled("0.443.0")
		})
	})

	ginkgo.It("moves when a live session appears", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeSession("2.json", "22222222-3333-4444-8555-666666666666", "cli")
		})
	})

	ginkgo.It("moves when the keeper episode day counter moves", func() {
		f := newReadingsGateFixture()
		episodes := filepath.Join(f.home, ".claude", "state", "keeper-census", "episodes.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(episodes), 0o750)).To(gomega.Succeed())
		writeEpisodes := func(since int64) {
			body, err := json.Marshal(map[string]any{"red": map[string]any{"since": since, "item": "x"}})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(episodes, body, 0o600)).To(gomega.Succeed())
		}
		writeEpisodes(1796900000)
		f.baseline()
		writeEpisodes(1796900000 - 90000)
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("moves when the calendar day moves", func() {
		f := newReadingsGateFixture()
		f.baseline()
		stdout, _, code := f.run("2026-12-11T12:00:00Z")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("fails open when the stored state is not an object", func() {
		f := newReadingsGateFixture()
		f.baseline()
		gomega.Expect(os.WriteFile(f.statePath(), []byte("[]"), 0o600)).To(gomega.Succeed())
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
		gomega.Expect(stdout).To(gomega.ContainSubstring("no readable stored digest"))
	})

	ginkgo.It("fails open when the stored state is unreadable garbage", func() {
		f := newReadingsGateFixture()
		f.baseline()
		gomega.Expect(os.WriteFile(f.statePath(), []byte("{not json"), 0o600)).To(gomega.Succeed())
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("forces CHANGE on an unchanged tree when --frozen-crossing is passed", func() {
		f := newReadingsGateFixture()
		f.baseline()
		stdout, _, code := f.run("", "--frozen-crossing")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange))
		gomega.Expect(stdout).To(gomega.ContainSubstring("CHANGE frozen-file threshold crossed"))
	})

	ginkgo.It("refuses an unreadable tasks dir with nothing on stdout", func() {
		f := newReadingsGateFixture()
		command := exec.Command(f.wrapper, readingsGateCommand,
			"--tasks-dir", filepath.Join(f.root, "missing"),
			"--vault", f.vault, "--session", readingsGateSession, "--now", readingsGateNow)
		command.Env = f.env()
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		err := command.Run()
		exitErr, ok := err.(*exec.ExitError)
		gomega.Expect(ok).To(gomega.BeTrue(), "expected a non-zero exit, err=%v", err)
		gomega.Expect(exitErr.ExitCode()).To(gomega.Equal(readingsGateExitFail))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("not a directory"))
	})

	ginkgo.It("refuses --save with no pending check", func() {
		f := newReadingsGateFixture()
		stdout, stderr, code := f.run("", "--save")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitFail))
		gomega.Expect(stderr).To(gomega.ContainSubstring("save: refused"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("promotes the check-time digest on --save, never a re-collected one", func() {
		f := newReadingsGateFixture()
		stdout, _, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
		// Mutate between the check and the save: the save must promote the digest the
		// check computed, so the mutated tree still reads CHANGE afterwards.
		f.writeTask("A Row", "status: completed\nphase: done\n", "Body text.")
		stdout, stderr, code := f.run("", "--save")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "save stderr=%s", stderr)
		gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal("saved"))
		stdout, code = f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})
})

// runSession executes the gate CLI for an explicit session id.
func (f *readingsGateFixture) runSession(session, now string, extra ...string) (string, string, int) {
	if now == "" {
		now = readingsGateNow
	}
	args := []string{
		readingsGateCommand,
		"--tasks-dir", f.tasks,
		"--vault", f.vault,
		"--session", session,
		"--now", now,
	}
	args = append(args, extra...)
	command := exec.Command(f.wrapper, args...)
	command.Env = f.env()
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		gomega.Expect(ok).To(gomega.BeTrue(), "gate failed to run: %v stderr=%s", err, stderr.String())
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

var _ = ginkgo.Describe("claude-wrapper fleet-readings-gate input classes and failure paths", func() {
	ginkgo.It("moves when an approved row crosses the 30-minute approval bucket", func() {
		f := newReadingsGateFixture()
		f.writeTask("A Row",
			"status: in_progress\nphase: execution\napproved_at: 2026-12-10T11:40:00Z\n", "Body text.")
		f.baseline()
		stdout, _, code := f.run("2026-12-10T12:40:00Z")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("does not bucket an unapproved row as the clock moves", func() {
		f := newReadingsGateFixture()
		f.baseline()
		stdout, _, code := f.run("2026-12-10T12:40:00Z")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "stdout=%s", stdout)
	})

	ginkgo.It("moves when a page's session-id set moves", func() {
		f := newReadingsGateFixture()
		f.writePage(f.goals, "A Goal",
			"status: in_progress\nmetrics_sessions:\n    - session_id: s1\n      started_at: \"2026-12-10\"\n",
			"body\n")
		f.expectChangeAfter(func() {
			f.writePage(f.goals, "A Goal",
				"status: in_progress\nmetrics_sessions:\n    - session_id: s1\n      started_at: \"2026-12-10\"\n    - session_id: s2\n      started_at: \"2026-12-11\"\n",
				"body\n")
		})
	})

	ginkgo.It("moves when a manager sleeps and when the sleep expires", func() {
		f := newReadingsGateFixture()
		managerDir := filepath.Join(f.home, ".claude", "state", "sweep-gate")
		gomega.Expect(os.MkdirAll(managerDir, 0o750)).To(gomega.Succeed())
		f.baseline()
		sleeping := filepath.Join(managerDir, "some-goal.sleeping")
		gomega.Expect(os.WriteFile(sleeping, []byte("2026-12-10T13:00:00Z\n"), 0o600)).To(gomega.Succeed())
		stdout, _, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "sleeping move stdout=%s", stdout)
		// Baseline the sleeping state, then let the clock pass the expiry: sleeping 1 -> 0.
		stdout, stderr, code := f.run("", "--save")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "save stdout=%s stderr=%s", stdout, stderr)
		stdout, _, code = f.run("2026-12-10T13:05:00Z")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "expiry stdout=%s", stdout)
	})

	ginkgo.It("does not move on the cadence interval alone", func() {
		f := newReadingsGateFixture()
		managerDir := filepath.Join(f.home, ".claude", "state", "sweep-gate")
		gomega.Expect(os.MkdirAll(managerDir, 0o750)).To(gomega.Succeed())
		cadence := filepath.Join(managerDir, "some-goal.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("900\n"), 0o600)).To(gomega.Succeed())
		f.expectNoChangeAfter(func() {
			gomega.Expect(os.WriteFile(cadence, []byte("1200\n"), 0o600)).To(gomega.Succeed())
		})
	})

	ginkgo.It("hashes only the keeper episode day counter, not its item or since", func() {
		f := newReadingsGateFixture()
		episodes := filepath.Join(f.home, ".claude", "state", "keeper-census", "episodes.json")
		gomega.Expect(os.MkdirAll(filepath.Dir(episodes), 0o750)).To(gomega.Succeed())
		writeEpisodes := func(since int64, item string) {
			body, err := json.Marshal(map[string]any{"red": map[string]any{"since": since, "item": item}})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(episodes, body, 0o600)).To(gomega.Succeed())
		}
		writeEpisodes(1796900000, "x")
		f.baseline()
		writeEpisodes(1796900000, "y")
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "item change stdout=%s", stdout)
		writeEpisodes(1796900500, "x")
		stdout, code = f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "same-day since change stdout=%s", stdout)
	})

	ginkgo.It("moves when the loaded plugin version moves", func() {
		f := newReadingsGateFixture()
		marker := func(version string) {
			dir := filepath.Join(f.home, ".claude", "plugins", "cache", "claude-supervisor",
				"supervisor", version, ".in_use")
			gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), nil, 0o600)).To(gomega.Succeed())
		}
		marker("0.442.1")
		f.baseline()
		marker("0.443.0")
		stdout, _, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("moves when a session's entrypoint moves", func() {
		f := newReadingsGateFixture()
		f.expectChangeAfter(func() {
			f.writeSession("1.json", "11111111-2222-3333-4444-555555555555", "sdk-cli")
		})
	})

	ginkgo.It("moves when the alert firing set moves", func() {
		f := newReadingsGateFixture()
		script := filepath.Join(f.vault, ".claude", "scripts", "prometheus-alerts.sh")
		gomega.Expect(os.MkdirAll(filepath.Dir(script), 0o750)).To(gomega.Succeed())
		writeScript := func(body string) {
			gomega.Expect(os.WriteFile(script, []byte(body), 0o700)).To(gomega.Succeed())
		}
		writeScript("#!/bin/bash\necho 'Total active alerts: 0'\n")
		f.baseline()
		writeScript("#!/bin/bash\necho 'Total active alerts: 2'\necho 'Alert A firing'\necho 'Alert B firing'\n")
		stdout, _, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
	})

	ginkgo.It("reads the legacy digest when the default store has none", func() {
		f := newReadingsGateFixture()
		f.baseline()
		legacy := filepath.Join(f.home, ".claude", "state", "fleet-readings", "fleet-"+readingsGateSession+".json")
		gomega.Expect(os.MkdirAll(filepath.Dir(legacy), 0o750)).To(gomega.Succeed())
		body, err := os.ReadFile(f.statePath())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(legacy, body, 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Remove(f.statePath())).To(gomega.Succeed())
		stdout, code := f.check()
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "stdout=%s", stdout)
	})

	ginkgo.It("ignores a stale pending on --save", func() {
		f := newReadingsGateFixture()
		pending := f.statePath() + ".pending"
		gomega.Expect(os.MkdirAll(filepath.Dir(pending), 0o750)).To(gomega.Succeed())
		body := `{"digest":"` + strings.Repeat("a", 64) + `","checked_at":"2020-01-01T00:00:00+00:00"}`
		gomega.Expect(os.WriteFile(pending, []byte(body), 0o600)).To(gomega.Succeed())
		stdout, stderr, code := f.run("", "--save")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "stdout=%s stderr=%s", stdout, stderr)
		gomega.Expect(stderr).To(gomega.ContainSubstring("stale pending ignored"))
	})

	ginkgo.It("clears a leftover pending when the check fails", func() {
		f := newReadingsGateFixture()
		pending := f.statePath() + ".pending"
		gomega.Expect(os.MkdirAll(filepath.Dir(pending), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(pending, []byte(`{"digest":"x"}`), 0o600)).To(gomega.Succeed())
		// A refused collect (an unreadable task page makes collect_inputs raise) is what
		// clears a leftover pending; the early missing-tasks-dir refusal returns before
		// the collect and leaves it alone.
		unreadable := filepath.Join(f.tasks, "Unreadable.md")
		gomega.Expect(os.WriteFile(unreadable, []byte("---\nstatus: in_progress\n---\n"), 0o000)).To(gomega.Succeed())
		stdout, stderr, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitFail), "stdout=%s stderr=%s", stdout, stderr)
		gomega.Expect(stdout).To(gomega.BeEmpty())
		_, statErr := os.Stat(pending)
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(), "pending should be cleared")
	})

	ginkgo.It("refuses with exit 2 when the state dir cannot be written", func() {
		f := newReadingsGateFixture()
		stateDir := filepath.Join(f.home, ".local", "state", "claude-supervisor")
		gomega.Expect(os.MkdirAll(stateDir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(stateDir, "fleet-readings"), []byte("x"), 0o600)).To(gomega.Succeed())
		stdout, stderr, code := f.run("")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitFail), "stdout=%s stderr=%s", stdout, stderr)
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot write pending digest"))
	})

	ginkgo.It("keys the digest store by session", func() {
		f := newReadingsGateFixture()
		stdout, _, code := f.runSession("session-a", "")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "stdout=%s", stdout)
		stdout, stderr, code := f.runSession("session-a", "", "--save")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "save stderr=%s", stderr)
		stdout, _, code = f.runSession("session-a", "")
		gomega.Expect(code).To(gomega.Equal(readingsGateExitOK), "same session stdout=%s", stdout)
		stdout, _, code = f.runSession("session-b", "")
		gomega.Expect(code).To(gomega.Equal(readingsGateChange), "other session stdout=%s", stdout)
	})
})
