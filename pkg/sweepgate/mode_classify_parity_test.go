// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The goldens under testdata/sweepgate/classify/ were captured from
// `~/.claude/scripts/sweep-gate-classify.py` before it was retired, one file per
// `classify` branch. This spec reproduces each seed in Go and asserts the port
// produces the same stdout, byte for byte, and the same exit code — the parity
// claim the move rests on.
//
// The `tasks` map is compared too (see the snapshot spec): stdout parity alone can
// pass while the stored state diverges, and a divergent snapshot misclassifies the
// NEXT tick. The `writer` field is excluded from that comparison by construction —
// it is a payload-level key, not a member of `tasks`.

const paritySubject = "Parity Topic"

// parityCase is one seeded scenario. A nil mutate means "no previous snapshot" —
// a first run, which records a baseline and prints nothing.
type parityCase struct {
	name string
	// noPrev seeds no previous snapshot: the first-run baseline.
	noPrev bool
	// mutate moves the previous snapshot away from the current state, so the
	// classifier has a transition to report.
	mutate func(map[string]classifyTask)
	// verdict is the gate's last stdout line, handed to the fail-open path.
	verdict string
	// stuckTask writes a task with an open box into this case's vault copy and
	// ages its mtime after the baseline, because branch (e) is idle_stuck's
	// file-mtime rule.
	stuckTask bool
	// parked seeds a heartbeat plus an open permission gate, so the session
	// resolves to `parked` through the feed rather than the registry.
	parked bool
}

func parityCases() []parityCase {
	return []parityCase{
		{name: "baseline", noPrev: true},
		{name: "new-member", mutate: func(t map[string]classifyTask) {
			for k := range t {
				delete(t, k)
			}
		}},
		{name: "completed", mutate: func(t map[string]classifyTask) {
			move(t, "Completed Task", func(c *classifyTask) { c.Status = "in_progress" })
		}},
		{name: "aborted", mutate: func(t map[string]classifyTask) {
			move(t, "Aborted Task", func(c *classifyTask) { c.Status = "in_progress" })
		}},
		{name: "human-review", mutate: func(t map[string]classifyTask) {
			move(t, "Human Review Task", func(c *classifyTask) { c.Phase = "execution" })
		}},
		{name: "worker-gone", mutate: func(t map[string]classifyTask) {
			move(t, "Blocked Task", func(c *classifyTask) { c.Liveness = LivenessLive })
		}},
		{name: "parked", parked: true, mutate: func(t map[string]classifyTask) {
			move(t, "Completed Task", func(c *classifyTask) { c.Liveness = LivenessLive })
		}},
		{name: "stuck", stuckTask: true},
		{name: "fail-open", verdict: "VERDICT fail-open: snapshot corrupt"},
	}
}

func move(tasks map[string]classifyTask, name string, fn func(*classifyTask)) {
	task, ok := tasks[name]
	gomega.Expect(ok).To(gomega.BeTrue(), "fixture task %q is missing", name)
	fn(&task)
	tasks[name] = task
}

var _ = ginkgo.Describe("classify parity with the Python reference", func() {
	for _, c := range parityCases() {
		c := c
		ginkgo.It("matches the captured golden for "+c.name, func() {
			runParityCase(c)
		})
	}
})

var _ = ginkgo.Describe("classify write failure", func() {
	ginkgo.It("fails open instead of reporting a verdict it cannot replay", func() {
		ctx := context.Background()
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		gomega.Expect(os.MkdirAll(vault, 0o755)).To(gomega.Succeed())
		copyTree(vault, fixtureVault())

		// A read-only state dir makes the snapshot write fail while leaving every
		// read the classifier performs intact.
		state := filepath.Join(root, "state")
		gomega.Expect(os.MkdirAll(state, 0o500)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(state, 0o755) })

		cfg := withDiskSources(Config{
			Vault:        vault,
			Subject:      paritySubject,
			StateDir:     state,
			FeedDir:      filepath.Join(root, "feed"),
			HeartbeatDir: filepath.Join(root, "heartbeat"),
			StoreURL:     "http://127.0.0.1:1",
			Version:      "dev",
		})
		resolved, err := cfg.WithDefaults(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var stdout, stderr bytes.Buffer
		code := RunClassify(ctx, resolved, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(ExitChange))
		gomega.Expect(stdout.String()).To(
			gomega.ContainSubstring("fail-open: snapshot write failed"),
		)
	})
})

