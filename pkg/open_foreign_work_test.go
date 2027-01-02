// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs pin what an open does with a recorded session id that has no
// transcript on this machine. Abandoning that id starts a second session and
// overwrites the first one's record, so it must not happen while the work
// belongs to someone else or a cluster job is still on it.

const foreignWorkJob = "github-update-go-agent-24e11364-20270102"

// staleFacts are the facts of a row whose recorded id has no transcript here.
func staleFacts(kind string, work OpenForeignWork, err error) OpenRowFacts {
	facts := factsFor(kind, "N", map[string]string{"claude_session_id": openTestUUID})
	facts.TranscriptExists = func(string) bool { return false }
	facts.ForeignWork = func() (OpenForeignWork, error) { return work, err }
	return facts
}

func expectFreshCreate(decision OpenDecision) {
	gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchCreate))
	gomega.Expect(decision.Resume).To(gomega.BeEmpty())
	gomega.Expect(decision.StaleSessionID).To(gomega.Equal(openTestUUID))
}

func expectRefused(decision OpenDecision, reason string) {
	gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
	gomega.Expect(decision.Verdict.Reason).To(gomega.Equal(reason))
	gomega.Expect(decision.Verdict.Remedy).NotTo(gomega.BeEmpty())
	gomega.Expect(decision.StaleSessionID).To(gomega.BeEmpty(),
		"a refused open must not hand an id to the page bind for replacement")
}

var _ = ginkgo.Describe("open of a topic whose recorded session has no transcript", func() {
	ginkgo.It("creates fresh and names the stale id for replacement", func() {
		expectFreshCreate(DecideOpen(staleFacts(OpenKindTopic, OpenForeignWork{}, nil)))
	})

	ginkgo.It("jumps to a live manager instead of opening a second one", func() {
		const liveManager = "11111111-2222-4333-8444-555555555555"
		facts := staleFacts(OpenKindTopic, OpenForeignWork{}, nil)
		facts.Live = []OpenLiveEntry{{PID: 9, SessionID: liveManager, Name: "N Topic Manager"}}
		facts.PaneFor = func(int) string { return "p9" }

		decision := DecideOpen(facts)

		gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchJump))
		gomega.Expect(decision.Verdict.SessionID).To(gomega.Equal(liveManager))
	})
})

