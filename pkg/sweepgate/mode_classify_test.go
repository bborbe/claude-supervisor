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

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// classifyTaskOf builds the comparison record a spec needs, defaulting liveness
// to none the way the classifier does.
func classifyTaskOf(status, phase, liveness string) classifyTask {
	if liveness == "" {
		liveness = LivenessNone
	}
	return classifyTask{Status: status, Phase: phase, Liveness: liveness}
}

var _ = ginkgo.Describe("classify events", func() {
	ginkgo.It("reports a completed and an aborted status move", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur := map[string]classifyTask{"A": classifyTaskOf("completed", "execution", LivenessLive)}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"completed: A"}))

		cur["A"] = classifyTaskOf("aborted", "execution", LivenessLive)
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"aborted: A"}))
	})

	ginkgo.It("reports a move into human_review", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur := map[string]classifyTask{"A": classifyTaskOf("in_progress", "human_review", LivenessLive)}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"human_review: A"}))
	})

	ginkgo.It("reports a move into parked liveness", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessParked)}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"gate raised: A"}))
	})

	ginkgo.It("reports a stuck transition but not a continuing stuck", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur["A"] = classifyTask{Status: "in_progress", Phase: "execution", Liveness: LivenessLive, Stuck: true}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"stuck: A"}))
		gomega.Expect(ClassifyEvents(cur, cur)).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a worker that went from live to none while in_progress", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessNone)}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"worker gone: A"}))
	})

	ginkgo.It("reports a defer date coming due and not one that stays deferred", func() {
		prev := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		prev["A"] = classifyTask{Status: "in_progress", Phase: "execution", Liveness: LivenessLive, Deferred: true}
		cur := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		cur["A"] = classifyTask{Status: "in_progress", Phase: "execution", Liveness: LivenessLive, Deferred: false}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"defer due: A"}))
		// Still deferred is not a transition.
		gomega.Expect(ClassifyEvents(prev, prev)).To(gomega.BeEmpty())
	})

	ginkgo.It("treats a new member as progress-only", func() {
		prev := map[string]classifyTask{}
		cur := map[string]classifyTask{"A": classifyTaskOf("completed", "execution", LivenessNone)}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.BeEmpty())
	})

	ginkgo.It("treats a progress-hash move as progress-only", func() {
		prev := map[string]classifyTask{"A": {Status: "in_progress", Phase: "execution", Liveness: LivenessLive, ProgressHash: "a"}}
		cur := map[string]classifyTask{"A": {Status: "in_progress", Phase: "execution", Liveness: LivenessLive, ProgressHash: "b"}}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.BeEmpty())
	})

	ginkgo.It("orders events by task name", func() {
		prev := map[string]classifyTask{
			"B": classifyTaskOf("in_progress", "execution", LivenessLive),
			"A": classifyTaskOf("in_progress", "execution", LivenessLive),
		}
		cur := map[string]classifyTask{
			"B": classifyTaskOf("completed", "execution", LivenessLive),
			"A": classifyTaskOf("completed", "execution", LivenessLive),
		}
		gomega.Expect(ClassifyEvents(prev, cur)).To(gomega.Equal([]string{"completed: A", "completed: B"}))
	})
})