func runParityCase(c parityCase) {
	ctx := context.Background()
	root := ginkgo.GinkgoT().TempDir()
	vault := filepath.Join(root, "vault")
	gomega.Expect(os.MkdirAll(vault, 0o755)).To(gomega.Succeed())
	copyTree(vault, fixtureVault())

	if c.stuckTask {
		writeStuckTask(vault)
	}

	// The baseline must be recorded BEFORE the task is aged, or `stuck` is already
	// true in the previous snapshot and the transition has nothing to move from —
	// the case would then pass while proving nothing.
	base := prepareTasks(ctx, vault, filepath.Join(root, "base-state"))
	if c.stuckTask {
		old := time.Now().Add(-time.Hour)
		gomega.Expect(os.Chtimes(
			filepath.Join(vault, "25 Tasks", "Stuck Task.md"), old, old,
		)).To(gomega.Succeed())
	}

	state := filepath.Join(root, "state")
	feed := filepath.Join(root, "feed")
	heartbeat := filepath.Join(root, "heartbeat")
	for _, dir := range []string{state, feed, heartbeat} {
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	}
	if c.parked {
		writeParkedSeed(feed, heartbeat)
	}

	var prev map[string]classifyTask
	if !c.noPrev {
		prev = copyTasks(base)
		if c.mutate != nil {
			c.mutate(prev)
		}
		writePrevSnapshot(state, prev)
	}

	cfg := withDiskSources(Config{
		Vault:        vault,
		Subject:      paritySubject,
		StateDir:     state,
		FeedDir:      feed,
		HeartbeatDir: heartbeat,
		// Unreachable on purpose: the feed then falls back to the per-session event
		// log in FeedDir, which is the seeded source this case controls.
		StoreURL:    "http://127.0.0.1:1",
		GateVerdict: c.verdict,
		Version:     "dev",
	})
	resolved, err := cfg.WithDefaults(ctx)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	var stdout, stderr bytes.Buffer
	code := RunClassify(ctx, resolved, &stdout, &stderr)

	goldenDir := filepath.Join("..", "..", "testdata", "sweepgate", "classify")
	wantStdout, err := os.ReadFile(filepath.Join(goldenDir, c.name+".want.stdout"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	wantExitRaw, err := os.ReadFile(filepath.Join(goldenDir, c.name+".want.exit"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	wantExit, err := strconv.Atoi(strings.TrimSpace(string(wantExitRaw)))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	gomega.Expect(stdout.String()).To(gomega.Equal(string(wantStdout)))
	gomega.Expect(code).To(gomega.Equal(wantExit))

	// The stored state must match too: a divergence here misclassifies the next tick
	// even when this tick's stdout agreed. The golden is the Python's own `tasks`
	// map, captured in the same run that produced the stdout golden.
	wantTasks, err := os.ReadFile(filepath.Join(goldenDir, c.name+".want.tasks.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var wantTasksMap map[string]classifyTask
	gomega.Expect(json.Unmarshal(wantTasks, &wantTasksMap)).To(gomega.Succeed())
	// ⚠️ `deferred` is a Go-only classifier input: the Python reference has no
	// defer-date classification, so the captured golden carries no such key and
	// every golden row unmarshals it as false. Compare the shared fields and
	// assert the Go-only bit separately.
	got := snapshotTasksOf(state)
	for name, task := range got {
		task.Deferred = false
		got[name] = task
	}
	gomega.Expect(got).To(gomega.Equal(wantTasksMap))
	gomega.Expect(snapshotTasksOf(state)["Deferred Task"].Deferred).To(gomega.BeTrue())
}

func prepareTasks(ctx context.Context, vault, stateDir string) map[string]classifyTask {
	cfg := withDiskSources(Config{
		Vault:        vault,
		Subject:      paritySubject,
		StateDir:     stateDir,
		FeedDir:      filepath.Join(stateDir, "feed"),
		HeartbeatDir: filepath.Join(stateDir, "heartbeat"),
		StoreURL:     "http://127.0.0.1:1",
	})
	resolved, err := cfg.WithDefaults(ctx)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	prepared, err := Prepare(ctx, resolved)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return classifyState(prepared.Tasks, nil)
}

func copyTasks(in map[string]classifyTask) map[string]classifyTask {
	out := make(map[string]classifyTask, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func writePrevSnapshot(state string, tasks map[string]classifyTask) {
	payload := classifySnapshot{
		RecordedAt: "2026-01-01T00:00:00+00:00",
		Writer:     "python-reference",
		Tasks:      tasks,
	}
	raw, err := json.Marshal(payload)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(
		filepath.Join(state, "parity-topic.snapshot.json"), raw, 0o644,
	)).To(gomega.Succeed())
}

func snapshotTasksOf(state string) map[string]classifyTask {
	snap := loadClassifySnapshot(context.Background(),
		filepath.Join(state, "parity-topic.snapshot.json"))
	gomega.Expect(snap).NotTo(gomega.BeNil())
	return snap.Tasks
}

func writeStuckTask(vault string) {
	// The row carries a recorded worker in metrics_sessions, never in
	// claude_session_id: the stuck branch nudges a worker, so a row that never
	// had one is not stuck (see IdleStuck), while the golden's `session` field
	// stays "" because the frontmatter owner id is unset.
	body := "---\nstatus: in_progress\nphase: execution\n" +
		"metrics_sessions:\n    - session_id: stuck-session-0001\n" +
		"goals: ['[[Parity Goal]]']\n---\n\n" +
		"# Stuck Task\n\n# Tasks\n\n- [ ] an open box that never moves\n"
	gomega.Expect(os.WriteFile(
		filepath.Join(vault, "25 Tasks", "Stuck Task.md"), []byte(body), 0o644,
	)).To(gomega.Succeed())
}

// writeParkedSeed seeds the two sources that make one session resolve to `parked`
// without a registry record: a fresh heartbeat, and an open permission gate in the
// per-session event log.
func writeParkedSeed(feed, heartbeat string) {
	const sid = "completed-session-0001"
	gomega.Expect(os.WriteFile(
		filepath.Join(heartbeat, sid+".json"), []byte("{}"), 0o644,
	)).To(gomega.Succeed())
	line := `{"type":"open","item_id":"item-1","session_id":"` + sid +
		`","kind":"permission","event":"PermissionRequest","detail":"seeded park"}` + "\n"
	gomega.Expect(os.WriteFile(
		filepath.Join(feed, sid+".events.jsonl"), []byte(line), 0o644,
	)).To(gomega.Succeed())
}