var _ = ginkgo.Describe("open of work that belongs to someone else", func() {
	for _, kind := range []string{OpenKindTask, OpenKindGoal, OpenKindTopic} {
		ginkgo.It("refuses a "+kind+" assigned to another user and names them", func() {
			decision := DecideOpen(staleFacts(
				kind, OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"}, nil,
			))
			expectRefused(decision, OpenReasonForeignAssignee)
			gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("alice"))
		})
	}

	ginkgo.DescribeTable("creates fresh when the page is not someone else's",
		func(assignee string) {
			expectFreshCreate(DecideOpen(staleFacts(
				OpenKindTask, OpenForeignWork{Assignee: assignee, CurrentUser: "bborbe"}, nil,
			)))
		},
		ginkgo.Entry("assigned to the current user", "bborbe"),
		ginkgo.Entry("assigned to nobody", ""),
	)

	ginkgo.It("refuses when the current user is unknown", func() {
		expectRefused(DecideOpen(staleFacts(
			OpenKindTask, OpenForeignWork{Assignee: "alice"}, nil,
		)), OpenReasonForeignAssignee)
	})

	ginkgo.It("refuses a bare force", func() {
		facts := staleFacts(
			OpenKindTask, OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"}, nil)
		facts.Row.Force = true
		facts.TakeoverApproved = func() bool { return false }
		expectRefused(DecideOpen(facts), OpenReasonForeignAssignee)
	})

	ginkgo.It("refuses an answered card without force", func() {
		facts := staleFacts(
			OpenKindTask, OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"}, nil)
		facts.TakeoverApproved = func() bool { return true }
		expectRefused(DecideOpen(facts), OpenReasonForeignAssignee)
	})

	ginkgo.It("takes over on a forced open the operator answered a card for", func() {
		facts := staleFacts(
			OpenKindTask, OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"}, nil)
		facts.Row.Force = true
		facts.TakeoverApproved = func() bool { return true }
		expectFreshCreate(DecideOpen(facts))
	})
})

var _ = ginkgo.Describe("open messages about a session created elsewhere", func() {
	ginkgo.DescribeTable("a refusal names the session's host",
		func(work OpenForeignWork, expected string) {
			decision := DecideOpen(staleFacts(OpenKindTask, work, nil))
			gomega.Expect(decision.Verdict.Branch).To(gomega.Equal(OpenBranchRefused))
			gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring(expected))
		},
		ginkgo.Entry("foreign assignee",
			OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe", SessionHost: "alicebook"},
			"created on alicebook"),
		ginkgo.Entry("foreign assignee, unknown host",
			OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"},
			"created on an unknown host"),
		ginkgo.Entry("running job",
			OpenForeignWork{CurrentJob: foreignWorkJob, SessionHost: "k8s/nukedev"},
			"created on k8s/nukedev"),
	)
})

var _ = ginkgo.Describe("open of work a cluster job is still doing", func() {
	ginkgo.It("refuses and names the job", func() {
		decision := DecideOpen(staleFacts(
			OpenKindTask,
			OpenForeignWork{Assignee: "bborbe", CurrentUser: "bborbe", CurrentJob: foreignWorkJob},
			nil,
		))
		expectRefused(decision, OpenReasonJobRunning)
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring(foreignWorkJob))
	})

	ginkgo.It("stays refused when the operator approved a takeover", func() {
		facts := staleFacts(OpenKindTask, OpenForeignWork{CurrentJob: foreignWorkJob}, nil)
		facts.Row.Force = true
		facts.TakeoverApproved = func() bool { return true }
		expectRefused(DecideOpen(facts), OpenReasonJobRunning)
	})
})

var _ = ginkgo.Describe("foreign-work guard scope", func() {
	ginkgo.It("refuses when the page's owner cannot be read", func() {
		decision := DecideOpen(staleFacts(
			OpenKindTask, OpenForeignWork{}, stderrors.New("vault-cli exploded"),
		))
		expectRefused(decision, OpenReasonOwnerUnreadable)
		gomega.Expect(decision.Verdict.Message).To(gomega.ContainSubstring("vault-cli exploded"))
	})

	ginkgo.It("is not consulted when the recorded session can be resumed", func() {
		facts := staleFacts(OpenKindTask, OpenForeignWork{}, nil)
		facts.TranscriptExists = func(string) bool { return true }
		facts.ForeignWork = func() (OpenForeignWork, error) {
			ginkgo.Fail("a resumable session must not cost an owner read")
			return OpenForeignWork{}, nil
		}
		gomega.Expect(DecideOpen(facts).Verdict.Branch).To(gomega.Equal(OpenBranchResume))
	})

	ginkgo.It("is not consulted when the recorded session is live", func() {
		facts := staleFacts(OpenKindTask, OpenForeignWork{}, nil)
		facts.Live = []OpenLiveEntry{{PID: 9, SessionID: openTestUUID}}
		facts.ForeignWork = func() (OpenForeignWork, error) {
			ginkgo.Fail("a live session must not cost an owner read")
			return OpenForeignWork{}, nil
		}
		gomega.Expect(DecideOpen(facts).Verdict.Branch).To(gomega.Equal(OpenBranchLive))
	})
})

// foreignWorkRunner answers vault-cli reads from a map keyed by the last
// argument and records every argv.
type foreignWorkRunner struct {
	values map[string]string
	fail   string
	calls  []string
}

func (r *foreignWorkRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	key := args[len(args)-1]
	if key == r.fail {
		return nil, stderrors.New("read failed")
	}
	return []byte(r.values[key] + "\n"), nil
}

