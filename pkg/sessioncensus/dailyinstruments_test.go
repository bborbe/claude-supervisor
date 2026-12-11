// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeCommandRunner records every command it is asked to run and answers from a
// fixed payload or error.
type fakeCommandRunner struct {
	calls []Command
	out   []byte
	err   error
}

func (f *fakeCommandRunner) Run(ctx context.Context, cmd Command) ([]byte, error) {
	f.calls = append(f.calls, cmd)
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
		runner := &fakeCommandRunner{out: []byte(payload)}
		activity, err := ActivityReader{Script: "/probe.py", Runner: runner}.Read(ctx)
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

	ginkgo.It("runs the activity probe with the frozen argv and bound", func() {
		runner := &fakeCommandRunner{out: []byte(`{"counts": {}}`)}
		_, err := ActivityReader{Script: "/probe.py", Runner: runner}.Read(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.calls).To(gomega.HaveLen(1))
		gomega.Expect(runner.calls[0].Args).To(gomega.Equal([]string{"/probe.py", "--json"}))
		gomega.Expect(runner.calls[0].Timeout).To(gomega.Equal(120 * time.Second))
	})

	ginkgo.It("fails the run when the activity probe fails", func() {
		runner := &fakeCommandRunner{err: errors.New(ctx, "spawn boom")}
		activity, err := ActivityReader{Script: "/probe.py", Runner: runner}.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("session-activity"))
		gomega.Expect(activity).To(gomega.Equal(Activity{}))
	})

	ginkgo.It("fails the run when the activity payload is not JSON", func() {
		runner := &fakeCommandRunner{out: []byte("not json at all")}
		activity, err := ActivityReader{Script: "/probe.py", Runner: runner}.Read(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("not json at all"))
		gomega.Expect(activity).To(gomega.Equal(Activity{}))
	})

	ginkgo.It("maps the closer exits to verdicts", func() {
		cases := []struct {
			exit int
			text string
			want int
		}{
			{exit: CloserClosed, text: "closer: CLOSED", want: CloserClosed},
			{exit: CloserOpen, text: "closer: OPEN", want: CloserOpen},
			{exit: CloserUnreadable, text: "closer: UNREADABLE (why)", want: CloserUnreadable},
			{exit: CloserParked, text: "closer: PARKED now", want: CloserParked},
		}
		for _, tc := range cases {
			runner := &fakeDailyExitRunner{exit: tc.exit, out: []byte(tc.text + "\n")}
			code, text, err := CloserReader{Script: "/closer.py", Runner: runner}.Verdict(ctx, "sess")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(code).To(gomega.Equal(tc.want))
			gomega.Expect(text).To(gomega.Equal(tc.text))
		}

		runner := &fakeDailyExitRunner{exit: 7}
		code, text, err := CloserReader{Script: "/closer.py", Runner: runner}.Verdict(ctx, "sess")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(code).To(gomega.Equal(CloserUnreadable))
		gomega.Expect(text).To(gomega.Equal("reap-closer exit 7"))
	})

	ginkgo.It("runs the closer with the frozen argv and bound", func() {
		runner := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		_, _, err := CloserReader{Script: "/closer.py", Runner: runner}.Verdict(ctx, "sess-1")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(runner.calls).To(gomega.HaveLen(1))
		gomega.Expect(runner.calls[0].args).To(gomega.Equal([]string{"/closer.py", "sess-1"}))
		gomega.Expect(runner.calls[0].hasDeadline).To(gomega.BeTrue())
		gomega.Expect(time.Until(runner.calls[0].deadline)).
			To(gomega.BeNumerically("~", 30*time.Second, 5*time.Second))
	})

	ginkgo.It("fails the run when the closer exceeds its bound", func() {
		runner := &fakeDailyExitRunner{block: true}
		_, _, err := CloserReader{
			Script:  "/closer.py",
			Runner:  runner,
			Timeout: 50 * time.Millisecond,
		}.Verdict(ctx, "sess-1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("exceeded"))
	})

	ginkgo.It("fails the run when the closer cannot be spawned", func() {
		runner := &fakeDailyExitRunner{err: errors.New(ctx, "spawn boom")}
		_, _, err := CloserReader{Script: "/closer.py", Runner: runner}.Verdict(ctx, "sess-1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("spawn boom"))
	})

	ginkgo.It("parks a session whose page carries a future defer date", func() {
		runner := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		reason, err := ParkedReason(
			ctx,
			&Anchor{Title: "Placeholder Goal Five", DeferDate: "2026-12-17T00:00:00Z"},
			CloserReader{Script: "/closer.py", Runner: runner},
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
			CloserReader{Script: "/closer.py", Runner: runner},
			"sess-1",
			"2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(
			"parked: `status: hold` on Placeholder Task Nine"))
		gomega.Expect(runner.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("parks a session whose closer returns PARKED", func() {
		line := "closer: PARKED 2026-12-10T17:31:56.712Z 👤 You: pick — " +
			"1. Placeholder option one · 2. Placeholder option two · 3. Leave it as is"
		runner := &fakeDailyExitRunner{exit: CloserParked, out: []byte(line + "\n")}
		reason, err := ParkedReason(
			ctx, nil, CloserReader{Script: "/closer.py", Runner: runner}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("parked — " + line))
	})

	ginkgo.It("treats an open closer as closable and a closed one as not", func() {
		open := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		reason, err := ParkedReason(
			ctx, nil, CloserReader{Script: "/closer.py", Runner: open}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(""))

		closed := &fakeDailyExitRunner{exit: CloserClosed, out: []byte("closer: CLOSED now\n")}
		reason, err = ParkedReason(
			ctx, nil, CloserReader{Script: "/closer.py", Runner: closed}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("already closed — closer: CLOSED now"))

		unreadable := &fakeDailyExitRunner{exit: CloserUnreadable, out: []byte("closer: UNREADABLE (why)\n")}
		reason, err = ParkedReason(
			ctx, nil, CloserReader{Script: "/closer.py", Runner: unreadable}, "sess-1", "2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal("unreadable — closer: UNREADABLE (why)"))
	})

	ginkgo.It("does not park a past defer date", func() {
		runner := &fakeDailyExitRunner{exit: CloserOpen, out: []byte("closer: OPEN\n")}
		reason, err := ParkedReason(
			ctx,
			&Anchor{Title: "Placeholder Goal Five", DeferDate: "2026-12-09"},
			CloserReader{Script: "/closer.py", Runner: runner},
			"sess-1",
			"2026-12-10",
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(reason).To(gomega.Equal(""))
	})
})
