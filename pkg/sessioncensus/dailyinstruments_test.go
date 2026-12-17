// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// closerFixtures is the projects root the shared reap-closer goldens live under.
var closerFixtures = filepath.Join("..", "testdata", "reap-closer")

// closerFixtureDir writes one transcript carrying text and returns its projects
// root, so a spec can drive the in-process classifier to an exact closer line.
func closerFixtureDir(text string) string {
	dir := ginkgo.GinkgoT().TempDir()
	project := filepath.Join(dir, "project-1")
	gomega.Expect(os.MkdirAll(project, 0o755)).To(gomega.Succeed())
	record := map[string]any{
		"type":      "assistant",
		"timestamp": "2026-12-12T22:00:00.000Z",
		"message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	}
	data, err := json.Marshal(record)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(
		os.WriteFile(filepath.Join(project, "sess-1.jsonl"), append(data, '\n'), 0o600),
	).To(gomega.Succeed())
	return dir
}

// fakeActivityCollect records every collect call and answers from a fixed
// payload or error.
type fakeActivityCollect struct {
	calls       []int
	out         []byte
	err         error
	hasDeadline bool
	deadline    time.Time
}

func (f *fakeActivityCollect) collect(ctx context.Context, windowMin int) ([]byte, error) {
	f.calls = append(f.calls, windowMin)
	f.deadline, f.hasDeadline = ctx.Deadline()
	if f.err != nil {
		return nil, f.err
	}
	return f.out, nil
}

// closerCall is one recorded closer invocation, with the bound its context
// carried.
type closerCall struct {
	name        string
	args        []string
	hasDeadline bool
	deadline    time.Time
}

// fakeDailyExitRunner records every closer invocation and answers with a fixed
// exit code and text, a spawn error, or a block until the context ends.
type fakeDailyExitRunner struct {
	calls []closerCall
	exit  int
	out   []byte
	err   error
	block bool
}

func (f *fakeDailyExitRunner) Run(
	ctx context.Context, name string, args ...string,
) ([]byte, int, error) {
	deadline, hasDeadline := ctx.Deadline()
	f.calls = append(f.calls, closerCall{
		name:        name,
		args:        append([]string{}, args...),
		hasDeadline: hasDeadline,
		deadline:    deadline,
	})
	if f.block {
		<-ctx.Done()
		return nil, -1, nil
	}
	if f.err != nil {
		return nil, -1, f.err
	}
	return f.out, f.exit, nil
}

var _ = ginkgo.Describe("daily-instruments: bounded subprocesses and the parked arms", func() {
	ctx := context.Background()

	ginkgo.It("decodes the activity payload", func() {
		payload := `{
			"window_min": 15,
			"counts": {"working": 36, "idle": 6},
			"idle_total": 6,
			"idle_excluding_test_sessions": 5,
			"test_session_rule": {
				"prefixes": ["drill-work", "claude-wrapper"],
				"pattern": "^claude-[0-9a-f]{2}$"
			},
			"sessions": [
				{"sid": "00000001", "name": "Placeholder One", "bucket": "idle", "test_session": false},
				{"sid": "00000002", "name": "Placeholder Two", "bucket": "working", "test_session": true}
			]
		}`
		runner := &fakeActivityCollect{out: []byte(payload)}
		activity, err := ActivityReader{Collect: runner.collect}.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(activity.WindowMin).To(gomega.Equal(15))
		gomega.Expect(activity.Counts).To(gomega.Equal(map[string]int{"working": 36, "idle": 6}))
		gomega.Expect(activity.IdleTotal).To(gomega.Equal(6))
		gomega.Expect(activity.IdleExcludingTestSessions).To(gomega.Equal(5))
		gomega.Expect(activity.RulePrefixes).To(gomega.Equal([]string{"drill-work", "claude-wrapper"}))
		gomega.Expect(activity.RulePattern).To(gomega.Equal("^claude-[0-9a-f]{2}$"))
		gomega.Expect(activity.Sessions).To(gomega.Equal([]ActivitySession{
			{SessionID: "00000001", Name: "Placeholder One", Bucket: "idle"},
			{SessionID: "00000002", Name: "Placeholder Two", Bucket: "working", TestSession: true},
		}))
	})

	ginkgo.It("runs the activity probe in-process with the default window and bound", func() {
		runner := &fakeActivityCollect{out: []byte(`{"counts": {}}`)}
		_, err := ActivityReader{Collect: runner.collect}.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.calls).To(gomega.Equal([]int{15}))
		gomega.Expect(runner.hasDeadline).To(gomega.BeTrue())
		gomega.Expect(runner.deadline).To(gomega.BeTemporally("~", time.Now().Add(120*time.Second), 2*time.Second))
	})

	ginkgo.It("fails the run when the activity probe fails", func() {
		runner := &fakeActivityCollect{err: errors.New(ctx, "spawn boom")}
		activity, err := ActivityReader{Collect: runner.collect}.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("session-activity"))
		gomega.Expect(activity).To(gomega.Equal(Activity{}))
	})

	ginkgo.It("fails the run when the activity payload is not JSON", func() {
		runner := &fakeActivityCollect{out: []byte("not json at all")}
		activity, err := ActivityReader{Collect: runner.collect}.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("not json at all"))
		gomega.Expect(activity).To(gomega.Equal(Activity{}))
	})

	ginkgo.It("maps the closer verdicts in-process, including parked", func() {
		cases := []struct {
			id   string
			want int
		}{
			{id: "fixture-closed", want: CloserClosed},
			{id: "fixture-open", want: CloserOpen},
			{id: "fixture-parked", want: CloserParked},
			{id: "fixture-nocloser", want: CloserUnreadable},
			{id: "fixture-missing", want: CloserUnreadable},
		}
		for _, tc := range cases {
			code, text, err := CloserReader{ProjectsDir: closerFixtures}.Verdict(ctx, tc.id)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(code).To(gomega.Equal(tc.want), tc.id)
			gomega.Expect(text).NotTo(gomega.BeEmpty(), tc.id)
		}
	})

	ginkgo.It("spawns no interpreter for a verdict", func() {
		// CloserReader takes no runner: the classifier is in-process, so the
		// per-session interpreter start is gone by construction.
		code, _, err := CloserReader{ProjectsDir: closerFixtures}.Verdict(ctx, "fixture-closed")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(code).To(gomega.Equal(CloserClosed))
	})

	ginkgo.It("parks a session whose page carries a future defer date", func() {
		runner := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		reason, err := ParkedReason(
			ctx,
			&Anchor{Title: "Placeholder Goal Five", DeferDate: "2026-12-17T00:00:00Z"},
			CloserReader{ProjectsDir: closerFixtures},
			"sess-1",
			"2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(
			"parked: `defer_date 2026-12-17` on Placeholder Goal Five"))
		gomega.Expect(runner.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("parks a session whose page carries status hold", func() {
		runner := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		reason, err := ParkedReason(
			ctx,
			&Anchor{Title: "Placeholder Task Nine", Status: "hold"},
			CloserReader{ProjectsDir: closerFixtures},
			"sess-1",
			"2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(
			"parked: `status: hold` on Placeholder Task Nine"))
		gomega.Expect(runner.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("parks a session whose closer returns PARKED", func() {
		reason, err := ParkedReason(
			ctx, nil, CloserReader{ProjectsDir: closerFixtures}, "fixture-parked", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(
			"parked — closer: PARKED 2026-12-12T22:00:00.000Z " +
				"👤 You: pick — 1. restart the daemon"))
	})

	ginkgo.It("treats an open closer as closable and a closed one as not", func() {
		openDir := closerFixtureDir("👤 You: nothing")
		reason, err := ParkedReason(
			ctx, nil, CloserReader{ProjectsDir: openDir}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(""))

		closedDir := closerFixtureDir("👤 You: nothing — session closed")
		reason, err = ParkedReason(
			ctx, nil, CloserReader{ProjectsDir: closedDir}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(
			"already closed — closer: CLOSED 2026-12-12T22:00:00.000Z 👤 You: nothing — session closed"))

		// A transcript carrying no closer is unreadable, which never suppresses the line.
		emptyDir := closerFixtureDir("Working on it.")
		reason, err = ParkedReason(
			ctx, nil, CloserReader{ProjectsDir: emptyDir}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("unreadable — closer: UNREADABLE (no closer in window)"))
	})

	ginkgo.It("does not park a past defer date", func() {
		reason, err := ParkedReason(
			ctx,
			&Anchor{Title: "Placeholder Goal Five", DeferDate: "2026-12-09"},
			CloserReader{ProjectsDir: closerFixtureDir("👤 You: nothing")},
			"sess-1",
			"2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(""))
	})
})