var _ = ginkgo.Describe("vault-cli foreign-work reader", func() {
	ginkgo.It("reads the owner, the job and the current user of the named page", func() {
		runner := &foreignWorkRunner{values: map[string]string{
			"assignee": "alice", "current_job": foreignWorkJob, "current-user": "bborbe",
			"claude_session_host": "k8s/nukedev",
		}}
		work, err := NewVaultCLIForeignWorkReader(runner).
			Read(context.Background(), "v1", OpenKindTopic, "-Some Topic")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(work).To(gomega.Equal(OpenForeignWork{
			Assignee: "alice", CurrentUser: "bborbe", CurrentJob: foreignWorkJob,
			SessionHost: "k8s/nukedev",
		}))
		gomega.Expect(runner.calls).To(gomega.Equal([]string{
			"vault-cli --vault v1 topic get -- -Some Topic assignee",
			"vault-cli --vault v1 topic get -- -Some Topic current_job",
			"vault-cli config current-user",
			"vault-cli --vault v1 topic get -- -Some Topic claude_session_host",
		}))
	})

	ginkgo.It("treats an unreadable session host as unknown instead of failing", func() {
		work, err := NewVaultCLIForeignWorkReader(&foreignWorkRunner{
			values: map[string]string{"assignee": "bborbe", "current-user": "bborbe"},
			fail:   "claude_session_host",
		}).Read(context.Background(), "v1", OpenKindTask, "T")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(work).To(gomega.Equal(
			OpenForeignWork{Assignee: "bborbe", CurrentUser: "bborbe"}))
	})

	ginkgo.It("returns an error when the current user is empty", func() {
		_, err := NewVaultCLIForeignWorkReader(&foreignWorkRunner{}).
			Read(context.Background(), "v1", OpenKindTask, "T")
		gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("current-user is empty")))
	})

	for _, field := range []string{"assignee", "current_job", "current-user"} {
		ginkgo.It("returns the error when reading "+field+" fails", func() {
			_, err := NewVaultCLIForeignWorkReader(&foreignWorkRunner{fail: field}).
				Read(context.Background(), "v1", OpenKindTask, "T")
			gomega.Expect(err).NotTo(gomega.BeNil())
		})
	}
})

// hangingRunner blocks until its context ends, like a vault-cli stuck on I/O.
type hangingRunner struct{}

