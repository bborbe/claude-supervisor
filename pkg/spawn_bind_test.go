// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These specs pin the headless spawn's TASK BIND — the half that writes the
// spawned session id onto the task the caller named.
//
// ⚠️ The load-bearing case is the ownership branch (SC2): spawning onto a task
// another session already owns must leave that owner intact and record the new
// session in metrics_sessions instead. A test that only covered the unowned row
// would pass on an unconditional overwrite, which is exactly the defect this
// branch exists to prevent. The exact ordered call lists below are deliberate:
// they pin that the owner is READ before the stamp, that each write runs once,
// and that the foreign owner is never written back.
var _ = ginkgo.Describe("RosterToolServer.spawnAgent binds the spawned session to its task", func() {
	const foreignOwner = "11111111-2222-4333-8444-555555555555"

	var (
		ctx    context.Context
		dir    string
		server *RosterToolServer
		runner *bindRunner
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		var err error
		dir, err = os.MkdirTemp("", "spawn-bind-*")
		gomega.Expect(err).To(gomega.BeNil())
		launcher := filepath.Join(dir, "cc-test")
		gomega.Expect(os.WriteFile(launcher, []byte("claude \"$@\"\n"), 0o600)).To(gomega.Succeed())
		runner = &bindRunner{}
		// Live channel required: startHeadless sends the opening turn and the fake
		// supervisor emits on `live` — a nil one blocks forever.
		server = withAnswerPath(&RosterToolServer{
			Supervisor: &toolSupervisor{live: make(chan Event, 64)},
			Spawner:    &fakeSpawner{},
			Vaults: &fakeVaults{vaults: []Vault{{
				Name: "test-vault", Path: dir, WorkerLauncher: launcher,
			}}},
			Runner: runner,
		})
	})

	ginkgo.AfterEach(func() { _ = os.RemoveAll(dir) })

	spawn := func(args string) map[string]any {
		reply, err := server.spawnAgent(ctx, json.RawMessage(args), "test-session")
		gomega.Expect(err).To(gomega.BeNil())
		var decoded map[string]any
		gomega.Expect(json.Unmarshal([]byte(reply), &decoded)).To(gomega.Succeed())
		return decoded
	}

	bindOf := func(reply map[string]any) map[string]any {
		raw, ok := reply["bind"]
		gomega.Expect(ok).To(gomega.BeTrue(), "reply carries no bind key")
		bind, ok := raw.(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "bind is not an object")
		return bind
	}

	ginkgo.It("stamps an unowned task and appends the metrics session", func() {
		runner.owner = ""
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		bind := bindOf(reply)
		gomega.Expect(bind["action"]).To(gomega.Equal("stamped"))
		gomega.Expect(bind["task"]).To(gomega.Equal("Some Task"))
		gomega.Expect(bind["session_id"]).To(gomega.Equal("s1"))

		// Exact ORDERED calls: read status, read owner, stamp, mark active, append,
		// read running, set running. This proves each read and write runs exactly
		// once — a mutant that skips a read or writes twice cannot pass.
		gomega.Expect(runner.calls).To(gomega.Equal([][]string{
			{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "status"},
			{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "claude_session_id"},
			{"vault-cli", "--vault", "test-vault", "task", "set", "Some Task", "claude_session_id", "s1"},
			{"vault-cli", "--vault", "test-vault", "task", "set", "Some Task", "status", "in_progress"},
			{"vault-cli", "--vault", "test-vault", "task", "append-metrics-session", "Some Task", "s1"},
			{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "running"},
			{"vault-cli", "--vault", "test-vault", "task", "set", "Some Task", "running", "true"},
		}))
	})

	// ⚠️ SC2 (2026-12-08): stamping the session id alone leaves the row INACTIVE. The
	// binding guide counts a task as active iff `status: in_progress`, so a spawned
	// worker's task left at `next` makes its open PR read UNOWNED while the worker is
	// live — measured on `bborbe/claude-supervisor#1232` and `#1229`, both live and
	// both unowned. This case fails on the pre-fix commit: no `status` call is made.
	ginkgo.It("marks the stamped task active with status in_progress", func() {
		runner.owner = ""
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		gomega.Expect(bindOf(reply)["action"]).To(gomega.Equal("stamped"))
		gomega.Expect(runner.calls).To(gomega.ContainElement(
			[]string{
				"vault-cli", "--vault", "test-vault",
				"task", "set", "Some Task", "status", "in_progress",
			},
		))
	})

	// ⚠️ `hold` is the operator's alone in BOTH directions, and a terminal row must
	// not be resurrected by a spawn. The session id is still stamped — the worker IS
	// bound — but the status write is skipped, so an operator's hold survives a spawn.
	ginkgo.It("leaves a held task's status alone while still stamping the session", func() {
		runner.owner = ""
		runner.status = "hold"
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		gomega.Expect(bindOf(reply)["action"]).To(gomega.Equal("stamped"))
		gomega.Expect(runner.countFieldSet("claude_session_id")).To(gomega.Equal(1),
			"only the session stamp may write the session id")
		gomega.Expect(runner.countFieldSet("status")).To(gomega.Equal(0),
			"a held row's status is the operator's")
		gomega.Expect(runner.countFieldSet("running")).To(gomega.Equal(0),
			"a held row is not active, so it must not be marked running")
		gomega.Expect(runner.calls).To(gomega.ContainElement(
			[]string{
				"vault-cli", "--vault", "test-vault",
				"task", "set", "Some Task", "claude_session_id", "s1",
			},
		))
		gomega.Expect(runner.countSub("append-metrics-session")).To(gomega.Equal(1))
	})

	ginkgo.It("leaves another session's owner intact and appends instead", func() {
		runner.owner = foreignOwner
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		bind := bindOf(reply)
		gomega.Expect(bind["action"]).To(gomega.Equal("appended"))
		gomega.Expect(bind["session_id"]).To(gomega.Equal("s1"))

		// The owner must NOT be overwritten: no `claude_session_id` write at all, and
		// the new session lands in metrics_sessions via the append. The exact list also
		// proves the foreign owner id is never written back. `running` is not written
		// either — the fake reports the default `next` status, and only an
		// `in_progress` row is active enough for the tick to see it.
		gomega.Expect(runner.calls).To(gomega.Equal([][]string{
			{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "status"},
			{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "claude_session_id"},
			{"vault-cli", "--vault", "test-vault", "task", "append-metrics-session", "Some Task", "s1"},
		}))
		for _, call := range runner.calls {
			gomega.Expect(call).NotTo(gomega.ContainElement(foreignOwner))
		}
	})

	// ⚠️ The flagged tick's candidate set is the union of flag-eligible rows and
	// `running` rows, so a page carrying neither is invisible to it and its session
	// can never be reopened after a restart. Measured 2026-12-13: two `open_rows`
	// rows lost at one daemon restart, neither reopened. This case fails on the
	// pre-fix commit: no `running` write is made at all.
	ginkgo.It("sets running so the flagged tick can reopen the row", func() {
		runner.owner = ""
		spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		gomega.Expect(runner.calls).To(gomega.ContainElement(
			[]string{
				"vault-cli", "--vault", "test-vault",
				"task", "set", "Some Task", "running", "true",
			},
		))
	})

	// ⚠️ A pause (`running: false`) written while a resume is in flight must win:
	// the bind must not write `running: true` back over it. Measured 2026-12-21:
	// the topic manager wrote `running: false` at 21:31:45, the flagged tick
	// resumed the row at 21:31:49, and this bind wrote `running: true` back by
	// 21:32:53. The read is fresh (after the append), so a pause that landed
	// between the tick's decision and this write is still seen.
	ginkgo.It("does not write running: true over an explicit running: false", func() {
		runner.owner = ""
		runner.status = "in_progress"
		runner.running = "false"
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		gomega.Expect(bindOf(reply)["action"]).To(gomega.Equal("stamped"))
		gomega.Expect(runner.countFieldSet("running")).To(gomega.Equal(0),
			"an explicit running: false is the page's wanted state and must not be overwritten")
		gomega.Expect(runner.countSub("append-metrics-session")).To(gomega.Equal(1),
			"the session is still bound and its metrics entry appended")
		gomega.Expect(runner.calls).To(gomega.ContainElement(
			[]string{"vault-cli", "--vault", "test-vault", "task", "get", "Some Task", "running"},
		))
	})

	ginkgo.It("writes nothing and emits no bind key when no task is named", func() {
		reply := spawn(`{"interactive":false,"vault":"test-vault"}`)

		_, ok := reply["bind"]
		gomega.Expect(ok).To(gomega.BeFalse(), "a task-less spawn must carry no bind key")
		gomega.Expect(runner.calls).To(gomega.BeEmpty(), "a task-less spawn must write nothing")
	})

	// ⚠️ The "bind failure is not a spawn failure" contract is why bindForReply
	// exists; without these the regression it guards is invisible.
	ginkgo.It("reports a failed bind (get error) without failing the spawn", func() {
		runner.errOn = map[string]error{"get": errors.New("vault-cli exploded")}
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		bind := bindOf(reply)
		gomega.Expect(bind["action"]).To(gomega.Equal("failed"))
		gomega.Expect(bind["error"]).NotTo(gomega.BeEmpty())
		// The spawn itself still succeeded and names its session.
		gomega.Expect(reply["session_id"]).To(gomega.Equal("s1"))
		// No stamp, no append — the read failed first.
		gomega.Expect(runner.countSub("set")).To(gomega.Equal(0))
		gomega.Expect(runner.countSub("append-metrics-session")).To(gomega.Equal(0))
	})

	ginkgo.It("reports a failed bind (set error) and does not append", func() {
		runner.owner = ""
		runner.errOn = map[string]error{"set": errors.New("set exploded")}
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		bind := bindOf(reply)
		gomega.Expect(bind["action"]).To(gomega.Equal("failed"))
		gomega.Expect(reply["session_id"]).To(gomega.Equal("s1"))
		// A failed stamp stops before the append.
		gomega.Expect(runner.countSub("append-metrics-session")).To(gomega.Equal(0))
	})

	// The bind itself still refuses a task with no vault. The SPAWN path now refuses
	// this earlier (see roster_mcp_test.go), so this case pins the defence in depth
	// on bindSpawnedTask itself rather than caller-visible spawn behaviour.
	ginkgo.It("reports a failed bind when a task is named with no vault", func() {
		action, err := server.bindSpawnedTask(ctx, spawnAgentArgs{Task: "Some Task"}, "s1", "")

		gomega.Expect(action).To(gomega.BeEmpty())
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no vault"))
		gomega.Expect(runner.calls).To(gomega.BeEmpty(), "no vault means no vault-cli call")
	})

	ginkgo.It("reports a failed bind when no runner is wired", func() {
		server.Runner = nil
		reply := spawn(`{"interactive":false,"vault":"test-vault","task":"Some Task"}`)

		bind := bindOf(reply)
		gomega.Expect(bind["action"]).To(gomega.Equal("failed"))
		gomega.Expect(bind["error"]).To(gomega.ContainSubstring("no command runner"))
		gomega.Expect(reply["session_id"]).To(gomega.Equal("s1"))
	})
})