var _ = ginkgo.Describe("fail-open reason", func() {
	ginkgo.It("extracts the reason from a gate verdict line", func() {
		// The reference strips only " :)" — a leading paren survives. Kept
		// byte-identical to the Python so the parity harness agrees.
		gomega.Expect(FailOpenReason("VERDICT fail-open (vault unreadable)")).To(gomega.Equal("(vault unreadable"))
		gomega.Expect(FailOpenReason("VERDICT fail-open: snapshot corrupt")).To(gomega.Equal("snapshot corrupt"))
	})

	ginkgo.It("returns empty for a clean verdict", func() {
		gomega.Expect(FailOpenReason("VERDICT change (digest differs)")).To(gomega.BeEmpty())
		gomega.Expect(FailOpenReason("")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("classify snapshot", func() {
	var dir string

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("round-trips the recorded tasks", func() {
		path := filepath.Join(dir, "s.snapshot.json")
		tasks := map[string]classifyTask{"A": classifyTaskOf("in_progress", "execution", LivenessLive)}
		saveClassifySnapshot(context.Background(), path, "claude-wrapper v0.1.0", tasks, nil, []string{"stuck: A"})

		snap := loadClassifySnapshot(context.Background(), path)
		gomega.Expect(snap).NotTo(gomega.BeNil())
		gomega.Expect(snap.Tasks).To(gomega.Equal(tasks))
		gomega.Expect(snap.Events).To(gomega.Equal([]string{"stuck: A"}))
		gomega.Expect(snap.FailOpen).To(gomega.BeNil())
		gomega.Expect(snap.Writer).To(gomega.Equal("claude-wrapper v0.1.0"))

		history, err := os.ReadFile(filepath.Join(dir, "s.snapshot.history.jsonl"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(bytes.Count(history, []byte("\n"))).To(gomega.Equal(1))
	})

	ginkgo.It("records a fail-open reason", func() {
		path := filepath.Join(dir, "s.snapshot.json")
		reason := "vault unreadable"
		saveClassifySnapshot(context.Background(), path, "claude-wrapper v0.1.0", map[string]classifyTask{}, &reason, nil)

		snap := loadClassifySnapshot(context.Background(), path)
		gomega.Expect(snap.FailOpen).NotTo(gomega.BeNil())
		gomega.Expect(*snap.FailOpen).To(gomega.Equal(reason))
	})

	ginkgo.It("returns nil for a missing or unparseable file", func() {
		gomega.Expect(loadClassifySnapshot(context.Background(), filepath.Join(dir, "absent.json"))).To(gomega.BeNil())

		path := filepath.Join(dir, "bad.json")
		gomega.Expect(os.WriteFile(path, []byte("not json"), 0o644)).To(gomega.Succeed())
		gomega.Expect(loadClassifySnapshot(context.Background(), path)).To(gomega.BeNil())
	})

	ginkgo.It("writes the snapshot the reference reads", func() {
		path := filepath.Join(dir, "s.snapshot.json")
		tasks := map[string]classifyTask{"A": classifyTaskOf("completed", "execution", LivenessNone)}
		saveClassifySnapshot(context.Background(), path, "claude-wrapper v0.1.0", tasks, nil, nil)

		raw, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var payload map[string]interface{}
		gomega.Expect(json.Unmarshal(raw, &payload)).To(gomega.Succeed())
		gomega.Expect(payload).To(gomega.HaveKey("recorded_at"))
		gomega.Expect(payload).To(gomega.HaveKey("tasks"))
		gomega.Expect(payload).To(gomega.HaveKey("events"))
		// The `writer` marker is what tells a Go tick from the retired Python one,
		// so it must be a payload-level key — never inside `tasks`, where it would
		// break the state comparison between the two implementations.
		gomega.Expect(payload).To(gomega.HaveKey("writer"))
		gomega.Expect(payload["writer"]).To(gomega.Equal("claude-wrapper v0.1.0"))
		gomega.Expect(payload["tasks"]).NotTo(gomega.HaveKey("writer"))
	})
})

var _ = ginkgo.Describe("classify snapshot bucket", func() {
	ginkgo.It("keeps the prior snapshot's per-task bucket key when it rewrites the snapshot", func() {
		ctx := context.Background()
		root := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(root, "vault")
		gomega.Expect(os.MkdirAll(vault, 0o755)).To(gomega.Succeed())
		copyTree(vault, fixtureVault())

		state := filepath.Join(root, "state")
		feed := filepath.Join(root, "feed")
		heartbeat := filepath.Join(root, "heartbeat")
		for _, dir := range []string{state, feed, heartbeat} {
			gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		}

		prev := map[string]classifyTask{
			"Completed Task": {Status: "completed", Phase: "execution", Liveness: LivenessNone, Bucket: "done"},
			"Aborted Task":   {Status: "aborted", Phase: "execution", Liveness: LivenessNone, Bucket: "done"},
		}
		writePrevSnapshot(state, prev)

		cfg := withDiskSources(Config{
			Vault:        vault,
			Subject:      paritySubject,
			StateDir:     state,
			FeedDir:      feed,
			HeartbeatDir: heartbeat,
			StoreURL:     "http://127.0.0.1:1",
			Version:      "dev",
		})
		resolved, err := cfg.WithDefaults(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var stdout, stderr bytes.Buffer
		RunClassify(ctx, resolved, &stdout, &stderr)

		got := snapshotTasksOf(state)
		gomega.Expect(got).To(gomega.HaveKey("Completed Task"))
		gomega.Expect(got["Completed Task"].Bucket).To(gomega.Equal("done"))
		gomega.Expect(got).To(gomega.HaveKey("Aborted Task"))
		gomega.Expect(got["Aborted Task"].Bucket).To(gomega.Equal("done"))
	})

	ginkgo.It("writes the bucket key into the snapshot JSON", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s.snapshot.json")
		tasks := map[string]classifyTask{"A": {Status: "in_progress", Bucket: "progressing"}}
		saveClassifySnapshot(context.Background(), path, "claude-wrapper v0.1.0", tasks, nil, nil)

		raw, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring(`"bucket": "progressing"`))
	})
})