func (hangingRunner) Run(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

var _ = ginkgo.Describe("vault-cli foreign-work reader on a hung vault-cli", func() {
	ginkgo.It("gives up with an error", func() {
		gomega.Expect(openForeignWorkTimeout).To(gomega.BeNumerically(">", 0))
		reader := &vaultCLIForeignWorkReader{runner: hangingRunner{}, timeout: time.Millisecond}
		done := make(chan error, 1)
		go func() {
			_, err := reader.Read(context.Background(), "v1", OpenKindTask, "T")
			done <- err
		}()
		gomega.Eventually(done, 5*time.Second).Should(
			gomega.Receive(gomega.MatchError(context.DeadlineExceeded)))
	})
})

// fixedForeignWork is a reader with one fixed answer.
type fixedForeignWork struct {
	work OpenForeignWork
	rows []string
}

func (f *fixedForeignWork) Read(
	_ context.Context, vault, kind, name string,
) (OpenForeignWork, error) {
	f.rows = append(f.rows, vault+"/"+kind+"/"+name)
	return f.work, nil
}

var _ = ginkgo.Describe("open executor foreign-work guard", func() {
	var (
		f      *openExecutorFixture
		reader *fixedForeignWork
	)

	ginkgo.BeforeEach(func() {
		f = newOpenExecutorFixture()
		writeOpenPage(f.dir, openTaskTestFolder, "T",
			"role: agent", "claude_session_id: "+openExecTestUUID(51))
		reader = &fixedForeignWork{
			work: OpenForeignWork{Assignee: "alice", CurrentUser: "bborbe"},
		}
		deps := f.deps()
		deps.TranscriptExists = func(string) bool { return false }
		deps.ForeignWork = reader
		f.executor = NewOpenExecutor(deps)
	})

	expectNothingOpened := func(verdict OpenVerdict) {
		gomega.Expect(verdict.Branch).To(gomega.Equal(OpenBranchRefused))
		gomega.Expect(verdict.Reason).To(gomega.Equal(OpenReasonForeignAssignee))
		gomega.Expect(f.headless.requests).To(gomega.BeEmpty())
		gomega.Expect(f.tabOpener.requests).To(gomega.BeEmpty())
		gomega.Expect(f.runner.argvs).To(gomega.BeEmpty(), "a refused open writes nothing")
		gomega.Expect(reader.rows).To(gomega.Equal([]string{"v1/task/T"}))
	}

	ginkgo.It("opens and writes nothing on a request", func() {
		expectNothingOpened(f.executor.OpenRequest(
			context.Background(), []OpenRow{openTaskRow("T")}, "caller-1")[0])
	})

	ginkgo.It("opens and writes nothing on a tick that carries its own page", func() {
		// The tick's page is a projection without the owner: the guard must not
		// depend on it.
		row := openTaskRow("T")
		row.Page = &OpenPage{Found: true, Path: "25 Tasks/T.md", Fields: map[string]string{
			"role": "agent", "claude_session_id": openExecTestUUID(51),
		}}
		expectNothingOpened(f.executor.OpenTick(context.Background(), []OpenRow{row})[0])
	})

	ginkgo.It("reports a finished page on a tick as finished, not as someone else's", func() {
		writeOpenPage(f.dir, openTaskTestFolder, "T", "role: agent", "status: completed",
			"claude_session_id: "+openExecTestUUID(51))

		verdict := f.executor.OpenTick(context.Background(), []OpenRow{openTaskRow("T")})[0]

		gomega.Expect(verdict.Reason).To(gomega.Equal(OpenReasonPageFinished))
		gomega.Expect(reader.rows).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("a fresh session says where the abandoned one was created",
		func(host, expected string) {
			reader.work = OpenForeignWork{
				Assignee: "bborbe", CurrentUser: "bborbe", SessionHost: host,
			}
			verdict := f.executor.OpenRequest(
				context.Background(), []OpenRow{openTaskRow("T")}, "caller-1")[0]

			gomega.Expect(verdict.Branch).To(gomega.Equal(OpenBranchCreate))
			gomega.Expect(verdict.Message).To(gomega.Equal("started a new session: the recorded one (" +
				openExecTestUUID(51)[:8] + ") was created on " + expected + " and has no transcript here"))
		},
		ginkgo.Entry("a cluster", "k8s/nukedev", "k8s/nukedev"),
		ginkgo.Entry("a page without the field", "", "an unknown host"),
	)

	ginkgo.It("takes over when the operator answered the card of an unparked row", func() {
		f.operatorCard.answered["card-1"] = true
		row := openTaskRow("T")
		row.Force = true
		row.OperatorCard = "card-1"

		verdict := f.executor.OpenRequest(context.Background(), []OpenRow{row}, "caller-1")[0]

		gomega.Expect(verdict.Branch).To(gomega.Equal(OpenBranchCreate))
		gomega.Expect(f.headless.requests).To(gomega.HaveLen(1))
		gomega.Expect(f.headless.requests[0].ReplaceSessionID).To(gomega.Equal(openExecTestUUID(51)))
		gomega.Expect(verdict.Message).To(gomega.Equal("taken over from alice; " +
			"started a new session: the recorded one (" + openExecTestUUID(51)[:8] +
			") was created on an unknown host and has no transcript here"))
		gomega.Expect(strings.Join(f.logs.lines, "\n")).To(gomega.ContainSubstring(
			`open takes over "v1/task/T" from "alice"`))
	})
})