// bindRunner is a CommandRunner over a fixed current owner and optional per-
// subcommand errors. It answers the `task get … claude_session_id` read with
// `owner`, the `task get … status` read with `status` (default `next`), the
// `task get … running` read with `running` (default empty, i.e. absent), and
// records every argv so a spec can assert exactly which vault-cli calls were
// made, in order.
type bindRunner struct {
	owner string
	// status answers `task get … status`; empty means `next`.
	status string
	// running answers `task get … running`; empty means the key is absent.
	running string
	// errOn fails the call whose task subcommand is the key (get / set /
	// append-metrics-session), so a spec can exercise each failure branch.
	errOn map[string]error
	calls [][]string
}

func (r *bindRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	r.calls = append(r.calls, call)
	// argv layout: [vault-cli, --vault, <vault>, task, <sub>, <task-name>, <field>?]
	if len(call) < 5 || call[3] != "task" {
		return nil, nil
	}
	if err, ok := r.errOn[call[4]]; ok {
		return nil, err
	}
	if call[4] != "get" || len(call) < 7 {
		return nil, nil
	}
	switch call[6] {
	case "status":
		status := r.status
		if status == "" {
			status = "next"
		}
		return []byte(status + "\n"), nil
	case "running":
		return []byte(r.running + "\n"), nil
	}
	return []byte(r.owner + "\n"), nil
}

// countSub counts calls whose task subcommand is `sub`.
func (r *bindRunner) countSub(sub string) int {
	n := 0
	for _, call := range r.calls {
		if len(call) >= 5 && call[3] == "task" && call[4] == sub {
			n++
		}
	}
	return n
}

// countFieldSet counts `task set <name> <field> …` calls for one field, so a spec
// can assert "the session id was written once" independently of any other field
// the bind also writes.
func (r *bindRunner) countFieldSet(field string) int {
	n := 0
	for _, call := range r.calls {
		if len(call) >= 7 && call[3] == "task" && call[4] == "set" && call[6] == field {
			n++
		}
	}
	return n
}
